package config

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/zclconf/go-cty/cty"
)

func TestParseTemplate(t *testing.T) {
	dns := OutputRef{Instance: "global/dns", Path: `.zones["a"]`}

	tests := []struct {
		name string
		s    string
		want Template

		// invalid reports that the string must be rejected.
		invalid bool
	}{
		{name: "empty", s: "", want: nil},
		{name: "text only", s: "plain ${text}", want: Template{{Text: "plain ${text}"}}},
		{
			name: "text around a secret",
			s:    "Bearer " + SecretPlaceholder("token") + "!",
			want: Template{{Text: "Bearer "}, {Secret: "token"}, {Text: "!"}},
		},
		{
			name: "adjacent placeholders",
			s:    SecretPlaceholder("a") + OutputPlaceholder(dns) + SecretPlaceholder("b"),
			want: Template{{Secret: "a"}, {Output: &dns}, {Secret: "b"}},
		},
		{name: "truncated", s: "a" + SecretPlaceholder("token")[:10], invalid: true},
		{name: "unknown kind", s: "\x00curdle-variable:x\x00", invalid: true},
		{name: "empty secret name", s: SecretPlaceholder(""), invalid: true},
		{name: "empty instance", s: OutputPlaceholder(OutputRef{Path: ".x"}), invalid: true},
		{name: "empty path", s: OutputPlaceholder(OutputRef{Instance: "dev/a"}), invalid: true},
		{name: "NUL in text", s: "a\x00b", invalid: true},
		{name: "NUL after a placeholder", s: SecretPlaceholder("a") + "\x00", invalid: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseTemplate(tt.s)
			if tt.invalid {
				if err == nil {
					t.Fatalf("want an error, got %#v", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("parts (-want +got):\n%s", diff)
			}
		})
	}
}

func TestTemplateOf(t *testing.T) {
	marked := cty.StringVal("a" + SecretPlaceholder("x")).Mark(SecretRef{Name: "x"})
	got, err := TemplateOf(marked)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(Template{{Text: "a"}, {Secret: "x"}}, got); diff != "" {
		t.Errorf("parts (-want +got):\n%s", diff)
	}

	for _, v := range []cty.Value{cty.NullVal(cty.String), cty.UnknownVal(cty.String), cty.NumberIntVal(1)} {
		if _, err := TemplateOf(v); err == nil {
			t.Errorf("TemplateOf(%#v) succeeded", v)
		}
	}
}

func TestTemplateFormat(t *testing.T) {
	secret := SecretPlaceholder("token")
	output := OutputPlaceholder(OutputRef{Instance: "dev/db", Path: ".name"})

	tests := []struct {
		s    string
		want string
	}{
		{"plain", "plain"},
		{"a${b}%{c}", "a$${b}%%{c}"},
		{"$" + secret, `${"$"}${secret.token}`},
		{"a$$" + secret, `a${"$$"}${secret.token}`},
		{"a$$$" + secret, `a${"$$$"}${secret.token}`},
		{"$" + output, `${"$"}${needs["dev/db"].name}`},
		{"a$$" + output, `a${"$$"}${needs["dev/db"].name}`},
		{"a$$$" + output, `a${"$$$"}${needs["dev/db"].name}`},
		{"${$" + secret, `$${${"$"}${secret.token}`},
		{secret + "$", `${secret.token}$`},
		{secret + "$$", `${secret.token}$$`},
		{secret + "${" + secret, `${secret.token}$${${secret.token}`},
		{"%{" + secret, `%%{${secret.token}`},
	}

	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			tmpl, err := ParseTemplate(tt.s)
			if err != nil {
				t.Fatal(err)
			}
			if got := tmpl.Format(StringPart.Expr, nil); got != tt.want {
				t.Errorf("Format = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestTemplateFormatText(t *testing.T) {
	tmpl, err := ParseTemplate(`say "$$` + SecretPlaceholder("token"))
	if err != nil {
		t.Fatal(err)
	}

	// The text function sees literal text only: the interpolation that
	// writes the "$" signs is HCL source, whose quotes must stay as they are.
	var seen []string
	got := tmpl.Format(StringPart.Expr, func(s string) string {
		seen = append(seen, s)
		return "<" + s + ">"
	})
	if want := `<say ">${"$$"}${secret.token}`; got != want {
		t.Errorf("Format = %s, want %s", got, want)
	}
	if diff := cmp.Diff([]string{`say "`}, seen); diff != "" {
		t.Errorf("text calls (-want +got):\n%s", diff)
	}
}

func TestTemplateResolve(t *testing.T) {
	tmpl, err := ParseTemplate("Bearer " + SecretPlaceholder("token") + "!")
	if err != nil {
		t.Fatal(err)
	}

	got, err := tmpl.Resolve(func(p StringPart) (string, error) { return "<" + p.Secret + ">", nil })
	if err != nil || got != "Bearer <token>!" {
		t.Errorf("Resolve = %q, %v", got, err)
	}

	errMissing := errors.New("missing")
	if _, err := tmpl.Resolve(func(StringPart) (string, error) { return "", errMissing }); !errors.Is(err, errMissing) {
		t.Errorf("Resolve error = %v, want %v", err, errMissing)
	}
}

func TestStringPartExpr(t *testing.T) {
	tests := []struct {
		part StringPart
		want string
	}{
		{StringPart{Secret: "token"}, "secret.token"},
		{StringPart{Output: &OutputRef{Instance: "global/dns", Path: `.zones["a"]`}}, `needs["global/dns"].zones["a"]`},
		{StringPart{Text: "text"}, ""},
	}

	for _, tt := range tests {
		if got := tt.part.Expr(); got != tt.want {
			t.Errorf("Expr() = %s, want %s", got, tt.want)
		}
	}
}

func TestRemoteStateName(t *testing.T) {
	if got := RemoteStateName("global/dns"); got != "global_dns" {
		t.Errorf("RemoteStateName = %s", got)
	}
}

func TestReadablePlaceholders(t *testing.T) {
	const explanation = " Secrets and outputs of other stacks are only known when OpenTofu runs, so they can only be used as they are or inserted into strings."

	tests := []struct {
		detail string
		want   string
	}{
		{"No placeholder here.", "No placeholder here."},
		{
			`Got "Bearer \x00curdle-secret:token\x00".`,
			`Got "Bearer ${secret.token}".` + explanation,
		},
		{
			`Got "\x00curdle-output:global/dns\x01.zones[\"a\"]\x00".`,
			`Got "${needs[\"global/dns\"].zones[\"a\"]}".` + explanation,
		},
	}

	for _, tt := range tests {
		if got := readablePlaceholders(tt.detail); got != tt.want {
			t.Errorf("readablePlaceholders(%s) =\n%s\nwant\n%s", tt.detail, got, tt.want)
		}
	}
}
