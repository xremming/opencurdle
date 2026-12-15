package config

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/zclconf/go-cty/cty"
)

// describeSettings writes settings as one line each, with the layers of
// their definitions, so that tests can compare them as text.
func describeSettings(settings []*Setting) []string {
	var out []string
	for _, s := range settings {
		line := strings.Join(s.Path, " / ")
		if s.Block {
			line += " (block)"
		}
		if s.Value != cty.NilVal {
			line += " = " + s.Value.GoString()
		}
		layer := s.Definition.Layer
		if layer == "" {
			layer = "built-in"
		}
		line += " <- " + layer
		for _, def := range s.Replaced {
			line += fmt.Sprintf(", replaces %s", def.Layer)
			if def.Header != "" && def.Header != s.Definition.Header {
				line += " " + def.Header
			}
		}
		out = append(out, line)
	}

	return out
}

func TestSettings(t *testing.T) {
	cfg, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `
env "dev" {
  labels {
    env = "dev"
  }

  backend "local" {
    path = "dev.tfstate"
  }
}

defaults {
  parallelism = true

  labels {
    team = "platform"
    tier = "standard"
  }

  backend "s3" {
    bucket = "defaults"
  }
}

stack "app" {
  envs = [envs.dev]

  labels {
    tier = "critical"
  }

  variable "size" {
    type  = object({ cpu = number, memory = optional(number, 512) })
    value = { cpu = 1 }
  }

  backend "s3" {
    bucket = "stack"

    assume_role {
      role_arn = "arn:stack"
    }

    endpoints {
      s3 = "one"
    }

    endpoints {
      s3 = "two"
    }
  }

  override "dev" {
    parallelism = false

    labels {
      tier = "dev"
    }

    backend "s3" {
      assume_role {
        session_name = "override"
      }

      endpoints {
        s3 = "three"
      }
    }
  }
}
`})
	if diags.HasErrors() {
		t.Fatalf("loading produced diagnostics:\n%s", formatDiags(loader, diags))
	}

	want := []string{
		`dir = cty.StringVal("dev/app") <- built-in`,
		`parallelism = cty.False <- override "dev", replaces defaults`,
		`include_with_dependents = cty.False <- built-in`,
		`labels / env = cty.StringVal("dev") <- env "dev"`,
		`labels / team = cty.StringVal("platform") <- defaults`,
		`labels / tier = cty.StringVal("dev") <- override "dev", replaces stack "app", replaces defaults`,
		`variable "size" / type <- stack "app"`,
		`variable "size" / value = cty.ObjectVal(map[string]cty.Value{"cpu":cty.NumberIntVal(1), "memory":cty.NumberIntVal(512)}) <- stack "app"`,
		// The env's local backend replaced the defaults' s3 backend, and the
		// stack's s3 backend replaced it in turn, so the defaults' bucket
		// does not count.
		`backend "s3" (block) <- stack "app", replaces env "dev" backend "local", replaces defaults`,
		`backend "s3" / bucket = cty.StringVal("stack") <- stack "app"`,
		`backend "s3" / assume_role / role_arn <- stack "app"`,
		`backend "s3" / assume_role / session_name <- override "dev"`,
		// The stack repeats endpoints, so the override's single block
		// replaces both instead of merging with one of them.
		`backend "s3" / endpoints (block) <- override "dev", replaces stack "app", replaces stack "app"`,
		`backend "s3" / endpoints / s3 <- override "dev"`,
	}
	if diff := cmp.Diff(want, describeSettings(instance(t, cfg, "dev/app").Settings)); diff != "" {
		t.Errorf("settings mismatch (-want +got):\n%s", diff)
	}
}

func TestSettingsRepeatedBlocks(t *testing.T) {
	cfg, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `
env "dev" {}

stack "app" {
  envs = [envs.dev]

  backend "s3" {
    endpoints {
      s3 = "one"
    }

    endpoints {
      s3 = "two"
    }
  }
}
`})
	if diags.HasErrors() {
		t.Fatalf("loading produced diagnostics:\n%s", formatDiags(loader, diags))
	}

	want := []string{
		`dir = cty.StringVal("dev/app") <- built-in`,
		`parallelism = cty.True <- built-in`,
		`include_with_dependents = cty.False <- built-in`,
		`backend "s3" / endpoints[0] / s3 <- stack "app"`,
		`backend "s3" / endpoints[1] / s3 <- stack "app"`,
	}
	if diff := cmp.Diff(want, describeSettings(instance(t, cfg, "dev/app").Settings)); diff != "" {
		t.Errorf("settings mismatch (-want +got):\n%s", diff)
	}
}
