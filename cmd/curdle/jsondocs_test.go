package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/xremming/opencurdle/internal/config"
	"github.com/xremming/opencurdle/internal/runner"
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

// jsonContract returns the parts of the JSON output section that document
// one output: its own, under a "### " heading, and the fields that every
// output shares.
func jsonContract(t *testing.T, heading string) string {
	t.Helper()

	var parts []string
	for _, h := range []string{"Shared fields", heading} {
		_, section, found := strings.Cut(cliSection(t, "JSON output"), "\n### "+h+"\n")
		if !found {
			t.Fatalf("the JSON output section has no %q heading", h)
		}
		section, _, _ = strings.Cut(section, "\n### ")
		parts = append(parts, section)
	}

	return strings.Join(parts, "\n")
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

// instanceFields are the fields that describe a stack instance alike in
// every JSON output, so that a script can join the outputs on them.
var instanceFields = []string{"id", "env", "stack", "dir", "needs"}

// TestJSONOutputsDescribeInstancesAlike checks that every output that has a
// field of a stack instance, or the tool, gives it the same value as inspect
// does.
func TestJSONOutputsDescribeInstancesAlike(t *testing.T) {
	run := func(args ...string) any {
		t.Helper()
		code, stdout, stderr := runCommand(t, append(args, "--dir", exampleDir)...)
		if code != 0 {
			t.Fatalf("%q: code %d, stderr %q", args, code, stderr)
		}
		var value any
		if err := json.Unmarshal([]byte(stdout), &value); err != nil {
			t.Fatalf("%q: %v", args, err)
		}
		return value
	}

	inspected := run("inspect").(map[string]any)
	want := map[string]map[string]any{}
	for _, inst := range inspected["instances"].([]any) {
		inst := inst.(map[string]any)
		want[inst["id"].(string)] = inst
	}

	cfg := loadConfig(t, exampleDir)
	var results []*runner.PlanResult
	for _, inst := range cfg.Instances {
		results = append(results, &runner.PlanResult{Instance: inst, Status: runner.Planned})
	}
	var summary strings.Builder
	if err := writeJSON(&summary, planSummary(cfg, results)); err != nil {
		t.Fatal(err)
	}
	var plan any
	if err := json.Unmarshal([]byte(summary.String()), &plan); err != nil {
		t.Fatal(err)
	}
	if got := plan.(map[string]any)["tool"]; !reflect.DeepEqual(got, inspected["tool"]) {
		t.Errorf("plan --summary json gives the tool %v, but inspect %v", got, inspected["tool"])
	}

	// Each output must have every field in instanceFields but the ones it
	// leaves out by design, so that a renamed field fails the test rather
	// than being skipped as missing.
	outputs := []struct {
		name    string
		entries []any
		without []string
	}{
		{"list --json", run("list", "--json").([]any), nil},
		// The graph has every dependency in its edges rather than needs.
		{"graph --json", run("graph", "--json").(map[string]any)["nodes"].([]any), []string{"needs"}},
		{"plan --summary json", plan.(map[string]any)["instances"].([]any), []string{"needs"}},
		// explain describes one instance, named by its ID.
		{"explain --json", []any{run("explain", "--json", "prod/api")}, []string{"env", "stack", "dir", "needs"}},
	}
	for _, out := range outputs {
		for _, entry := range out.entries {
			entry := entry.(map[string]any)
			id, _ := entry["id"].(string)
			inst := want[id]
			if inst == nil {
				t.Errorf("%s has an instance %v that inspect does not", out.name, entry["id"])
				continue
			}
			for _, field := range instanceFields {
				got, ok := entry[field]
				if !ok {
					if !slices.Contains(out.without, field) {
						t.Errorf("%s gives %s no %s", out.name, id, field)
					}
					continue
				}
				if !reflect.DeepEqual(got, inst[field]) {
					t.Errorf("%s gives %s the %s %v, but inspect %v", out.name, id, field, got, inst[field])
				}
			}
		}
	}
}

// TestJSONOutputsDoNotDependOnTheWorkingDirectory runs the outputs from the
// example's folder and from a folder outside the repository, where a path
// relative to the working directory would differ, and expects the same JSON.
func TestJSONOutputsDoNotDependOnTheWorkingDirectory(t *testing.T) {
	dir, err := filepath.Abs(exampleDir)
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()

	for _, args := range [][]string{
		{"list", "--json"},
		{"graph", "--json"},
	} {
		args = append(args, "--dir", dir)
		var outputs []string
		for _, wd := range []string{dir, outside} {
			t.Chdir(wd)
			code, stdout, stderr := runCommand(t, args...)
			if code != 0 {
				t.Fatalf("%q in %s: code %d, stderr %q", args, wd, code, stderr)
			}
			outputs = append(outputs, stdout)
		}
		if outputs[0] != outputs[1] {
			t.Errorf("%q depends on the working directory:\n%s", args, cmp.Diff(outputs[0], outputs[1]))
		}
		if !strings.Contains(outputs[0], `"dir": "prod_api"`) {
			t.Errorf("%q does not give dir relative to the stacks folder:\n%s", args, outputs[0])
		}
	}
}
