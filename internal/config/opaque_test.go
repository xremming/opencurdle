package config

import (
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function/stdlib"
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

	type opaqueCase struct {
		where  place
		expr   string
		detail string
	}
	tests := []opaqueCase{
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
		{app, `format("%.4s", needs.database.name)`, `The format verb "%.4s" cannot be applied to an output of another stack`},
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
		{provider, `trimspace(secret.token)`, "The trimspace function cannot be applied to a secret"},
		{provider, `try(secret.token, "x")`, "try cannot fall back from a secret"},
		{provider, `coalesce(secret.token, "x")`, "The coalesce function cannot be applied to a secret"},
		{provider, `secret.token == "" ? "a" : secret.token`, "A condition cannot depend on a secret"},
		{app, `local.flag && needs.database.enabled ? "a" : "b"`, "A condition cannot depend on an output of another stack"},
	}

	// An output may be a list, so anything that would use one as a
	// collection, or look at its type, could mean something else once
	// OpenTofu reads it.
	const structure = "because whether it is a string, a list or an object is only known when OpenTofu runs"
	for _, tt := range []struct{ expr, lead string }{
		{`flatten([needs.database.ids, ["x"]])`, "The flatten function cannot be applied to"},
		{`flatten([["x"], [needs.database.ids]])`, "The flatten function cannot be applied to"},
		{`formatlist("x-%s", needs.database.ids)`, "The formatlist function cannot be applied to"},
		{`formatlist("%s-%s", [needs.database.a, "x"]...)`, "The formatlist function cannot be applied to"},
		{`needs.database.ids[*]`, "A splat cannot be applied to"},
		{`needs.database.ids.*.id`, "A splat cannot be applied to"},
		{`"${needs.database.ids}"[*]`, "A splat cannot be applied to"},
		{`[for v in [needs.database.a] : v[*]]`, "A splat cannot be applied to"},
		{`[for id in needs.database.ids : id]`, "A for expression cannot iterate over"},
		{`{ for k, v in needs.database.tags : k => v }`, "A for expression cannot iterate over"},
		{`needs.database.ids[local.flag ? 0 : 1]`, "An element cannot be taken from"},
		{`(needs.database.ids)[0]`, "An element cannot be taken from"},
		{`[for v in [needs.database.a] : v.id]`, "An element cannot be taken from"},
		{`[for v in [needs.database.a] : v[0]]`, "An element cannot be taken from"},
		{`[for v in [{ a = "x" }, needs.database.a] : v.a]`, "An element cannot be taken from"},
		{`[for v in { a = needs.database.a } : v.id]`, "An element cannot be taken from"},
		{`[for v in [[needs.database.a]] : [for w in v : w.id]]`, "An element cannot be taken from"},
		{`[for v in [{ a = needs.database.ids }] : v.a[*]]`, "A splat cannot be applied to"},
		{`try(local.m.a, needs.database.tags).name`, "An element cannot be taken from"},
		{`concat(needs.database.ids, ["x"])`, "The concat function cannot be applied to"},
		{`concat(local.flag ? needs.database.ids : [], ["x"])`, "The concat function cannot be applied to"},
		{`concat(try(local.m.a, needs.database.ids), ["x"])`, "The concat function cannot be applied to"},
		{`concat(element([needs.database.ids], 0), ["x"])`, "The concat function cannot be applied to"},
		{`concat("${needs.database.ids}", ["x"])`, "The concat function cannot be applied to"},
		{`[for v in [needs.database.a] : concat(v, ["x"])]`, "The concat function cannot be applied to"},
		{`concat([needs.database.a, ["x"]]...)`, "The concat function cannot be applied to"},
		{`concat([for v in local.names : needs.database.a]...)`, "The concat function cannot be applied to"},
		{`concat(needs.database.lists...)`, `"..." cannot expand`},
		{`format("%s %s", needs.database.args...)`, `"..." cannot expand`},
		{`coalescelist(needs.database.ids, ["x"])`, "The coalescelist function cannot be applied to"},
		{`merge(needs.database.tags, { a = "b" })`, "The merge function cannot be applied to"},
		{`element(needs.database.ids, 0)`, "The element function cannot be applied to"},
		{`slice(needs.database.ids, 0, 1)`, "The slice function cannot be applied to"},
		{`reverse(needs.database.ids)`, "The reverse function cannot be applied to"},
		{`chunklist(needs.database.ids, 1)`, "The chunklist function cannot be applied to"},
		{`keys(needs.database.tags)`, "The keys function cannot be applied to"},
		{`values(needs.database.tags)`, "The values function cannot be applied to"},
		{`lookup(needs.database.tags, "a", null)`, "The lookup function cannot be applied to"},
		{`zipmap(local.names, needs.database.ids)`, "The zipmap function cannot be applied to"},
		{`join(",", needs.database.ids)`, "The join function cannot be applied to"},
		{`length(needs.database.ids)`, "The length function cannot be applied to"},
		{`tolist([needs.database.a, "x"])`, "The tolist function cannot be applied to"},
		{`tomap({ a = needs.database.a })`, "The tomap function cannot be applied to"},
		{`toset([needs.database.a])`, "The toset function cannot be applied to"},
		{`tostring(needs.database.a)`, "The tostring function cannot be applied to"},
	} {
		tests = append(tests, opaqueCase{app, tt.expr, tt.lead + " an output of another stack, " + structure})
	}

	// A secret is always a string, so only its value is unknown.
	const secretStructure = "a secret is a string whose value is not known until OpenTofu runs"
	for _, tt := range []struct{ expr, lead string }{
		{`concat(secret.token, ["x"])`, "The concat function cannot be applied to"},
		{`secret.token[*]`, "A splat cannot be applied to"},
		{`[for c in secret.token : c]`, "A for expression cannot iterate over"},
		{`[for s in [secret.token] : s.id]`, "An element cannot be taken from"},
		{`tostring(secret.token)`, "The tostring function cannot be applied to"},
		{`length(secret.token)`, "The length function cannot be applied to"},
	} {
		tests = append(tests, opaqueCase{provider, tt.expr, tt.lead + " a secret: " + secretStructure})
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
		{app: `formatlist("x-%s", [needs.database.a, "b"])`},
		{app: `formatlist("%s-%s", [[needs.database.a], ["b"]]...)`},
		{app: `concat(local.flag ? [needs.database.a] : [], ["b"])`},
		{app: `concat([for v in local.names : [needs.database.a]]...)`},
		{app: `coalescelist([needs.database.a], ["b"])`},
		{app: `chunklist([needs.database.a, "b"], 1)`},
		{app: `slice([needs.database.a, "b"], 0, 1)`},
		{app: `reverse([needs.database.a, "b"])`},
		{app: `keys({ a = needs.database.a })`},
		{app: `values({ a = needs.database.a })`},
		{app: `zipmap(local.names, [needs.database.a, "b"])`},
		{app: `format("%s", "${needs.database.a}")`},
		{app: `[needs.database.a, "b"][*]`},
		{app: `[{ a = needs.database.a }][*].a`},
		{app: `[for v in local.names : { a = needs.database.a }][0].a`},
		// An iterator over lists and objects written out in the expression
		// is one of them, so steps into it reach the outputs they hold.
		{app: `[for v in [{ id = needs.database.a }] : v.id]`},
		{app: `[for v in [{ name = "a", id = needs.database.a }] : "${v.name}=${v.id}"]`},
		{app: `[for v in [[needs.database.a, "b"]] : v[0]]`},
		{app: `[for v in [{ id = needs.database.a }] : v[local.flag ? "id" : "x"]]`},
		{app: `[for v in [[needs.database.a]] : concat(v, ["b"])]`},
		{app: `{ for k, v in { a = { id = needs.database.a } } : k => v.id }`},
		{app: `[for v in [for n in local.names : { id = needs.database.a }] : v.id]`},
		{app: `needs.database.ids[0]`},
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

func TestFormatVerbsOnSecretsAndOutputs(t *testing.T) {
	tests := []struct {
		// expr is a provider argument, where secrets are available, so the
		// error is on line 11.
		expr string

		// detail is a substring of the expected error, or empty when the
		// expression is valid.
		detail string
	}{
		{expr: `format("%s", secret.token)`},
		{expr: `format("%[1]s", secret.token)`},
		{expr: `format("100%% %s", secret.token)`},
		{expr: `format("%d %s", 1, secret.token)`},
		{expr: `format("%s %[1]s", secret.token)`},
		{expr: `formatlist("%s", [secret.token])`},
		{expr: `format("%s %s", ["a", secret.token]...)`},
		{expr: `format(local.pattern, "a")`},
		{expr: `format("%q", secret.token)`, detail: `The format verb "%q" cannot be applied to a secret`},
		{expr: `format("%v", secret.token)`, detail: `The format verb "%v"`},
		// %v writes the list as JSON, escaping the placeholder in it, while
		// the other secret keeps the result's mark backed.
		{expr: `format("%s %v", secret.token, [secret.token])`, detail: `The format verb "%v"`},
		{expr: `formatlist("%v", [[secret.token]])`, detail: `The format verb "%v"`},
		{expr: `format("%#v", secret.token)`, detail: `The format verb "%#v"`},
		{expr: `format("%.3s", secret.token)`, detail: `The format verb "%.3s"`},
		{expr: `format("%40s", secret.token)`, detail: `The format verb "%40s"`},
		{expr: `format("%-30s|", secret.token)`, detail: `The format verb "%-30s"`},
		{expr: `format("%05s", secret.token)`, detail: `The format verb "%05s"`},
		{expr: `format("%d %q", 1, secret.token)`, detail: `The format verb "%q"`},
		{expr: `format("%s %[1]q", secret.token)`, detail: `The format verb "%[1]q"`},
		{expr: `format("%s %q", ["a", secret.token]...)`, detail: `The format verb "%q"`},
		{expr: `formatlist("%q", [secret.token])`, detail: `The format verb "%q"`},
		{expr: `format(local.pattern, secret.token)`, detail: "The format string must be a literal when a secret is formatted"},
	}

	for _, tt := range tests {
		t.Run(tt.expr, func(t *testing.T) {
			src := strings.Replace(opaqueSource(`"a"`, `"b"`, tt.expr), "m     = {}", "m     = {}\n  pattern = \"%s\"", 1)
			_, diags, loader := loadSource(t, map[string]string{"curdle.hcl": src})
			if tt.detail == "" {
				if diags.HasErrors() {
					t.Errorf("unexpected errors:\n%s", formatDiags(loader, diags))
				}
				return
			}
			if len(diags) != 1 || !strings.Contains(diags[0].Detail, tt.detail) || diags[0].Subject.Start.Line != 11 {
				t.Errorf("want one error with detail %q on line 11, got:\n%s", tt.detail, formatDiags(loader, diags))
			}
		})
	}
}

// TestScanFormat checks the verbs that scanFormat calls plain against what
// cty's format function does with a placeholder: a plain verb must insert it
// as it is, and the verbs rejected for secrets must not.
func TestScanFormat(t *testing.T) {
	placeholder := cty.StringVal(SecretPlaceholder("token"))
	keeps := func(format string) bool {
		got, err := stdlib.Format(cty.StringVal(format), placeholder)
		if err != nil {
			t.Fatalf("format(%q): %s", format, err)
		}
		empty, err := stdlib.Format(cty.StringVal(format), cty.StringVal(""))
		if err != nil {
			t.Fatalf("format(%q): %s", format, err)
		}
		s := got.AsString()
		return strings.Contains(s, placeholder.AsString()) && strings.Replace(s, placeholder.AsString(), "", 1) == empty.AsString()
	}

	for _, format := range []string{"%s", "%v", "%[1]s", "%[1]v", "a%sb", "%q", "%#v", "%.3s", "%40s", "%-30s", "%05s"} {
		verbs, ok := scanFormat(format)
		if !ok || len(verbs) != 1 {
			t.Errorf("scanFormat(%q) = %v, %t", format, verbs, ok)
			continue
		}
		if verbs[0].plain && !keeps(format) {
			t.Errorf("%q is plain, but changes the placeholder", format)
		}
		// %v keeps a string intact, but not a list or an object that holds
		// one, and the type is not known before evaluation.
		if !verbs[0].plain && keeps(format) && !strings.HasSuffix(format, "v") {
			t.Errorf("%q is not plain, but keeps the placeholder", format)
		}
	}
	if got, err := stdlib.Format(cty.StringVal("%v"), cty.TupleVal([]cty.Value{placeholder})); err != nil || strings.Contains(got.AsString(), placeholder.AsString()) {
		t.Errorf(`format("%%v") of a tuple = %#v, %v, want the placeholder changed`, got, err)
	}

	verbs, ok := scanFormat("%% %d %[3]s %v %*d")
	if ok {
		t.Errorf("a * width is accepted: %v", verbs)
	}
	verbs, ok = scanFormat("%% %d %[3]s %v")
	want := []formatVerb{{raw: "%d", arg: 1}, {raw: "%[3]s", arg: 3, plain: true}, {raw: "%v", arg: 4}}
	if !ok || !slices.Equal(verbs, want) {
		t.Errorf("scanFormat = %v, %t, want %v", verbs, ok, want)
	}
	for _, invalid := range []string{"%", "%-", "%[0]s", "%[1s", "%[]s", "%5"} {
		if verbs, ok := scanFormat(invalid); ok {
			t.Errorf("scanFormat(%q) = %v, want it rejected", invalid, verbs)
		}
	}
}

// TestDisallowedOpaqueReferenceIsReportedOnce checks that a secret or an
// output used where it is not allowed is reported as such, without a second
// error about how it is used.
func TestDisallowedOpaqueReferenceIsReportedOnce(t *testing.T) {
	tests := []struct{ old, new, detail string }{
		{"flag  = true", "flag  = upper(secret.token)", "secret cannot be referenced in local values"},
		{"needs = [stacks.database]", "needs = [stacks.database]\n  params {\n    x = concat(needs.database.ids, [])\n  }", "needs cannot be referenced in params"},
	}

	for _, tt := range tests {
		t.Run(tt.new, func(t *testing.T) {
			src := strings.Replace(opaqueSource(`"a"`, `"b"`, `"c"`), tt.old, tt.new, 1)
			_, diags, loader := loadSource(t, map[string]string{"curdle.hcl": src})
			if len(diags) != 1 || diags[0].Summary != "Reference not allowed here" || !strings.Contains(diags[0].Detail, tt.detail) {
				t.Errorf("want one error %q, got:\n%s", tt.detail, formatDiags(loader, diags))
			}
		})
	}
}
