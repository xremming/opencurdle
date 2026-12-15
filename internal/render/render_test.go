package render

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/typeexpr"
	"github.com/xremming/opencurdle/internal/config"
	"github.com/zclconf/go-cty/cty"
)

var update = flag.Bool("update", false, "rewrite the golden files from the current output")

func load(t *testing.T, dir string) *config.Config {
	t.Helper()

	loader := config.NewLoader()
	cfg, diags := loader.LoadDir(dir)
	if len(diags) > 0 {
		var out strings.Builder
		_ = hcl.NewDiagnosticTextWriter(&out, loader.Files(), 100, false).WriteDiagnostics(diags)
		t.Fatalf("loading %s produced diagnostics:\n%s", dir, out.String())
	}

	return cfg
}

// loadSource writes a configuration to a temporary directory and loads it.
func loadSource(t *testing.T, src string) *config.Config {
	t.Helper()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.hcl"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	return load(t, dir)
}

// renderOne renders a configuration with a single instance and decodes its
// files.
func renderOne(t *testing.T, src string) (configJSON, variablesJSON map[string]any) {
	t.Helper()

	files, err := Render(loadSource(t, src))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("got %d files, want 2", len(files))
	}

	decode := func(f File) map[string]any {
		var out map[string]any
		if err := json.Unmarshal(f.Content, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	return decode(files[0]), decode(files[1])
}

func renderError(t *testing.T, src string) error {
	t.Helper()

	_, err := Render(loadSource(t, src))
	if err == nil {
		t.Fatal("expected an error")
	}

	return err
}

// get walks decoded JSON along the given keys.
func get(t *testing.T, v any, keys ...any) any {
	t.Helper()

	for _, key := range keys {
		switch k := key.(type) {
		case string:
			m, ok := v.(map[string]any)
			if !ok {
				t.Fatalf("cannot look up %q in %#v", k, v)
			}
			v, ok = m[k]
			if !ok {
				t.Fatalf("no %q in %#v", k, m)
			}
		case int:
			list, ok := v.([]any)
			if !ok || k >= len(list) {
				t.Fatalf("cannot index %d in %#v", k, v)
			}
			v = list[k]
		}
	}

	return v
}

func TestRenderGolden(t *testing.T) {
	cfg := load(t, filepath.Join("..", "config", "testdata", "acme"))
	files, err := Render(cfg)
	if err != nil {
		t.Fatal(err)
	}

	goldenDir := filepath.Join("testdata", "golden")
	if *update {
		if err := os.RemoveAll(goldenDir); err != nil {
			t.Fatal(err)
		}
		if _, err := Write(goldenDir, files); err != nil {
			t.Fatal(err)
		}
	}

	var want []string
	err = filepath.WalkDir(goldenDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(goldenDir, path)
		want = append(want, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, f := range files {
		got = append(got, f.Path)
	}
	slices.Sort(want)
	slices.Sort(got)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("generated files (-golden +got); run with -update to accept:\n%s", diff)
	}

	for _, f := range files {
		golden, err := os.ReadFile(filepath.Join(goldenDir, filepath.FromSlash(f.Path)))
		if err != nil {
			continue
		}
		if diff := cmp.Diff(string(golden), string(f.Content)); diff != "" {
			t.Errorf("%s (-golden +got); run with -update to accept:\n%s", f.Path, diff)
		}
	}
}

func TestRenderIsStable(t *testing.T) {
	cfg := load(t, filepath.Join("..", "config", "testdata", "acme"))

	first, err := Render(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		again, err := Render(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(first, again); diff != "" {
			t.Fatalf("rendering twice gave different output:\n%s", diff)
		}
	}
}

const secretPreamble = `env "dev" {}
secret_source "vault" { command = ["vault"] }
secret "token" {
  source = secret_source.vault
  key    = "TOKEN"
}
`

func TestRenderSecretInterpolation(t *testing.T) {
	cfg, _ := renderOne(t, secretPreamble+`
provider "api" {
  source  = "acme/api"
  version = "1.0"
  config {
    token  = secret.token
    header = "Bearer ${secret.token}"
  }
}
stack "app" {
  envs      = [envs.dev]
  providers = [provider.api]
}`)

	if got := get(t, cfg, "provider", "api", 0, "token"); got != "${var.token}" {
		t.Errorf("token = %#v", got)
	}
	if got := get(t, cfg, "provider", "api", 0, "header"); got != "Bearer ${var.token}" {
		t.Errorf("header = %#v", got)
	}
	if got := get(t, cfg, "variable", "token", "sensitive"); got != true {
		t.Errorf("the token variable is not sensitive: %#v", got)
	}
}

func TestRenderSecretOnlyInEnvironment(t *testing.T) {
	cfg, _ := renderOne(t, secretPreamble+`
provider "api" {
  source      = "acme/api"
  version     = "1.0"
  environment = { API_TOKEN = secret.token }
}
stack "app" {
  envs      = [envs.dev]
  providers = [provider.api]
}`)

	if _, ok := cfg["variable"]; ok {
		t.Errorf("a secret used only in the environment must not become a variable: %#v", cfg["variable"])
	}
}

func TestRenderSecretMisuse(t *testing.T) {
	tests := map[string]struct {
		expr string
		want string
	}{
		"changed by a function": {expr: "upper(secret.token)", want: "changed by a function"},
		"encoded":               {expr: "jsonencode({ a = secret.token })", want: "changed by a function"},
		"converted to a bool":   {expr: "secret.token == \"x\"", want: "non-string value"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := renderError(t, secretPreamble+`
provider "api" {
  source  = "acme/api"
  version = "1.0"
  config {
    value = `+tt.expr+`
  }
}
stack "app" {
  envs      = [envs.dev]
  providers = [provider.api]
}`)
			if !strings.Contains(err.Error(), tt.want) || !strings.Contains(err.Error(), "dev/app") {
				t.Errorf("error %q does not contain %q and the instance ID", err, tt.want)
			}
		})
	}
}

func TestRenderSecretNameClash(t *testing.T) {
	err := renderError(t, secretPreamble+`
provider "api" {
  source  = "acme/api"
  version = "1.0"
  config {
    token = secret.token
  }
}
stack "app" {
  envs      = [envs.dev]
  providers = [provider.api]
  variables {
    token = "not a secret"
  }
}`)
	if !strings.Contains(err.Error(), "same name as a variable") {
		t.Errorf("error = %q", err)
	}
}

func TestRenderEscapesTemplates(t *testing.T) {
	cfg, vars := renderOne(t, `env "dev" {}
stack "app" {
  envs = [envs.dev]
  variables {
    literal = "$${not.a.reference} %%{if}"
  }
  app {
    source = "./app"
    variables {
      literal = "$${not.a.reference} %%{if}"
    }
  }
}`)

	// Module arguments are expressions, so template sequences are escaped.
	if got := get(t, cfg, "module", "app", "literal"); got != "$${not.a.reference} %%{if}" {
		t.Errorf("module argument = %#v", got)
	}
	// Variables files are read literally.
	if got := get(t, vars, "literal"); got != "${not.a.reference} %{if}" {
		t.Errorf("variable value = %#v", got)
	}
}

func TestRenderBlocks(t *testing.T) {
	cfg, _ := renderOne(t, `env "dev" {}
provider "api" {
  source  = "acme/api"
  version = "1.0"
  config {
    rule {
      n = 1
    }
    rule {
      n = 2
    }
    endpoint "primary" "eu" {
      url = "https://eu.example.com"
    }
  }
}
stack "app" {
  envs      = [envs.dev]
  providers = [provider.api]
}`)

	rules := get(t, cfg, "provider", "api", 0, "rule").([]any)
	if len(rules) != 2 || get(t, rules, 1, "n") != float64(2) {
		t.Errorf("rules = %#v", rules)
	}
	if got := get(t, cfg, "provider", "api", 0, "endpoint", "primary", "eu", 0, "url"); got != "https://eu.example.com" {
		t.Errorf("endpoint url = %#v", got)
	}
}

func TestRenderAppSource(t *testing.T) {
	cfg, _ := renderOne(t, `stacks_dir = "generated/stacks"
env "dev" {}
stack "app" {
  envs = [envs.dev]
  dir  = "nested/app"
  app {
    source = "./apps/app"
    outputs {
      url = "The URL."
    }
  }
}`)

	if got := get(t, cfg, "module", "app", "source"); got != "../../../../apps/app" {
		t.Errorf("source = %#v", got)
	}
	if got := get(t, cfg, "output", "url", "value"); got != "${module.app.url}" {
		t.Errorf("output value = %#v", got)
	}
}

func TestRenderWithoutProvidersOrApp(t *testing.T) {
	cfg, vars := renderOne(t, `env "dev" {}
stack "app" {
  envs = [envs.dev]
}`)

	want := map[string]any{"//": generatedComment}
	if diff := cmp.Diff(want, cfg); diff != "" {
		t.Errorf("config (-want +got):\n%s", diff)
	}
	if len(vars) != 0 {
		t.Errorf("variables = %#v", vars)
	}
}

func TestInferType(t *testing.T) {
	tests := []struct {
		name string
		val  cty.Value
		want string
	}{
		{"string", cty.StringVal("a"), "string"},
		{"null", cty.NullVal(cty.String), "any"},
		{"uniform tuple", cty.TupleVal([]cty.Value{cty.StringVal("a"), cty.StringVal("b")}), "list(string)"},
		{"empty tuple", cty.EmptyTupleVal, "list(any)"},
		{"mixed tuple", cty.TupleVal([]cty.Value{cty.StringVal("a"), cty.True}), "tuple([string,bool])"},
		{
			"object with a tuple",
			cty.ObjectVal(map[string]cty.Value{"names": cty.TupleVal([]cty.Value{cty.StringVal("a")})}),
			"object({names=list(string)})",
		},
		{"map", cty.MapVal(map[string]cty.Value{"a": cty.NumberIntVal(1)}), "map(number)"},
		{"set", cty.SetVal([]cty.Value{cty.StringVal("a")}), "set(string)"},
		{
			"object with keys that are not names",
			cty.ObjectVal(map[string]cty.Value{"example.com": cty.StringVal("a"), "b c": cty.StringVal("b")}),
			"map(string)",
		},
		{
			"mixed object with keys that are not names",
			cty.ObjectVal(map[string]cty.Value{"example.com": cty.StringVal("a"), "x": cty.True}),
			"any",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := typeexpr.TypeString(inferType(tt.val)); got != tt.want {
				t.Errorf("inferType = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestWriteSkipsUnchangedFiles(t *testing.T) {
	dir := t.TempDir()
	files := []File{{Path: "dev/app/config.tf.json", Content: []byte("{}\n")}}

	changed, err := Write(dir, files)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{"dev/app/config.tf.json"}, changed); diff != "" {
		t.Errorf("first write (-want +got):\n%s", diff)
	}

	changed, err = Write(dir, files)
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != 0 {
		t.Errorf("second write changed %v", changed)
	}
}

func TestRenderDollarBeforeSecret(t *testing.T) {
	cfg, _ := renderOne(t, secretPreamble+`
provider "api" {
  source  = "acme/api"
  version = "1.0"
  config {
    password = format("$%s", secret.token)
    literal  = "$${x}${secret.token}"
  }
}
stack "app" {
  envs      = [envs.dev]
  providers = [provider.api]
}`)

	if got := get(t, cfg, "provider", "api", 0, "password"); got != `${"$"}${var.token}` {
		t.Errorf("password = %#v", got)
	}
	if got := get(t, cfg, "provider", "api", 0, "literal"); got != "$${x}${var.token}" {
		t.Errorf("literal = %#v", got)
	}
}

func TestRenderEscapesObjectKeys(t *testing.T) {
	cfg, vars := renderOne(t, `env "dev" {}
stack "app" {
  envs = [envs.dev]
  variables {
    m = { "$${k}" = 1 }
  }
  app {
    source = "./app"
    variables {
      m = { "$${k}" = 1 }
    }
  }
}`)

	if _, ok := get(t, cfg, "module", "app", "m").(map[string]any)["$${k}"]; !ok {
		t.Errorf("module argument keys are not escaped: %#v", get(t, cfg, "module", "app", "m"))
	}
	if _, ok := get(t, vars, "m").(map[string]any)["${k}"]; !ok {
		t.Errorf("variable value keys must stay literal: %#v", get(t, vars, "m"))
	}
}

func TestRenderArgumentAndBlockClash(t *testing.T) {
	err := renderError(t, `env "dev" {}
provider "api" {
  source  = "acme/api"
  version = "1.0"
  config {
    rule = [{ n = 0 }]
    rule {
      n = 1
    }
  }
}
stack "app" {
  envs      = [envs.dev]
  providers = [provider.api]
}`)
	if !strings.Contains(err.Error(), "both as an argument and as a block") {
		t.Errorf("error = %q", err)
	}
}

func TestCompare(t *testing.T) {
	dir := t.TempDir()
	files := []File{
		{Path: "a/config.tf.json", Content: []byte("same\n")},
		{Path: "b/config.tf.json", Content: []byte("new\n")},
		{Path: "c/config.tf.json", Content: []byte("missing\n")},
	}
	if _, err := Write(dir, files[:2]); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b", "config.tf.json"), []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	changes, err := Compare(dir, files)
	if err != nil {
		t.Fatal(err)
	}
	want := []Change{
		{File: files[1], Old: []byte("old\n")},
		{File: files[2]},
	}
	if diff := cmp.Diff(want, changes); diff != "" {
		t.Errorf("Compare (-want +got):\n%s", diff)
	}
}

func TestOrphans(t *testing.T) {
	dir := t.TempDir()
	generated, err := encode(map[string]any{"//": generatedComment})
	if err != nil {
		t.Fatal(err)
	}
	write := func(rel string, content []byte) {
		t.Helper()
		target := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("dev/app/config.tf.json", generated)
	write("dev/old/config.tf.json", generated)
	write("removed_stack/config.tf.json", generated)
	write("hand-written/config.tf.json", []byte(`{"terraform": {}}`))
	write("not-json/config.tf.json", []byte("not json"))
	write("dev/app/.terraform/modules/x/config.tf.json", generated)

	files := []File{{Path: "dev/app/config.tf.json", Content: generated}}
	orphans, err := Orphans(dir, files)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{"dev/old", "removed_stack"}, orphans); diff != "" {
		t.Errorf("Orphans (-want +got):\n%s", diff)
	}

	if orphans, err := Orphans(filepath.Join(dir, "does-not-exist"), files); err != nil || len(orphans) != 0 {
		t.Errorf("Orphans of a missing folder = %v, %v", orphans, err)
	}
}
