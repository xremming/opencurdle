package config

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

func parseBody(t *testing.T, name, src string) hcl.Body {
	t.Helper()

	file, diags := hclsyntax.ParseConfig([]byte(src), name, hcl.InitialPos)
	if diags.HasErrors() {
		t.Fatal(diags)
	}

	return file.Body
}

var testSchema = &hcl.BodySchema{
	Attributes: []hcl.AttributeSchema{
		{Name: "a"},
		{Name: "b"},
		{Name: "required", Required: true},
	},
	Blocks: []hcl.BlockHeaderSchema{
		{Type: "nested"},
		{Type: "backend", LabelNames: []string{"type"}},
	},
}

// attrValues evaluates every attribute of a content without a context.
func attrValues(t *testing.T, attrs hcl.Attributes) map[string]string {
	t.Helper()

	out := map[string]string{}
	for name, attr := range attrs {
		val, diags := attr.Expr.Value(nil)
		if diags.HasErrors() {
			t.Fatal(diags)
		}
		out[name] = val.AsString()
	}

	return out
}

func TestMergeAttributesReplace(t *testing.T) {
	lower := parseBody(t, "lower.hcl", `
a = "lower"
b = "lower"
required = "lower"
`)
	higher := parseBody(t, "higher.hcl", `
b = "higher"
`)

	content, diags := mergeBodies(lower, higher).Content(testSchema)
	if diags.HasErrors() {
		t.Fatal(diags)
	}

	want := map[string]string{"a": "lower", "b": "higher", "required": "lower"}
	if diff := cmp.Diff(want, attrValues(t, content.Attributes)); diff != "" {
		t.Errorf("attributes (-want +got):\n%s", diff)
	}

	// The winning attribute keeps its own source range, so diagnostics point
	// at the layer it came from.
	if got := content.Attributes["b"].Range.Filename; got != "higher.hcl" {
		t.Errorf("b comes from %s, want higher.hcl", got)
	}
}

func TestMergeRequiredFromAnyLayer(t *testing.T) {
	lower := parseBody(t, "lower.hcl", `a = "x"`)
	higher := parseBody(t, "higher.hcl", `b = "y"`)

	_, diags := mergeBodies(lower, higher).Content(testSchema)
	if len(diags) != 1 || diags[0].Summary != "Missing required argument" {
		t.Errorf("want one missing argument error, got %v", diags)
	}
}

func TestMergeBlocksRecursively(t *testing.T) {
	lower := parseBody(t, "lower.hcl", `
required = "x"
nested {
  a = "lower"
  b = "lower"
}
`)
	higher := parseBody(t, "higher.hcl", `
nested {
  b = "higher"
}
`)

	content, diags := mergeBodies(lower, higher).Content(testSchema)
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	if len(content.Blocks) != 1 {
		t.Fatalf("want one merged block, got %d", len(content.Blocks))
	}

	attrs, diags := content.Blocks[0].Body.JustAttributes()
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	want := map[string]string{"a": "lower", "b": "higher"}
	if diff := cmp.Diff(want, attrValues(t, attrs)); diff != "" {
		t.Errorf("nested attributes (-want +got):\n%s", diff)
	}
}

func TestMergeSingletonBlockReplacedByDifferentLabel(t *testing.T) {
	lower := parseBody(t, "lower.hcl", `
required = "x"
backend "gcs" {
  bucket = "state"
}
`)
	higher := parseBody(t, "higher.hcl", `
backend "local" {}
`)

	content, diags := mergeBodies(lower, higher).Content(testSchema)
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	if len(content.Blocks) != 1 || content.Blocks[0].Labels[0] != "local" {
		t.Fatalf("blocks = %+v, want only the local backend", content.Blocks)
	}

	attrs, _ := content.Blocks[0].Body.JustAttributes()
	if len(attrs) != 0 {
		t.Errorf("the local backend inherited attributes from the gcs one: %v", attrs)
	}
}

func TestMergeSingletonBlockWithSameLabelMerges(t *testing.T) {
	lower := parseBody(t, "lower.hcl", `
required = "x"
backend "gcs" {
  bucket = "state"
  prefix = "lower"
}
`)
	higher := parseBody(t, "higher.hcl", `
backend "gcs" {
  prefix = "higher"
}
`)

	content, diags := mergeBodies(lower, higher).Content(testSchema)
	if diags.HasErrors() {
		t.Fatal(diags)
	}

	body, diags := evalBody(content.Blocks[0].Body, nil, scope{})
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	assertValues(t, "backend", map[string]cty.Value{
		"bucket": cty.StringVal("state"),
		"prefix": cty.StringVal("higher"),
	}, body.Attributes)
}

func TestMergeDuplicateBlockInOneLayer(t *testing.T) {
	lower := parseBody(t, "lower.hcl", `required = "x"`)
	higher := parseBody(t, "higher.hcl", `
nested {}
nested {}
`)

	_, diags := mergeBodies(lower, higher).Content(testSchema)
	if len(diags) != 1 || diags[0].Summary != "Duplicate block" {
		t.Errorf("want one duplicate block error, got %v", diags)
	}
}

func TestEvalBodyKeepsNestedBlocks(t *testing.T) {
	body := parseBody(t, "config.hcl", `
region = "eu"
assume_role {
  role_arn = "arn"
}
`)

	got, diags := evalBody(body, nil, scope{})
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	if len(got.Blocks) != 1 || got.Blocks[0].Type != "assume_role" {
		t.Fatalf("blocks = %+v", got.Blocks)
	}
	assertValues(t, "assume_role", map[string]cty.Value{"role_arn": cty.StringVal("arn")}, got.Blocks[0].Body.Attributes)
}
