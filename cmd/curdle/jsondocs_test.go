package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/xremming/opencurdle/internal/config"
)

// The JSON outputs are a documented contract, so every field they print must
// be named in the JSON output section of the CLI reference. These tests catch
// a field that is added to the output but not to the documentation.

// cliSection returns the section of the CLI reference under a "## " heading,
// up to the next one.
func cliSection(t *testing.T, heading string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "src", "content", "docs", "reference", "cli.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(data), "\n## "+heading+"\n")
	if !found {
		t.Fatalf("the CLI reference has no %q section", heading)
	}
	section, _, _ = strings.Cut(section, "\n## ")

	return section
}

// jsonContract returns the part of the JSON output section that documents
// one output, under a "### " heading.
func jsonContract(t *testing.T, heading string) string {
	t.Helper()

	_, section, found := strings.Cut(cliSection(t, "JSON output"), "\n### "+heading+"\n")
	if !found {
		t.Fatalf("the JSON output section has no %q heading", heading)
	}
	section, _, _ = strings.Cut(section, "\n### ")

	return section
}

// collectKeys adds the keys of every object in value to keys, under the name
// of the object it is found in. Values from the configuration, such as a
// variable's value, and maps keyed by user-defined names, such as params or
// an app's providers, are skipped, since their keys are not fields.
func collectKeys(keys map[string][]string, name string, value any) {
	switch v := value.(type) {
	case []any:
		for _, elem := range v {
			collectKeys(keys, name, elem)
		}
	case map[string]any:
		for key, elem := range v {
			if !slices.Contains(keys[name], key) {
				keys[name] = append(keys[name], key)
			}
			switch {
			case slices.Contains([]string{"value", "params", "labels", "environment", "arguments", "config", "range"}, key),
				name == "app" && key == "providers":
			case key == "variables" || key == "outputs":
				// Keyed by name, with documented fields in each entry.
				if entries, ok := elem.(map[string]any); ok {
					for _, entry := range entries {
						collectKeys(keys, key, entry)
					}
				}
			default:
				collectKeys(keys, key, elem)
			}
		}
	}
}

func checkDocumented(t *testing.T, section, output string) {
	t.Helper()

	var value any
	if err := json.Unmarshal([]byte(output), &value); err != nil {
		t.Fatalf("%v:\n%s", err, output)
	}
	keys := map[string][]string{}
	collectKeys(keys, "", value)
	for name, fields := range keys {
		for _, field := range fields {
			if !strings.Contains(section, "`"+field+"`") && !strings.Contains(section, "`\""+field+"\":") {
				t.Errorf("the field %q of %q is not documented", field, name)
			}
		}
	}
}

func TestInspectFieldsAreDocumented(t *testing.T) {
	dir := t.TempDir()
	// Every optional field is set, so that every field is printed.
	src := `opentofu {
  version        = "~> 1.12"
  lock_platforms = ["linux_amd64"]
}
env "dev" {}
secret_source "vault" {
  command = ["vault", "$KEY"]
}
secret "token" {
  source = secret_source.vault
  key    = "token"
}
required_provider "acme" {
  source  = "acme/acme"
  version = "1.0"
}
provider "acme" {
  token = secret.token
}
stack "database" {
  envs = [envs.dev]
  app {
    source = "./apps/database"
    outputs {
      host = { description = "The host.", sensitive = true }
    }
  }
}
stack "api" {
  envs      = [envs.dev]
  needs     = [stacks.database]
  providers = [provider.acme]
  backend "local" {}
  params {
    region = "eu"
  }
  labels {
    team = "api"
  }
  environment {
    TOKEN = secret.token
  }
  variable "region" {
    type        = string
    description = "The region."
    sensitive   = true
    nullable    = false
    value       = params.region
  }
  app {
    source = "./apps/api"
    host   = needs.database.host
  }
}
`
	if err := os.WriteFile(filepath.Join(dir, "curdle.hcl"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runCommand(t, "inspect", "--dir", dir)
	if code != 0 {
		t.Fatalf("inspect: code %d, stderr %q", code, stderr)
	}
	checkDocumented(t, jsonContract(t, "Output of inspect"), stdout)
}

func TestExplainFieldsAreDocumented(t *testing.T) {
	dir := t.TempDir()
	// The stack's backend replaces the one of defaults, so that the output
	// has block definitions with headers.
	src := `defaults {
  backend "local" {}
}
env "dev" {}
stack "api" {
  envs = [envs.dev]
  backend "s3" {
    bucket = "state"
  }
}
`
	if err := os.WriteFile(filepath.Join(dir, "curdle.hcl"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runCommand(t, "explain", "dev/api", "--json", "--dir", dir)
	if code != 0 {
		t.Fatalf("explain: code %d, stderr %q", code, stderr)
	}
	checkDocumented(t, jsonContract(t, "Output of explain"), stdout)
}

// The example has values of every kind, such as objects in variables and
// provider aliases passed to apps, which must not be taken for fields.
func TestExampleFieldsAreDocumented(t *testing.T) {
	for _, args := range [][]string{
		{"list", "--json"},
		{"graph", "--json"},
		{"inspect"},
		{"explain", "--json", "prod/api"},
	} {
		heading := "Output of " + args[0]
		t.Run(args[0], func(t *testing.T) {
			code, stdout, stderr := runCommand(t, append(args, "--dir", exampleDir)...)
			if code != 0 {
				t.Fatalf("%s: code %d, stderr %q", args[0], code, stderr)
			}
			checkDocumented(t, jsonContract(t, heading), stdout)
		})
	}
}

func TestPlanSummaryFieldsAreDocumented(t *testing.T) {
	cfg := &config.Config{Tool: config.Tool{Name: config.ToolOpenTofu}, StacksDir: t.TempDir()}
	var b strings.Builder
	if err := writeJSON(&b, planSummary(cfg, summaryResults())); err != nil {
		t.Fatal(err)
	}
	checkDocumented(t, jsonContract(t, "Output of plan"), b.String())
}
