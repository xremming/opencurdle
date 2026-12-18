package main

import (
	"os"
	"strings"
	"testing"
)

func TestExplainText(t *testing.T) {
	t.Chdir(t.TempDir())
	src := `env "dev" {}

defaults {
  backend "local" {
    path = "x"
  }
}

stack "a" {
  envs = [envs.dev]
  backend "azurerm" {
    key = "a"
  }
}
`
	if err := os.WriteFile("curdle.hcl", []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		args []string
		want string
	}{
		{
			[]string{"dev/a"},
			`dev/a

dir                     = "dev/a"  built-in default
parallelism             = true     built-in default
include_with_dependents = false    built-in default
backend "azurerm"                  stack "a" (curdle.hcl:11), replaces backend "local" in defaults (curdle.hcl:4)
  key                   = "a"      stack "a" (curdle.hcl:12)
`,
		},
		// The header is wider than the setting below it, and its origin
		// still has a column of its own.
		{
			[]string{"dev/a", "backend"},
			`dev/a

backend "azurerm"  stack "a" (curdle.hcl:11), replaces backend "local" in defaults (curdle.hcl:4)
  key = "a"        stack "a" (curdle.hcl:12)
`,
		},
	}
	for _, tt := range tests {
		code, stdout, stderr := runCommand(t, append([]string{"explain", "--dir", "."}, tt.args...)...)
		if code != 0 || stdout != tt.want {
			t.Errorf("explain %q: code %d, stderr %q, stdout\n%s\nwant\n%s", tt.args, code, stderr, stdout, tt.want)
		}
	}
}

// TestExplainExactNumbers checks that explain shows numbers as the generated
// files have them, not rounded to a float64.
func TestExplainExactNumbers(t *testing.T) {
	t.Chdir(t.TempDir())
	src := `env "dev" {}

stack "a" {
  envs = [envs.dev]
  params {
    precise = 0.1234567890123456789
    tiny    = 1.5e-400
    small   = 0.000001
    plain   = 1234567.5
    smaller = -0.0000001
    huge    = 1000000000000000000000.5
  }
}
`
	if err := os.WriteFile("curdle.hcl", []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runCommand(t, "explain", "--dir", ".", "dev/a", "params")
	want := `dev/a

params
  huge    = 1.0000000000000000000005e+21  stack "a" (curdle.hcl:11)
  plain   = 1234567.5                     stack "a" (curdle.hcl:9)
  precise = 0.1234567890123456789         stack "a" (curdle.hcl:6)
  small   = 0.000001                      stack "a" (curdle.hcl:8)
  smaller = -1e-7                         stack "a" (curdle.hcl:10)
  tiny    = 1.5e-400                      stack "a" (curdle.hcl:7)
`
	if code != 0 || stdout != want {
		t.Errorf("explain: code %d, stderr %q, stdout\n%s\nwant\n%s", code, stderr, stdout, want)
	}

	code, stdout, stderr = runCommand(t, "explain", "--dir", ".", "--json", "dev/a", "params")
	for _, value := range []string{`"value": 0.1234567890123456789,`, `"value": 1.5e-400,`, `"value": 0.000001,`, `"value": 1234567.5,`, `"value": -1e-7,`, `"value": 1.0000000000000000000005e+21,`} {
		if code != 0 || !strings.Contains(stdout, value) {
			t.Errorf("explain --json: code %d, stderr %q, stdout does not contain %q:\n%s", code, stderr, value, stdout)
		}
	}
}
