package main

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/spf13/cobra"
	"github.com/zclconf/go-cty/cty"

	"github.com/xremming/opencurdle/internal/config"
	"github.com/xremming/opencurdle/internal/render"
)

// maxValueWidth caps the value column of explain's text output, so that one
// long value does not push every origin off the screen.
const maxValueWidth = 40

// explainArgs accepts a stack instance and an optional path.
func explainArgs(cmd *cobra.Command, args []string) error {
	if len(args) == 0 || len(args) > 2 {
		return fmt.Errorf("%q takes a stack instance and an optional path, but got %s", cmd.Name(), gotArgs(args))
	}

	return nil
}

// explain prints the settings of the instance id. path holds the keys of
// the path argument, or is nil without one.
func explain(c *cli, id string, path []string, jsonOutput bool) int {
	cfg, loader, _ := loadWithSource(c)
	if cfg == nil {
		return 1
	}

	inst := findInstance(cfg, id, c.stderr)
	if inst == nil {
		return 1
	}

	settings := inst.Settings
	if path != nil {
		settings = slices.DeleteFunc(slices.Clone(settings), func(s *config.Setting) bool {
			keys := pathKeys(s.Path)
			return len(keys) < len(path) || !slices.Equal(keys[:len(path)], path)
		})
		if len(settings) == 0 {
			fmt.Fprintf(c.stderr, "The stack instance %s has no setting %q.\n", inst.ID, strings.Join(path, "."))
			if hint := variablesPathHint(path); hint != "" {
				fmt.Fprintln(c.stderr, hint)
			}
			return 1
		}
	}

	files := loader.Files()
	var err error
	if jsonOutput {
		err = writeExplainJSON(c.stdout, inst, settings, files)
	} else {
		err = writeExplainText(c.stdout, inst, settings, files)
	}
	if err != nil {
		fmt.Fprintf(c.stderr, "Failed to write the settings: %s.\n", err)
		return 1
	}

	return 0
}

// variablesPathHint points a path into a variables block at the variable
// blocks that explain lists instead. Earlier versions listed such variables
// under "variables", so scripts written for them would otherwise fail with
// no clue where the setting went.
func variablesPathHint(path []string) string {
	switch {
	case len(path) == 1 && path[0] == "variables":
		return `Variables are listed as variable blocks, whichever form sets them. Use the path "variable" instead.`
	case len(path) == 2 && path[0] == "variables":
		return fmt.Sprintf(`An attribute of a variables block is listed as the value of its variable block. Use the path "variable.%s.value" instead.`, path[1])
	}

	return ""
}

// pathKeys turns a setting's path into the keys that a path argument such
// as "variable.region.value" names: block types and labels become separate
// keys.
func pathKeys(path []string) []string {
	var keys []string
	for _, elem := range path {
		typ, rest, ok := strings.Cut(elem, " ")
		keys = append(keys, typ)
		for ok && rest != "" {
			quoted, err := strconv.QuotedPrefix(rest)
			if err != nil {
				break
			}
			label, _ := strconv.Unquote(quoted)
			keys = append(keys, label)
			rest = strings.TrimPrefix(rest[len(quoted):], " ")
		}
		// A repeated block with labels, such as foo "x"[1], keeps its index
		// on the last label as a block without labels keeps it on its type,
		// or the repeated blocks would share one path.
		if ok && strings.HasPrefix(rest, "[") {
			keys[len(keys)-1] += rest
		}
	}

	return keys
}

type explainLine struct {
	indent int
	name   string
	value  string
	origin string
	// header lines name a block, without a value.
	header bool
}

func writeExplainText(w io.Writer, inst *config.Instance, settings []*config.Setting, files map[string]*hcl.File) error {
	var lines []explainLine
	var open []string
	for _, s := range settings {
		parents := s.Path[:len(s.Path)-1]
		common := 0
		for common < len(open) && common < len(parents) && open[common] == parents[common] {
			common++
		}
		for i := common; i < len(parents); i++ {
			lines = append(lines, explainLine{indent: i, name: parents[i], header: true})
		}
		open = slices.Clone(parents)

		last := s.Path[len(s.Path)-1]
		if s.Block {
			lines = append(lines, explainLine{indent: len(parents), name: last, origin: origin(s), header: true})
			open = append(open, last)
			continue
		}
		lines = append(lines, explainLine{indent: len(parents), name: last, value: settingText(inst, s, files), origin: origin(s)})
	}

	nameWidth, valueWidth, headerWidth := 0, 0, 0
	for _, line := range lines {
		switch {
		case !line.header:
			nameWidth = max(nameWidth, 2*line.indent+len(line.name))
			valueWidth = max(valueWidth, min(len(line.value), maxValueWidth))
		case line.origin != "":
			headerWidth = max(headerWidth, 2*line.indent+len(line.name))
		}
	}

	// A block header with an origin can be wider than the settings below
	// it, such as when a path limits the output to one block, and its
	// origin must not be glued to it.
	originColumn := max(nameWidth+3+valueWidth, headerWidth) + 2
	var b strings.Builder
	b.WriteString(inst.ID + "\n\n")
	for _, line := range lines {
		name := strings.Repeat("  ", line.indent) + line.name
		switch {
		case line.header && line.origin == "":
			b.WriteString(name)
		case line.header:
			fmt.Fprintf(&b, "%-*s%s", originColumn, name, line.origin)
		case len(line.value) > valueWidth:
			// A value too long for its column gets the origin on a line of
			// its own, where it stays in the origin column.
			fmt.Fprintf(&b, "%-*s = %s\n%*s%s", nameWidth, name, line.value, originColumn, "", line.origin)
		default:
			setting := fmt.Sprintf("%-*s = %s", nameWidth, name, line.value)
			fmt.Fprintf(&b, "%-*s%s", originColumn, setting, line.origin)
		}
		b.WriteString("\n")
	}

	_, err := io.WriteString(w, b.String())
	return err
}

// settingText shows a setting's value, or its expression as written when
// the instance keeps no value for it.
func settingText(inst *config.Instance, s *config.Setting, files map[string]*hcl.File) string {
	if value, ok := settingValue(inst, s); ok {
		if text, err := marshalJSON(value); err == nil {
			if typeString, isType := value.(typeValue); isType {
				return string(typeString)
			}
			return string(text)
		}
	}

	return expressionText(s.Definition.Expr, files)
}

// typeValue is a variable's declared type, which is shown as a type
// expression rather than as a JSON string.
type typeValue string

// settingValue returns the plain value of a setting, or false when the
// instance keeps none. A variable's type is returned in the compact form of
// the generated files, which also shows the defaults it applies.
func settingValue(inst *config.Instance, s *config.Setting) (any, bool) {
	if s.Value != cty.NilVal {
		return plainValue(s.Value), true
	}

	keys := pathKeys(s.Path)
	if len(keys) == 3 && keys[0] == "variable" && keys[2] == "type" {
		if v := inst.Variables[keys[1]]; v != nil && v.Type != cty.NilType {
			if typeString, err := render.TypeString(v.Type, v.Defaults); err == nil {
				return typeValue(typeString), true
			}
		}
	}

	return nil, false
}

// expressionText returns the source of an expression on one line.
func expressionText(rng hcl.Range, files map[string]*hcl.File) string {
	file := files[rng.Filename]
	if file == nil || rng.Empty() {
		return ""
	}

	lines := strings.Split(string(rng.SliceBytes(file.Bytes)), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSpace(line)
	}

	return strings.Join(lines, " ")
}

func origin(s *config.Setting) string {
	text := definitionText(s.Definition, s.Definition.Header)
	if len(s.Replaced) == 0 {
		return text
	}

	replaced := make([]string, len(s.Replaced))
	for i, def := range s.Replaced {
		replaced[i] = definitionText(def, s.Definition.Header)
	}

	return text + ", replaces " + joinWords(replaced)
}

// definitionText names the layer of a definition and where it is. A
// replaced block whose header differs from the block that replaced it, such
// as a backend of another type, is named too.
func definitionText(def config.Definition, header string) string {
	if def.Layer == "" {
		return "built-in default"
	}

	text := fmt.Sprintf("%s (%s:%d)", def.Layer, def.Range.Filename, def.Range.Start.Line)
	if def.Header != "" && def.Header != header {
		text = def.Header + " in " + text
	}

	return text
}

// joinWords joins items as in a sentence: "a", "a and b", "a, b and c".
func joinWords(items []string) string {
	if len(items) == 1 {
		return items[0]
	}

	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

type explainJSON struct {
	ID       string        `json:"id"`
	Settings []settingJSON `json:"settings"`
}

type settingJSON struct {
	// Path has the parts that explain's path argument takes, with block
	// labels as parts of their own, so that a script can join it with dots
	// and pass it back.
	Path []string `json:"path"`
	// HCLPath has a part per block header, as written in the configuration,
	// which tells block labels apart from argument names.
	HCLPath []string `json:"hcl_path"`
	// Value is raw JSON, so that false and 0 are kept while a missing value
	// is left out.
	Value      json.RawMessage  `json:"value,omitempty"`
	Block      bool             `json:"block,omitempty"`
	Definition definitionJSON   `json:"definition"`
	Replaced   []definitionJSON `json:"replaced,omitempty"`
}

type definitionJSON struct {
	Layer      string     `json:"layer,omitempty"`
	Header     string     `json:"header,omitempty"`
	Builtin    bool       `json:"builtin,omitempty"`
	Range      *jsonRange `json:"range,omitempty"`
	Expression string     `json:"expression,omitempty"`
}

func writeExplainJSON(w io.Writer, inst *config.Instance, settings []*config.Setting, files map[string]*hcl.File) error {
	out := explainJSON{ID: inst.ID, Settings: []settingJSON{}}
	for _, s := range settings {
		entry := settingJSON{Path: pathKeys(s.Path), HCLPath: s.Path, Block: s.Block, Definition: definitionJSONOf(s.Definition, files)}
		if plain, ok := settingValue(inst, s); ok {
			value, err := marshalJSON(plain)
			if err != nil {
				return err
			}
			entry.Value = value
		}
		for _, def := range s.Replaced {
			entry.Replaced = append(entry.Replaced, definitionJSONOf(def, files))
		}
		out.Settings = append(out.Settings, entry)
	}

	return writeJSON(w, out)
}

func definitionJSONOf(def config.Definition, files map[string]*hcl.File) definitionJSON {
	if def.Layer == "" {
		return definitionJSON{Builtin: true}
	}

	rng := def.Range
	return definitionJSON{
		Layer:  def.Layer,
		Header: def.Header,
		Range: &jsonRange{
			Filename: rng.Filename,
			Start:    jsonPos{Line: rng.Start.Line, Column: rng.Start.Column, Byte: rng.Start.Byte},
			End:      jsonPos{Line: rng.End.Line, Column: rng.End.Column, Byte: rng.End.Byte},
		},
		Expression: expressionText(def.Expr, files),
	}
}
