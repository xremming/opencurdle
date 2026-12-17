package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestInspect compares inspect's JSON, a documented contract, for a
// configuration with every kind of value: numbers with and without a
// fraction, bools, null, lists, sets, tuples, maps, nested objects, secrets
// and outputs of other stacks, variables with every setting, and provider
// and backend configuration with nested and labelled blocks.
func TestInspect(t *testing.T) {
	dir, err := filepath.Abs(filepath.Join("testdata", "inspect"))
	if err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runCommand(t, "inspect", "--dir", dir)
	if code != 0 || stderr != "" {
		t.Fatalf("inspect: code %d, stderr %q", code, stderr)
	}

	// The absolute paths depend on where the repository is.
	golden(t, "inspect/want.json", strings.ReplaceAll(stdout, dir, "$DIR"))
}
