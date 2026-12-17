package config

import (
	"math"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"
)

func TestCheckValue(t *testing.T) {
	token := SecretRef{Name: "token"}
	secret := cty.StringVal(SecretPlaceholder("token"))
	name := OutputRef{Instance: "dev/db", Path: ".name"}
	output := cty.StringVal(OutputPlaceholder(name))

	tests := []struct {
		name string
		val  cty.Value

		// summary and detail are substrings of the expected error, or empty
		// when the value is valid.
		summary, detail string
	}{
		{name: "plain string", val: cty.StringVal("a")},
		{name: "secret", val: secret.Mark(token)},
		{name: "secret in text", val: cty.StringVal("Bearer " + SecretPlaceholder("token")).Mark(token)},
		{name: "output", val: output.Mark(name)},
		{
			name: "list marked as a whole",
			val:  cty.ListVal([]cty.Value{secret, cty.StringVal("p")}).Mark(token),
		},
		{
			name: "tuple marked as a whole with a number",
			val:  cty.TupleVal([]cty.Value{secret, cty.NumberIntVal(1)}).Mark(token),
		},
		{
			name:    "own mark without a placeholder",
			val:     cty.StringVal("p").Mark(token),
			summary: "Invalid use of a secret or output",
			detail:  "A function changed a secret",
		},
		{
			name:    "own output mark without a placeholder",
			val:     cty.StringVal("p").Mark(name),
			summary: "Invalid use of a secret or output",
			detail:  "A function changed an output of another stack",
		},
		{
			name: "inherited mark without a placeholder",
			val:  cty.ObjectVal(map[string]cty.Value{"a": secret, "b": cty.StringVal("p")}).Mark(token),
		},
		{
			name:    "number with an own mark",
			val:     cty.ObjectVal(map[string]cty.Value{"port": cty.NumberIntVal(1).Mark(token)}),
			summary: "Invalid use of a secret or output",
			detail:  `In the element ["port"]: A secret was turned into a number or a bool`,
		},
		{
			name:    "changed placeholder",
			val:     cty.StringVal(strings.ToUpper(SecretPlaceholder("token"))).Mark(token),
			summary: "Invalid use of a secret or output",
			detail:  "A function changed a secret",
		},
		{
			name:    "NUL without a mark",
			val:     cty.StringVal("a\x00b"),
			summary: "Invalid character in string",
		},
		{
			name:    "key with a NUL",
			val:     cty.MapVal(map[string]cty.Value{"a\x00": cty.StringVal("b")}),
			summary: "Invalid character in string",
		},
		{
			name:    "secret as a key",
			val:     cty.ObjectVal(map[string]cty.Value{SecretPlaceholder("token"): cty.StringVal("b")}).Mark(token),
			summary: "Invalid use of a secret or output",
			detail:  "A secret cannot be used as an object key",
		},
		{
			name:    "forged placeholder",
			val:     cty.TupleVal([]cty.Value{cty.StringVal("a"), secret}),
			summary: "Invalid character in string",
			detail:  "In the element [1]: Strings cannot contain NUL characters",
		},
		{
			name:    "placeholder of another secret",
			val:     cty.StringVal(SecretPlaceholder("other")).Mark(token),
			summary: "Invalid character in string",
		},
		{
			name:    "output path that differs from its mark",
			val:     cty.StringVal(OutputPlaceholder(OutputRef{Instance: "dev/db", Path: ".name} ${file(\"x\")"})).Mark(name),
			summary: "Invalid character in string",
		},
		{
			name: "unknown and null values",
			val:  cty.TupleVal([]cty.Value{cty.UnknownVal(cty.String).Mark(token), cty.NullVal(cty.String).Mark(token)}),
		},
	}

	rng := hcl.Range{Filename: "test.hcl", Start: hcl.Pos{Line: 3, Column: 1}, End: hcl.Pos{Line: 3, Column: 5}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diags := checkValue(tt.val, hcl.StaticExpr(cty.NilVal, rng))
			if tt.summary == "" {
				if diags.HasErrors() {
					t.Errorf("unexpected errors: %s", diags)
				}
				return
			}
			if len(diags) != 1 || diags[0].Summary != tt.summary || !strings.Contains(diags[0].Detail, tt.detail) {
				t.Fatalf("want one error %q with detail %q, got %s", tt.summary, tt.detail, diags)
			}
			if diags[0].Subject == nil || *diags[0].Subject != rng {
				t.Errorf("subject = %v, want %v", diags[0].Subject, rng)
			}
		})
	}
}

func TestCheckWritable(t *testing.T) {
	inf := cty.NumberFloatVal(math.Inf(1))

	tests := []struct {
		name   string
		val    cty.Value
		detail string
	}{
		{name: "known", val: cty.ObjectVal(map[string]cty.Value{"a": cty.NumberIntVal(1), "b": cty.NullVal(cty.String)})},
		{name: "infinite", val: inf, detail: `The value of "x" is infinite`},
		{name: "infinite element", val: cty.TupleVal([]cty.Value{cty.True, inf}), detail: `In the element [1]: The value of "x" is infinite`},
		{name: "marked infinite", val: inf.Mark(SecretRef{Name: "a"}), detail: "infinite"},
		{name: "unknown", val: cty.ObjectVal(map[string]cty.Value{"a": cty.UnknownVal(cty.String)}), detail: `In the element ["a"]: The value of "x" must be known`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diags := checkWritable(tt.val, hcl.StaticExpr(cty.NilVal, hcl.Range{}), "x")
			if tt.detail == "" {
				if diags.HasErrors() {
					t.Errorf("unexpected errors: %s", diags)
				}
				return
			}
			if len(diags) != 1 || !strings.Contains(diags[0].Detail, tt.detail) {
				t.Errorf("want one error with detail %q, got %s", tt.detail, diags)
			}
		})
	}
}
