package main

import (
	"os"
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
