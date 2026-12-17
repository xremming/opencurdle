package config

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/zclconf/go-cty/cty"
)

// A variable set in a variables block and one declared in a variable block
// are one setting, so layers can set it in either form.
func TestVariablesLayerAcrossForms(t *testing.T) {
	cfg, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `
env "dev" {
  variables {
    tier = "small"
  }
}

env "prod" {
  variables {
    tier = "large"
  }
}

defaults {
  variables {
    region = "eu"
  }

  variable "replicas" {
    type        = number
    description = "How many replicas run."
    value       = 1
  }
}

stack "app" {
  envs = [envs.dev, envs.prod]

  # Declares the type of a value that a lower layer sets.
  variable "region" {
    type        = string
    description = "The region."
  }

  # Replaces the value that the env sets, and declares a type.
  variable "tier" {
    type  = string
    value = "${env.id}-tier"
  }

  override "prod" {
    # Overrides only the value, which is converted to the declared type.
    variables {
      replicas = "3"
      region   = "us"
    }
  }
}
`})
	if diags.HasErrors() {
		t.Fatalf("loading produced diagnostics:\n%s", formatDiags(loader, diags))
	}

	type variable struct {
		Type        string
		Description string
		Value       string
	}
	describe := func(vars map[string]*Variable) map[string]variable {
		out := map[string]variable{}
		for name, v := range vars {
			typ := "inferred"
			if v.Type != cty.NilType {
				typ = v.Type.FriendlyName()
			}
			out[name] = variable{Type: typ, Description: v.Description, Value: v.Value.GoString()}
		}
		return out
	}

	wantDev := map[string]variable{
		"region":   {Type: "string", Description: "The region.", Value: `cty.StringVal("eu")`},
		"replicas": {Type: "number", Description: "How many replicas run.", Value: `cty.NumberIntVal(1)`},
		"tier":     {Type: "string", Value: `cty.StringVal("dev-tier")`},
	}
	wantProd := map[string]variable{
		"region":   {Type: "string", Description: "The region.", Value: `cty.StringVal("us")`},
		"replicas": {Type: "number", Description: "How many replicas run.", Value: `cty.NumberIntVal(3)`},
		"tier":     {Type: "string", Value: `cty.StringVal("prod-tier")`},
	}
	if diff := cmp.Diff(wantDev, describe(instance(t, cfg, "dev/app").Variables)); diff != "" {
		t.Errorf("dev/app variables (-want +got):\n%s", diff)
	}
	prod := instance(t, cfg, "prod/app")
	if diff := cmp.Diff(wantProd, describe(prod.Variables)); diff != "" {
		t.Errorf("prod/app variables (-want +got):\n%s", diff)
	}

	// Explain lists each variable once, with the layers of both forms.
	var got []string
	for _, line := range describeSettings(prod.Settings) {
		if strings.HasPrefix(line, "variable ") {
			got = append(got, line)
		}
	}
	want := []string{
		`variable "region" / description = cty.StringVal("The region.") <- stack "app"`,
		`variable "region" / type <- stack "app"`,
		`variable "region" / value = cty.StringVal("us") <- override "prod", replaces defaults`,
		`variable "replicas" / description = cty.StringVal("How many replicas run.") <- defaults`,
		`variable "replicas" / type <- defaults`,
		`variable "replicas" / value = cty.NumberIntVal(3) <- override "prod", replaces defaults`,
		`variable "tier" / type <- stack "app"`,
		`variable "tier" / value = cty.StringVal("prod-tier") <- stack "app", replaces env "prod"`,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("variable settings (-want +got):\n%s", diff)
	}

	// The definition of a value set in a variables block points at the
	// attribute as written.
	for _, s := range prod.Settings {
		if strings.Join(s.Path, " / ") != `variable "replicas" / value` {
			continue
		}
		if s.Definition.Range.Start.Line != 44 || s.Definition.Expr.Start.Line != 44 {
			t.Errorf("replicas value defined at %s (expression %s), want line 44", s.Definition.Range, s.Definition.Expr)
		}
		if replaced := s.Replaced[0]; replaced.Range.Start.Line != 22 {
			t.Errorf("replaced replicas value defined at %s, want line 22", replaced.Range)
		}
	}
}
