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

// Earlier versions listed the attributes of a variables block under
// "variables", so a path into it names the path that explain uses now.
func TestExplainVariablesPathHint(t *testing.T) {
	t.Chdir(t.TempDir())
	src := `env "dev" {}

stack "a" {
  envs = [envs.dev]
  variables {
    region = "eu"
  }
}
`
	if err := os.WriteFile("curdle.hcl", []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		path string
		want string
	}{
		{
			"variables",
			"The stack instance dev/a has no setting \"variables\".\n" +
				"Variables are listed as variable blocks, whichever form sets them. Use the path \"variable\" instead.\n",
		},
		{
			"variables.region",
			"The stack instance dev/a has no setting \"variables.region\".\n" +
				"An attribute of a variables block is listed as the value of its variable block. Use the path \"variable.region.value\" instead.\n",
		},
		{
			"variables.region.extra",
			"The stack instance dev/a has no setting \"variables.region.extra\".\n",
		},
		{
			"labels",
			"The stack instance dev/a has no setting \"labels\".\n",
		},
	}
	for _, tt := range tests {
		code, _, stderr := runCommand(t, "explain", "--dir", ".", "dev/a", tt.path)
		if code != 1 || stderr != tt.want {
			t.Errorf("explain dev/a %s: code %d, stderr\n%s\nwant\n%s", tt.path, code, stderr, tt.want)
		}
	}

	// The path the hint names exists.
	code, stdout, stderr := runCommand(t, "explain", "--dir", ".", "dev/a", "variable.region.value")
	if code != 0 || !strings.Contains(stdout, `value = "eu"`) {
		t.Errorf("explain dev/a variable.region.value: code %d, stderr %q, stdout\n%s", code, stderr, stdout)
	}
}

// TestExplainExactNumbers checks that explain shows numbers as the generated
