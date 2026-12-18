package config

import (
	"strings"
	"testing"
)

// refSource declares two envs, two secret sources, an aws provider with an
// alias, and a net stack that the api stack, declared on line 19, uses with
// the given needs, providers and app providers.
func refSource(needs, providers, appProviders string) string {
	return `env "dev" {}
env "prod" {}
locals {
  flag = true
}
secret_source "a" { command = ["a"] }
secret_source "b" { command = ["b", "--key"] }
secret "token" {
  source = local.flag ? secret_source.b : secret_source.a
  key    = "T"
}
required_provider "aws" {
  source  = "hashicorp/aws"
  version = "~> 6.0"
}
provider "aws" { region = secret.token }
provider "aws" { alias = "east" }
stack "net" { envs = [envs.dev, envs.prod] }
stack "api" {
  envs      = local.flag ? [envs.dev, envs.prod] : [envs.dev]
  needs     = ` + needs + `
  providers = ` + providers + `
  app {
    source    = "./apps/api"
    providers = ` + appProviders + `
  }
}
`
}

// TestReferencesAreGenuine checks that references keep working through the
// functions and conditionals that convert them, and that an object built by
// hand with the attributes of a reference is rejected, even when it names an
// object that exists.
func TestReferencesAreGenuine(t *testing.T) {
	const (
		needs        = `concat([stacks.net], [])`
		providers    = `[provider.aws, provider.aws.east]`
		appProviders = `{ "aws.east" = provider.aws.east }`
	)

	tests := []struct {
		name string
		src  string

		// detail is a substring of the only error, or empty when there must
		// be none.
		detail string
		line   int
	}{
		{
			name: "references",
			src:  refSource(needs, providers, appProviders),
		},
		{
			name: "references through the other env's stacks and a for expression",
			src:  refSource(`toset([for s in [envs[env.id].stacks.net] : s])`, `[for p in [provider.aws.east] : p]`, `null`),
		},
		{
			name:   "hand-built stack in needs",
			src:    refSource(`[{ id = "prod/net", env = "prod", description = "x" }]`, providers, appProviders),
			detail: `Expected a reference to a stack, such as stacks.network, but got an object that only has the attributes of one, for "prod/net".`,
			line:   21,
		},
		{
			name:   "hand-built provider",
			src:    refSource(needs, `[{ name = "aws", alias = "east", extra = 1 }]`, appProviders),
			detail: `but got an object that only has the attributes of one, for "aws.east".`,
			line:   22,
		},
		{
			name:   "hand-built provider passed to the app",
			src:    refSource(needs, providers, `{ "aws.east" = { name = "aws", alias = "east", extra = 1 } }`),
			detail: `The provider passed as "aws.east" must be a reference to a provider`,
			line:   25,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, diags, loader := loadSource(t, map[string]string{"curdle.hcl": tt.src})
			if tt.detail == "" {
				if diags.HasErrors() {
					t.Fatalf("unexpected errors:\n%s", formatDiags(loader, diags))
				}
				return
			}
			if len(diags) != 1 || diags[0].Summary != "Invalid reference" || !strings.Contains(diags[0].Detail, tt.detail) ||
				diags[0].Subject == nil || diags[0].Subject.Start.Line != tt.line {
				t.Errorf("want one error with detail %q on line %d, got:\n%s", tt.detail, tt.line, formatDiags(loader, diags))
			}
		})
	}
}

// TestHandBuiltEnvAndSecretSource checks the references that are resolved
// before the stacks are expanded.
func TestHandBuiltEnvAndSecretSource(t *testing.T) {
	for _, src := range []string{
		`env "dev" {}
env "prod" {
  after = [{ id = "dev", name = "dev", description = "", extra = 1 }]
}`,
		`env "dev" {}
stack "app" {
  envs = [{ id = "dev", name = "dev", description = "", extra = 1 }]
}`,
		`secret_source "vault" { command = ["vault"] }
secret "token" {
  source = { name = "vault", command = ["vault"], extra = 1 }
  key    = "TOKEN"
}`,
	} {
		_, diags, loader := loadSource(t, map[string]string{"curdle.hcl": src})
		if len(diags) != 1 || !strings.Contains(diags[0].Detail, "but got an object that only has the attributes of one") {
			t.Errorf("want one error about an object built by hand, got:\n%s", formatDiags(loader, diags))
		}
	}
}
