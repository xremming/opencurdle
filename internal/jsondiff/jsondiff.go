// Package jsondiff compares JSON documents by value and reports where they
// differ, so that comparisons ignore formatting and key order.
package jsondiff

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"slices"
	"strconv"
	"strings"
)

// Difference is one place where two documents differ.
type Difference struct {
	// Path is a JSON pointer (RFC 6901) to the differing value.
	Path string

	// Old and New are the values at Path, or nil when a side has no value
	// there.
	Old, New any

	// OldMissing and NewMissing are true when a side has no value at Path,
	// which a nil value cannot tell apart from JSON null.
	OldMissing, NewMissing bool
}

func (d Difference) String() string {
	switch {
	case d.OldMissing:
		return fmt.Sprintf("%s: added %s", d.Path, format(d.New))
	case d.NewMissing:
		return fmt.Sprintf("%s: removed %s", d.Path, format(d.Old))
	default:
		return fmt.Sprintf("%s: %s became %s", d.Path, format(d.Old), format(d.New))
	}
}

func format(v any) string {
	out, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}

	return string(out)
}

// Compare decodes two JSON documents and returns their differences, sorted by
// path.
func Compare(oldJSON, newJSON []byte) ([]Difference, error) {
	oldValue, err := decode(oldJSON)
	if err != nil {
		return nil, fmt.Errorf("old document: %w", err)
	}
	newValue, err := decode(newJSON)
	if err != nil {
		return nil, fmt.Errorf("new document: %w", err)
	}

	var diffs []Difference
	compare("", oldValue, newValue, &diffs)
	slices.SortFunc(diffs, func(a, b Difference) int { return strings.Compare(a.Path, b.Path) })

	return diffs, nil
}

// decode keeps numbers as json.Number, so that large or precise numbers are
// compared exactly. Data after the first value is an error, since a
// document that holds more than one value is not valid JSON.
func decode(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()

	var v any
	if err := decoder.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("data after the first value at offset %d", decoder.InputOffset())
	}

	return v, nil
}

func compare(path string, oldValue, newValue any, diffs *[]Difference) {
	switch o := oldValue.(type) {
	case map[string]any:
		n, ok := newValue.(map[string]any)
		if !ok {
			break
		}
		for key, ov := range o {
			nv, ok := n[key]
			if !ok {
				*diffs = append(*diffs, Difference{Path: join(path, key), Old: ov, NewMissing: true})
				continue
			}
			compare(join(path, key), ov, nv, diffs)
		}
		for key, nv := range n {
			if _, ok := o[key]; !ok {
				*diffs = append(*diffs, Difference{Path: join(path, key), New: nv, OldMissing: true})
			}
		}
		return

	case []any:
		n, ok := newValue.([]any)
		if !ok {
			break
		}
		for i := range max(len(o), len(n)) {
			elemPath := join(path, strconv.Itoa(i))
			switch {
			case i >= len(n):
				*diffs = append(*diffs, Difference{Path: elemPath, Old: o[i], NewMissing: true})
			case i >= len(o):
				*diffs = append(*diffs, Difference{Path: elemPath, New: n[i], OldMissing: true})
			default:
				compare(elemPath, o[i], n[i], diffs)
			}
		}
		return

	case json.Number:
		if n, ok := newValue.(json.Number); ok && numbersEqual(o, n) {
			return
		}

	default:
		// Strings, booleans and null compare directly.
		if oldValue == newValue {
			return
		}
	}

	*diffs = append(*diffs, Difference{Path: path, Old: oldValue, New: newValue})
}

// numbersEqual compares numbers by value, so that 1 and 1.0 are equal. A
// rational holds every JSON number exactly, unlike a float, whose precision
// would make numbers that differ only in later digits equal.
func numbersEqual(a, b json.Number) bool {
	x, okX := new(big.Rat).SetString(a.String())
	y, okY := new(big.Rat).SetString(b.String())
	if !okX || !okY {
		return a == b
	}

	return x.Cmp(y) == 0
}

// join appends a reference token to a JSON pointer, escaping "~" and "/" as
// RFC 6901 requires.
func join(path, token string) string {
	token = strings.ReplaceAll(token, "~", "~0")
	token = strings.ReplaceAll(token, "/", "~1")

	return path + "/" + token
}
