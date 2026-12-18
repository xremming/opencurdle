package render

import (
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/typeexpr"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

func TestTypeString(t *testing.T) {
	tests := []struct {
		src, want string
	}{
		{`string`, `string`},
		{`any`, `any`},
		{`list(map(number))`, `list(map(number))`},
		{`tuple([string, bool])`, `tuple([string,bool])`},
		{`object({ b = string, a = number })`, `object({a=number,b=string})`},
		{`object({ a = optional(string) })`, `object({a=optional(string)})`},
		{`object({ port = optional(number, 8080) })`, `object({port=optional(number, 8080)})`},
		{`object({ ratio = optional(number, 0.5) })`, `object({ratio=optional(number, 0.5)})`},
		{`object({ on = optional(bool, true) })`, `object({on=optional(bool, true)})`},
		{`object({ name = optional(string, "a\"b$${c}%%{d}") })`, `object({name=optional(string, "a\"b$${c}%%{d}")})`},
		{`object({ tags = optional(list(string), ["a", "b"]) })`, `object({tags=optional(list(string), ["a", "b"])})`},
		{`object({ m = optional(map(string), { k = "v", "a b" = "c" }) })`, `object({m=optional(map(string), {"a b" = "c", k = "v"})})`},
		{`object({ n = optional(string, null) })`, `object({n=optional(string, null)})`},
		// HCL reads "{for" as a for expression, so the attribute for never
		// comes first and a key named for is quoted.
		{`object({ x = string, for = string })`, `object({x=string,for=string})`},
		{`object({ m = optional(map(string), { "for" = "x" }) })`, `object({m=optional(map(string), {"for" = "x"})})`},
		{`object({ m = optional(map(string), { a = "x", "for" = "y" }) })`, `object({m=optional(map(string), {a = "x", "for" = "y"})})`},
		// Other keywords are names in that position.
		{`object({ if = string, in = string })`, `object({if=string,in=string})`},
		{`object({ m = optional(map(string), { if = "x", in = "y" }) })`, `object({m=optional(map(string), {if = "x", in = "y"})})`},
		{
			`map(object({ x = optional(object({ y = optional(number, 1) }), {}) }))`,
			// typeexpr stores the default converted to the attribute's type,
			// without nested defaults; OpenTofu applies those when it uses
			// the default, so y still becomes 1.
			`map(object({x=optional(object({y=optional(number, 1)}), {y = null})}))`,
		},
		{
			`tuple([object({ a = optional(number, 1) }), string])`,
			`tuple([object({a=optional(number, 1)}),string])`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			expr, diags := hclsyntax.ParseExpression([]byte(tt.src), "type", hcl.InitialPos)
			if diags.HasErrors() {
				t.Fatal(diags)
			}
			ty, defaults, diags := typeexpr.TypeConstraintWithDefaults(expr)
			if diags.HasErrors() {
				t.Fatal(diags)
			}

			got, err := TypeString(ty, defaults)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("TypeString = %s, want %s", got, tt.want)
			}

			// The output must read back as the same type with the same
			// defaults.
			again, diags := hclsyntax.ParseExpression([]byte(got), "again", hcl.InitialPos)
			if diags.HasErrors() {
				t.Fatalf("output does not parse: %s", diags)
			}
			ty2, defaults2, diags := typeexpr.TypeConstraintWithDefaults(again)
			if diags.HasErrors() {
				t.Fatalf("output is not a type: %s", diags)
			}
			if !ty2.Equals(ty) {
				t.Errorf("output reads back as %s", typeexpr.TypeString(ty2))
			}
			if got2, _ := TypeString(ty2, defaults2); got2 != got {
				t.Errorf("output does not round-trip: %s", got2)
			}
		})
	}
}

func TestTypeStringRejectsAttributeNamesThatAreNotIdentifiers(t *testing.T) {
	ty := cty.Tuple([]cty.Type{cty.String, cty.Object(map[string]cty.Type{"foo.bar": cty.Number})})
	if got, err := TypeString(ty, nil); err == nil {
		t.Errorf("TypeString = %s, want an error", got)
	}
}

// HCL reads "{for" as a for expression, and a type constraint cannot quote
// the name, so an object type whose only attribute is for cannot be written.
func TestTypeStringRejectsAnObjectWithOnlyFor(t *testing.T) {
	ty := cty.Object(map[string]cty.Type{"for": cty.String})
	if got, err := TypeString(ty, nil); err == nil {
		t.Errorf("TypeString = %s, want an error", got)
	}
}
