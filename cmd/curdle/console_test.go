package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
	"github.com/zclconf/go-cty/cty/function/stdlib"

	"github.com/xremming/opencurdle/internal/config"
)

func TestFormatValue(t *testing.T) {
	secret := cty.StringVal(config.SecretPlaceholder("token")).Mark(config.SecretRef{Name: "token"})
	output := cty.StringVal(config.OutputPlaceholder(config.OutputRef{Instance: "global/dns", Path: `.zones["a b"]`}))

	tests := []struct {
		name string
		val  cty.Value
		want string
	}{
		{"string", cty.StringVal("example.com"), `"example.com"`},
		{"escapes", cty.StringVal("say \"hi\"\\ \t\r\x01 ${x} %{y} é"), `"say \"hi\"\\ \t\r\u0001 $${x} %%{y} é"`},
		{"number", cty.NumberFloatVal(1.5), "1.5"},
		{"big number", cty.MustParseNumberVal("12345678901234567890"), "12345678901234567890"},
		{"bool", cty.True, "true"},
		{"null", cty.NullVal(cty.String), "null"},
		{"unknown", cty.UnknownVal(cty.String), "(unknown)"},
		{"empty tuple", cty.EmptyTupleVal, "[]"},
		{"empty object", cty.EmptyObjectVal, "{}"},
		{"empty list", cty.ListValEmpty(cty.String), "tolist([])"},
		{"tuple", cty.TupleVal([]cty.Value{cty.StringVal("a"), cty.NumberIntVal(1)}), "[\n  \"a\",\n  1,\n]"},
		{"list", cty.ListVal([]cty.Value{cty.StringVal("a")}), "tolist([\n  \"a\",\n])"},
		{"set", cty.SetVal([]cty.Value{cty.StringVal("a")}), "toset([\n  \"a\",\n])"},
		{"map", cty.MapVal(map[string]cty.Value{"a b": cty.True}), "tomap({\n  \"a b\" = true\n})"},
		{
			"nested object",
			cty.ObjectVal(map[string]cty.Value{
				"list": cty.TupleVal([]cty.Value{cty.ObjectVal(map[string]cty.Value{"x": cty.NumberIntVal(1)})}),
				"name": cty.StringVal("api"),
			}),
			"{\n  \"list\" = [\n    {\n      \"x\" = 1\n    },\n  ]\n  \"name\" = \"api\"\n}",
		},
		{"heredoc", cty.StringVal("a\n  b\n"), "<<EOT\na\n  b\nEOT"},
		{"heredoc delimiter in text", cty.StringVal("EOT\nEOT_\n"), "<<EOT__\nEOT\nEOT_\nEOT__"},
		{"heredoc with interpolation", cty.StringVal("${x}\nb\n"), "<<EOT\n$${x}\nb\nEOT"},
		{
			"nested heredoc",
			cty.ObjectVal(map[string]cty.Value{"script": cty.StringVal("a\n  b\n")}),
			"{\n  \"script\" = <<-EOT\n  a\n    b\n  EOT\n}",
		},
		{
			// A nested heredoc whose lines are all indented would lose
			// that indentation, so the string stays quoted.
			"nested indented lines",
			cty.ObjectVal(map[string]cty.Value{"script": cty.StringVal("  a\n  b\n")}),
			"{\n  \"script\" = \"  a\\n  b\\n\"\n}",
		},
		{"no trailing newline", cty.StringVal("a\nb"), `"a\nb"`},
		{"secret", secret, `"${secret.token}"`},
		{"secret in text", cty.StringVal("Bearer " + config.SecretPlaceholder("token")), `"Bearer ${secret.token}"`},
		{"output", output, `"${needs["global/dns"].zones["a b"]}"`},
		{"dollar before secret", cty.StringVal("$$" + config.SecretPlaceholder("token")), `"${"$$"}${secret.token}"`},
		{"marked collection", cty.TupleVal([]cty.Value{secret}).Mark("other"), "[\n  \"${secret.token}\",\n]"},
		{
			// tolist moves the marks of its elements onto the list.
			"list of strings with a reference",
			cty.ListVal([]cty.Value{cty.StringVal(config.SecretPlaceholder("token")), cty.StringVal("a$")}).Mark(config.SecretRef{Name: "token"}),
			"tolist([\n  \"${secret.token}\",\n  \"a$\",\n])",
		},
		{
			"key with template sequences",
			cty.ObjectVal(map[string]cty.Value{"${k}": output}),
			"{\n  \"$${k}\" = \"${needs[\"global/dns\"].zones[\"a b\"]}\"\n}",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := formatValue(tt.val)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tt.want)
			}
		})
	}
}

// TestFormatValueRoundTrip checks that the output is HCL that evaluates to
// the value it was formatted from.
func TestFormatValueRoundTrip(t *testing.T) {
	ctx := &hcl.EvalContext{Functions: map[string]function.Function{
		"tolist": stdlib.MakeToFunc(cty.List(cty.DynamicPseudoType)),
		"toset":  stdlib.MakeToFunc(cty.Set(cty.DynamicPseudoType)),
		"tomap":  stdlib.MakeToFunc(cty.Map(cty.DynamicPseudoType)),
	}}

	strs := []string{
		"", "plain", "quote \" backslash \\", "tab\there", "cr\r\n", "ctl \x01\x7f",
		"${x}", "%{if}", "$${x}", "$$", "$", "%", "$ {", "100%",
		"a\nb\n", "a\n  b\n", "  a\n  b\n", "\tx\n\ty\n", "a\n\nb\n", "a\n  \n\t\nb\n", "EOT\nx\n", "a\nb",
		"emoji 🦆", "\U0001F600\n\u2028\n",
	}
	var vals []cty.Value
	for _, s := range strs {
		vals = append(vals, cty.StringVal(s))
	}
	for _, s := range strs {
		vals = append(vals, cty.ObjectVal(map[string]cty.Value{
			s + "key": cty.TupleVal([]cty.Value{cty.StringVal(s), cty.MapVal(map[string]cty.Value{"k": cty.StringVal(s)})}),
		}))
	}
	vals = append(vals,
		cty.NumberFloatVal(-0.25),
		cty.ListVal([]cty.Value{cty.NumberIntVal(1), cty.NumberIntVal(2)}),
		cty.SetVal([]cty.Value{cty.StringVal("b"), cty.StringVal("a")}),
	)

	for _, val := range vals {
		text, err := formatValue(val)
		if err != nil {
			t.Errorf("%#v: %s", val, err)
			continue
		}
		// The console prints a newline after every value, which a heredoc's
		// closing delimiter needs.
		expr, diags := hclsyntax.ParseExpression([]byte(text+"\n"), "test", hcl.InitialPos)
		if diags.HasErrors() {
			t.Errorf("%#v formatted as\n%s\ndoes not parse: %s", val, text, diags.Error())
			continue
		}
		got, diags := expr.Value(ctx)
		if diags.HasErrors() {
			t.Errorf("%#v formatted as\n%s\ndoes not evaluate: %s", val, text, diags.Error())
			continue
		}
		if !got.RawEquals(val) {
			t.Errorf("%#v formatted as\n%s\nevaluates to %#v", val, text, got)
		}
	}
}

func runConsole(t *testing.T, input string, args ...string) (code int, stdout, stderr string) {
	t.Helper()

	var out, errOut bytes.Buffer
	code = run(append([]string{"console", "--dir", fixture(t)}, args...), strings.NewReader(input), &out, &errOut)

	return code, out.String(), errOut.String()
}

func TestConsoleCommand(t *testing.T) {
	code, stdout, stderr := runConsole(t, "params.domain\n\n  stack.id  \nneeds.dns.zone\n\"Bearer ${secret.keycloak_password}\"", "prod/auth-config")
	if code != 0 || stderr != "" {
		t.Fatalf("code %d, stderr %q", code, stderr)
	}
	want := `"example.com"
"prod/auth-config"
"${needs["global/dns"].zone}"
"Bearer ${secret.keycloak_password}"
`
	if stdout != want {
		t.Errorf("got:\n%s\nwant:\n%s", stdout, want)
	}
}

func TestConsoleCommandGlobal(t *testing.T) {
	code, stdout, stderr := runConsole(t, "envs.prod.stacks.network.id\nexit\nlocal.ignored_after_exit\n")
	if code != 0 || stderr != "" {
		t.Fatalf("code %d, stderr %q", code, stderr)
	}
	if stdout != "\"prod/network\"\n" {
		t.Errorf("got %q", stdout)
	}
}

func TestConsoleCommandErrors(t *testing.T) {
	// Every line is evaluated, and a failed one makes the exit status 1.
	code, stdout, stderr := runConsole(t, "params.missing\nparams.domain\nupper(secret.keycloak_password)\n(\n", "prod/auth-config")
	if code != 1 {
		t.Errorf("exit status %d, want 1", code)
	}
	if stdout != "\"example.com\"\n" {
		t.Errorf("got stdout %q", stdout)
	}
	for _, want := range []string{
		"Error: Unsupported attribute",
		"on <console-input> line 1:",
		"1: params.missing",
		"Error: Invalid use of a secret or output",
		"Error: Missing expression",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr does not contain %q:\n%s", want, stderr)
		}
	}
	if strings.Contains(stderr, "\x00") {
		t.Errorf("stderr contains a raw placeholder:\n%q", stderr)
	}

	code, _, stderr = runConsole(t, "params.domain\n")
	if code != 1 || !strings.Contains(stderr, "Error: Reference needs a stack instance") {
		t.Errorf("code %d, stderr %q", code, stderr)
	}

	code, _, stderr = runConsole(t, "", "prod/missing")
	if code != 1 || !strings.Contains(stderr, `No stack instance "prod/missing" exists.`) {
		t.Errorf("code %d, stderr %q", code, stderr)
	}

	code, _, stderr = runConsole(t, "", "prod/network", "prod/database")
	if code != 1 || !strings.Contains(stderr, `"console" takes at most one stack instance`) {
		t.Errorf("code %d, stderr %q", code, stderr)
	}
}
