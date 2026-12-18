package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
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

// Scripts build explain's path argument from the paths that explain --json
// prints, so every one of them must name one setting, and joined with dots
// must be accepted back and name the setting it came from.
func TestExplainJSONPathsAreArguments(t *testing.T) {
	dir := t.TempDir()
	// A variable block, a backend that replaces another type and nested
	// blocks that a layer repeats, with and without labels, give paths with
	// labels and indexes.
	src := `defaults {
  backend "local" {}
}
env "dev" {}
stack "api" {
  envs = [envs.dev]
  variable "region" {
    type  = string
    value = "eu-north-1"
  }
  labels {
    team = "platform"
  }
  backend "s3" {
    bucket = "state"
    assume_role {
      role_arn = "a"
    }
    assume_role {
      role_arn = "b"
    }
    endpoint "sts" {
      url = "a"
    }
    endpoint "sts" {
      url = "b"
    }
  }
}
`
	if err := os.WriteFile(filepath.Join(dir, "curdle.hcl"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct{ dir, id string }{
		{dir, "dev/api"},
		{exampleDir, "prod/api"},
		{exampleDir, "backups/backup-storage"},
	} {
		settings := explainJSONPaths(t, tt.dir, tt.id)
		if len(settings) == 0 {
			t.Fatalf("explain %s printed no settings", tt.id)
		}
		seen := map[string][]string{}
		for _, s := range settings {
			arg := strings.Join(s.Path, ".")
			if other, ok := seen[arg]; ok {
				t.Errorf("explain %s prints the path %q for both %q and %q", tt.id, s.Path, other, s.HCLPath)
			}
			seen[arg] = s.HCLPath

			got := explainJSONPaths(t, tt.dir, tt.id, arg)
			if !slices.ContainsFunc(got, func(g explainJSONSetting) bool {
				return slices.Equal(g.Path, s.Path) && slices.Equal(g.HCLPath, s.HCLPath)
			}) {
				t.Errorf("explain %s %q does not print the setting %q, but %q", tt.id, arg, s.HCLPath, got)
			}
		}
	}
}

type explainJSONSetting struct {
	Path    []string `json:"path"`
	HCLPath []string `json:"hcl_path"`
}

// explainJSONPaths runs explain --json and returns the paths of every
// setting it prints.
func explainJSONPaths(t *testing.T, dir, id string, args ...string) []explainJSONSetting {
	t.Helper()

	args = append([]string{"explain", "--json", "--dir", dir, id}, args...)
	code, stdout, stderr := runCommand(t, args...)
	if code != 0 {
		t.Fatalf("%q: code %d, stderr %q", args, code, stderr)
	}
	var out struct {
		Settings []explainJSONSetting `json:"settings"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatal(err)
	}

	return out.Settings
}
