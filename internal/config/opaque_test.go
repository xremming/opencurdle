package config

import (
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
)

// opaqueSource returns a configuration whose api stack reads outputs of the
// database stack in its app argument on line 24, and uses a secret in its
// environment on line 27 and in its provider configuration on line 11.
func opaqueSource(app, env, provider string) string {
	return `env "dev" {}
secret_source "vault" { command = ["vault"] }
secret "token" {
  source = secret_source.vault
  key    = "T"
}
required_provider "p" {
  source  = "acme/p"
  version = "1.0"
}
provider "p" { value = ` + provider + ` }
locals {
  flag  = true
  names = ["a", "b"]
  m     = {}
}
stack "database" { envs = [envs.dev] }
stack "api" {
  envs = [envs.dev]
  needs = [stacks.database]
  providers = [provider.p]
  app {
    source = "./apps/api"
    value  = ` + app + `
  }
  environment {
    TOKEN = ` + env + `
  }
}`
}

func TestOpaqueUsesAreRejected(t *testing.T) {
	type place int
	const (
		app place = iota
		env
		provider
	)
	lines := map[place]int{app: 24, env: 27, provider: 11}

	tests := []struct {
		where  place
		expr   string
		detail string
	}{
		{app, `try(needs.database.name, "default")`, "try cannot fall back from an output of another stack"},
		{app, `coalesce(needs.database.zone, "example.com")`, "The coalesce function cannot be applied to an output of another stack"},
		{app, `needs.database.name != "" ? needs.database.name : "fallback"`, "A condition cannot depend on an output of another stack"},
		{app, `lower(needs.database.Name)`, "The lower function"},
		{app, `replace(needs.database.zone_name, ".", "-")`, "The replace function"},
		{app, `trimspace(needs.database.x)`, "The trimspace function"},
		{app, `length(needs.database.subnets)`, "The length function"},
		{app, `format(needs.database.pattern, "x")`, "The format function"},
		{app, `join(needs.database.separator, ["a", "b"])`, "The join function"},
		{app, `tonumber(needs.database.port)`, "The tonumber function"},
		{app, `can(needs.database.a)`, "can cannot test an output of another stack"},
		{app, `!needs.database.enabled`, "An operator cannot be applied to an output of another stack"},
		{app, `local.m[needs.database.key]`, "An output of another stack cannot be used as an index"},
		{app, `[for v in [needs.database.a] : upper(v)]`, "The upper function"},
		{app, `[for v in [needs.database.a] : v if v != ""]`, "A for expression's condition cannot depend on an output of another stack"},
		{app, `format([needs.database.pattern, "x"]...)`, "The format function"},
		{app, `{ (needs.database.a) = "v" }`, "An output of another stack cannot be used as an object key"},
		{app, `{ for k in local.names : "${k}-${needs.database.a}" => k }`, "An output of another stack cannot be used as an object key"},
		{app, `{ for v in [needs.database.a] : v => 1 }`, "An output of another stack cannot be used as an object key"},
		{provider, `{ (secret.token) = "v" }`, "A secret cannot be used as an object key"},
		{provider, `{ "${secret.token}" = 1 }`, "A secret cannot be used as an object key"},
		{provider, `{ for k in local.names : secret.token => k }`, "A secret cannot be used as an object key"},
		{provider, `{ for s in [secret.token] : s => 1 }`, "A secret cannot be used as an object key"},
		{env, `upper(secret.token)`, "The upper function cannot be applied to a secret"},
		{env, `jsonencode(secret.token)`, "The jsonencode function cannot be applied to a secret"},
		{env, `secret.token == "" ? "a" : "b"`, "A condition cannot depend on a secret"},
		{provider, `lower(secret.token)`, "The lower function cannot be applied to a secret"},
	}

	for _, tt := range tests {
		t.Run(tt.expr, func(t *testing.T) {
			src := map[place]string{app: `"a"`, env: `"b"`, provider: `"c"`}
			src[tt.where] = tt.expr
			_, diags, loader := loadSource(t, map[string]string{
				"curdle.hcl": opaqueSource(src[app], src[env], src[provider]),
			})

			var found []*hcl.Diagnostic
			for _, diag := range diags {
				if diag.Summary == "Invalid use of a secret or output" {
					found = append(found, diag)
				}
			}
			// A misuse inside another one, such as the comparison in a
			// condition, is reported once.
			if len(found) != 1 {
				t.Fatalf("want one invalid use, got:\n%s", formatDiags(loader, diags))
			}
			if !strings.Contains(found[0].Detail, tt.detail) || found[0].Subject.Start.Line != lines[tt.where] {
				t.Errorf("want detail %q on line %d, got:\n%s", tt.detail, lines[tt.where], formatDiags(loader, diags))
			}
		})
	}
}

func TestOpaqueUsesThatKeepTheReference(t *testing.T) {
	tests := []struct{ app, env, provider string }{
		{app: `needs.database.name`},
		{app: `"https://${needs.database.host}/"`},
		{app: `format("%s:%s", needs.database.host, "5432")`},
		{app: `join(",", [needs.database.a, "b"])`},
		{app: `concat([needs.database.a], ["b"])`},
		{app: `concat([[needs.database.a], ["b"]]...)`},
		{app: `merge({ a = needs.database.a }, { b = "c" })`},
		{app: `element([needs.database.a, "b"], 0)`},
		{app: `lookup({ a = needs.database.a }, "a", null)`},
		{app: `lookup(local.m, "a", needs.database.a)`},
		{app: `tostring(needs.database.a)`},
		{app: `try(local.m.missing, needs.database.a)`},
		{app: `local.flag ? needs.database.a : "b"`},
		{app: `[for v in local.names : "${v}-${needs.database.a}"]`},
		{app: `[for v in local.names : v if v != ""]`},
		{app: `{ for k, v in { a = needs.database.a } : k => v if k != "" }`},
		{app: `needs.database.subnets["europe-west1"].id`},
		// A bare name as a key is literal text, not a reference.
		{app: `{ needs = needs.database.a }`},
		{provider: `{ secret = secret.token }`},
		{env: `"Bearer ${secret.token}"`},
		{provider: `format("Bearer %s", secret.token)`},
	}

	for _, tt := range tests {
		name := tt.app + tt.env + tt.provider
		t.Run(name, func(t *testing.T) {
			src := map[string]string{"app": `"a"`, "env": `"b"`, "provider": `"c"`}
			for key, val := range map[string]string{"app": tt.app, "env": tt.env, "provider": tt.provider} {
				if val != "" {
					src[key] = val
				}
			}
			_, diags, loader := loadSource(t, map[string]string{
				"curdle.hcl": opaqueSource(src["app"], src["env"], src["provider"]),
			})
			if diags.HasErrors() {
				t.Errorf("unexpected errors:\n%s", formatDiags(loader, diags))
			}
		})
	}
}
