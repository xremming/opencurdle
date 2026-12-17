package config

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// evalCall evaluates an expression with the configuration's functions and
// the given variables.
func evalCall(t *testing.T, src string, vars map[string]cty.Value) cty.Value {
	t.Helper()

	expr, diags := hclsyntax.ParseExpression([]byte(src), "test.hcl", hcl.Pos{Line: 1, Column: 1})
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	val, diags := expr.Value(&hcl.EvalContext{Variables: vars, Functions: functions()})
	if diags.HasErrors() {
		t.Fatalf("%s: %s", src, diags)
	}

	return val
}

func TestFunctionsFollowOpenTofu(t *testing.T) {
	tests := map[string]cty.Value{
		// A null default is returned as it is when the key is missing.
		`lookup({ a = "b" }, "c", null)`:        cty.NullVal(cty.DynamicPseudoType),
		`lookup({ a = "b" }, "a", null)`:        cty.StringVal("b"),
		`lookup(tomap({ a = "b" }), "c", null)`: cty.NullVal(cty.String),
		`lookup(tomap({ a = "b" }), "a", null)`: cty.StringVal("b"),
		`lookup({ a = "b" }, "c", "d")`:         cty.StringVal("d"),

		// Empty strings are skipped like nulls, but only when the result
		// is a string.
		`coalesce("", "a")`:       cty.StringVal("a"),
		`coalesce("", null, "b")`: cty.StringVal("b"),
		`coalesce(null, 1)`:       cty.NumberIntVal(1),
		`coalesce("", 1)`:         cty.StringVal("1"),

		// Strings count characters, not bytes, and objects count their
		// attributes.
		`length("héllo 😀")`:          cty.NumberIntVal(7),
		`length({ a = 1, b = 2 })`:   cty.NumberIntVal(2),
		`length(["a", 1])`:           cty.NumberIntVal(2),
		`length(tomap({ a = "b" }))`: cty.NumberIntVal(1),
		`length(toset(["a", "b"]))`:  cty.NumberIntVal(2),
		`length(tolist([]))`:         cty.NumberIntVal(0),
	}
	for src, want := range tests {
		if got := evalCall(t, src, nil); !got.RawEquals(want) {
			t.Errorf("%s = %#v, want %#v", src, got, want)
		}
	}
}

func TestFunctionsKeepSecretMarks(t *testing.T) {
	secret := SecretRef{Name: "token"}
	vars := map[string]cty.Value{
		"m": cty.ObjectVal(map[string]cty.Value{
			"token": cty.StringVal("${secret.token}").Mark(secret),
			"name":  cty.StringVal("acme"),
		}),
		"s": cty.StringVal("${secret.token}").Mark(secret),
	}

	tests := map[string]bool{
		// Only the element looked up carries its mark, as in cty.
		`lookup(m, "token", null)`:   true,
		`lookup(m, "name", null)`:    false,
		`lookup(m, "missing", null)`: false,
		`lookup(m, "missing", s)`:    true,
		// A secret passed through coalesce or measured with length stays
		// marked.
		`coalesce("", s)`:   true,
		`coalesce(s, "")`:   true,
		`length(s)`:         true,
		`length({ a = s })`: false,
	}
	for src, marked := range tests {
		got := evalCall(t, src, vars)
		if got.HasMark(secret) != marked {
			t.Errorf("%s: marked = %v, want %v", src, got.HasMark(secret), marked)
		}
	}
}

func TestCoalesceWithoutArguments(t *testing.T) {
	expr, diags := hclsyntax.ParseExpression([]byte(`coalesce()`), "test.hcl", hcl.Pos{Line: 1, Column: 1})
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	_, diags = expr.Value(&hcl.EvalContext{Functions: functions()})
	if !diags.HasErrors() || !strings.Contains(diags.Error(), "at least one argument is required") {
		t.Errorf("want an error that asks for an argument, got %v", diags)
	}
}

// TestDocumentedFunctions checks that the list of functions in the
// expressions reference names exactly the functions that expressions can
// call, since nothing else would notice when one is added or removed.
func TestDocumentedFunctions(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "src", "content", "docs", "reference", "expressions.md"))
	if err != nil {
		t.Fatal(err)
	}

	// The list is the paragraph after the one that introduces it.
	const intro = "These functions are available"
	_, rest, ok := strings.Cut(string(doc), intro)
	if !ok {
		t.Fatalf("expressions.md has no paragraph starting with %q", intro)
	}
	paragraphs := strings.Split(rest, "\n\n")
	if len(paragraphs) < 2 {
		t.Fatalf("expressions.md has no list after %q", intro)
	}

	var documented []string
	for _, m := range regexp.MustCompile("`([a-z0-9_]+)`").FindAllStringSubmatch(paragraphs[1], -1) {
		documented = append(documented, m[1])
	}
	slices.Sort(documented)

	available := slices.Sorted(maps.Keys(functions()))
	if diff := cmp.Diff(available, documented); diff != "" {
		t.Errorf("functions listed in expressions.md (-available +documented):\n%s", diff)
	}
}
