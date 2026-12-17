package config

import (
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

func consoleEval(t *testing.T, console *Console, src string) (cty.Value, hcl.Diagnostics) {
	t.Helper()

	expr, diags := hclsyntax.ParseExpression([]byte(src), ConsoleFilename, hcl.InitialPos)
	if diags.HasErrors() {
		t.Fatalf("parsing %s: %s", src, diags.Error())
	}

	return console.Eval(expr)
}

func TestConsoleInstance(t *testing.T) {
	cfg := loadFixture(t)
	console, ok := cfg.Console("prod/auth-config")
	if !ok {
		t.Fatal("no console for prod/auth-config")
	}

	tests := []struct {
		src  string
		want cty.Value
	}{
		{`params.domain`, cty.StringVal("example.com")},
		{`stack.id`, cty.StringVal("prod/auth-config")},
		{`stack.labels["tf-env"]`, cty.StringVal("prod")},
		{`env.id`, cty.StringVal("prod")},
		{`stacks.auth-config.env`, cty.StringVal("prod")},
		{`local.state_bucket`, cty.StringVal("acme-terraform-state")},
		{`sort(data.json.tenants.tenants[*].id)`, cty.ListVal([]cty.Value{cty.StringVal("acme"), cty.StringVal("globex")})},
		{`[for tenant in data.json.tenants.tenants : tenant.id if length(tenant.domains) > 1]`, cty.TupleVal([]cty.Value{cty.StringVal("globex")})},
		{`secret_source.vault.name`, cty.StringVal("vault")},
		{`"Bearer ${secret.keycloak_password}"`, cty.StringVal("Bearer " + SecretPlaceholder("keycloak_password"))},
		{`needs.dns.zone`, cty.StringVal(OutputPlaceholder(OutputRef{Instance: "global/dns", Path: ".zone"}))},
		{`needs["global/dns"].records["a b"]`, cty.StringVal(OutputPlaceholder(OutputRef{Instance: "global/dns", Path: `.records["a b"]`}))},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			got, diags := consoleEval(t, console, tt.src)
			if diags.HasErrors() {
				t.Fatalf("unexpected diagnostics: %s", diags.Error())
			}
			got, _ = got.UnmarkDeep()
			if !got.RawEquals(tt.want) {
				t.Errorf("got %#v, want %#v", got, tt.want)
			}
		})
	}

	// Each expression reads outputs on its own, so a later expression may
	// use an output that an earlier one used in parts.
	if _, diags := consoleEval(t, console, `needs.dns.zone.name`); diags.HasErrors() {
		t.Errorf("unexpected diagnostics: %s", diags.Error())
	}
}

func TestConsoleMarksSecretsAndOutputs(t *testing.T) {
	cfg := loadFixture(t)
	console, _ := cfg.Console("prod/auth-config")

	val, diags := consoleEval(t, console, `secret.keycloak_password`)
	if diags.HasErrors() {
		t.Fatal(diags.Error())
	}
	if !val.HasMark(SecretRef{Name: "keycloak_password"}) {
		t.Errorf("the secret is not marked: %#v", val)
	}

	val, diags = consoleEval(t, console, `needs.dns.zone`)
	if diags.HasErrors() {
		t.Fatal(diags.Error())
	}
	if !val.HasMark(OutputRef{Instance: "global/dns", Path: ".zone"}) {
		t.Errorf("the output is not marked: %#v", val)
	}
}

func TestConsoleGlobal(t *testing.T) {
	cfg := loadFixture(t)
	console, ok := cfg.Console("")
	if !ok {
		t.Fatal("no global console")
	}

	for src, want := range map[string]cty.Value{
		`local.state_bucket`:                cty.StringVal("acme-terraform-state"),
		`envs.prod.stacks.network.id`:       cty.StringVal("prod/network"),
		`data.json.tenants.tenants[0].name`: cty.StringVal("Acme"),
		`required_provider.google.id`:       cty.StringVal("google"),
		`secret_source.vault.command[0]`:    cty.StringVal("vault-cli"),
	} {
		got, diags := consoleEval(t, console, src)
		if diags.HasErrors() {
			t.Errorf("%s: unexpected diagnostics: %s", src, diags.Error())
			continue
		}
		if !got.RawEquals(want) {
			t.Errorf("%s: got %#v, want %#v", src, got, want)
		}
	}
}

func TestConsoleErrors(t *testing.T) {
	cfg := loadFixture(t)
	global, _ := cfg.Console("")
	inst, _ := cfg.Console("prod/auth-config")

	tests := []struct {
		console *Console
		src     string
		want    string
	}{
		{global, `params.domain`, "params is only available in the context of a stack instance. Name the instance to evaluate expressions in its context, as in \"curdle console global/projects\"."},
		{global, `"${env.id}-${stack.name}"`, "env is only available in the context of a stack instance."},
		{global, `secret.keycloak_password`, "secret is only available in the context of a stack instance."},
		{global, `needs.dns.zone`, "needs is only available in the context of a stack instance."},
		{global, `nothing`, `There is no variable named "nothing".`},
		{global, `path.module`, `There is no variable named "path". path.module and the other values of path only exist when OpenTofu runs.`},
		{inst, `terraform.workspace`, "Stack instances take the place of workspaces"},
		{inst, `each.key`, "Use a for expression"},
		{inst, `needs.network.id`, "This stack instance does not need network, so it cannot read its outputs."},
		{inst, `needs.dns`, "Outputs of global/dns are read one at a time"},
		{inst, `params.missing`, `This object does not have an attribute named "missing".`},
		{inst, `upper(1, 2)`, "Function \"upper\" expects only 1 argument(s)."},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			_, diags := consoleEval(t, tt.console, tt.src)
			if !diags.HasErrors() {
				t.Fatal("expected an error")
			}
			if !strings.Contains(diags.Error(), tt.want) {
				t.Errorf("got %q, want it to contain %q", diags.Error(), tt.want)
			}
			for _, diag := range diags {
				if diag.Subject == nil || diag.Subject.Filename != ConsoleFilename {
					t.Errorf("diagnostic %q does not point at the console input", diag.Summary)
				}
			}
		})
	}
}

func TestConsoleUnknownInstance(t *testing.T) {
	cfg := loadFixture(t)
	if _, ok := cfg.Console("prod/missing"); ok {
		t.Error("got a console for an instance that does not exist")
	}
}

// TestConsoleChecksValues checks that the console rejects values whose
// placeholders a function changed, as the configuration does, with the range
// of the expression.
func TestConsoleChecksValues(t *testing.T) {
	cfg := loadFixture(t)
	console, _ := cfg.Console("prod/auth-config")

	for src, summary := range map[string]string{
		`tomap({ a = secret.keycloak_password, b = "p" })["b"]`: "Invalid use of a secret or output",
		`"\u0000curdle-secret:keycloak_password\u0000"`:         "Invalid character in string",
	} {
		t.Run(src, func(t *testing.T) {
			_, diags := consoleEval(t, console, src)
			if len(diags) != 1 || diags[0].Summary != summary {
				t.Fatalf("want one error %q, got %s", summary, diags)
			}
			subject := diags[0].Subject
			if subject == nil || subject.Filename != ConsoleFilename || subject.Start.Column != 1 || subject.End.Column != len(src)+1 {
				t.Errorf("subject = %v, want the whole expression", subject)
			}
		})
	}
}
