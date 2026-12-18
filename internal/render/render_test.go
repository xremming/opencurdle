package render

import (
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/typeexpr"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
	ctyjson "github.com/zclconf/go-cty/cty/json"

	"github.com/xremming/opencurdle/internal/config"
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
	if err := os.WriteFile(filepath.Join(dir, "curdle.hcl"), []byte(src), 0o600); err != nil {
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

// renderStack returns the decoded config.tf.json of one instance, given
// as its folder, such as "dev/app".
func renderStack(t *testing.T, src, dir string) map[string]any {
	t.Helper()

	files, err := Render(loadSource(t, src))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.Path == dir+"/config.tf.json" {
			var out map[string]any
			if err := json.Unmarshal(f.Content, &out); err != nil {
				t.Fatal(err)
			}
			return out
		}
	}
	t.Fatalf("no config.tf.json for %s", dir)
	return nil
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

// TestRenderIsStable loads and renders the same configurations several
// times. Each round loads afresh, since map iteration in loading, merging
// layers or walking settings is as likely to break the promise of the same
// output everywhere as rendering is.
func TestRenderIsStable(t *testing.T) {
	for _, dir := range []string{
		filepath.Join("..", "config", "testdata", "acme"),
		filepath.Join("..", "..", "examples", "multi-env"),
	} {
		first, err := Render(load(t, dir))
		if err != nil {
			t.Fatal(err)
		}
		for range 5 {
			again, err := Render(load(t, dir))
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(first, again); diff != "" {
				t.Fatalf("rendering %s twice gave different output:\n%s", dir, diff)
			}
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
required_provider "api" {
  source  = "acme/api"
  version = "1.0"
}

provider "api" {
  token  = secret.token
  header = "Bearer ${secret.token}"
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
required_provider "api" {
  source  = "acme/api"
  version = "1.0"
}

provider "api" {}
stack "app" {
  envs               = [envs.dev]
  providers = [provider.api]

  environment {
    API_TOKEN = secret.token
  }
}`)

	if _, ok := cfg["variable"]; ok {
		t.Errorf("a secret used only in the environment must not become a variable: %#v", cfg["variable"])
	}
}

// Configuration loading checks every placeholder, so the renderer reports a
// malformed one as a bug in OpenCurdle. The checks of what users write are
// tested in the config package.
func TestRenderInternalErrors(t *testing.T) {
	for name, val := range map[string]cty.Value{
		"malformed placeholder": cty.StringVal(strings.ToUpper(config.SecretPlaceholder("token"))),
		"unknown value":         cty.UnknownVal(cty.String),
	} {
		t.Run(name, func(t *testing.T) {
			cfg := loadSource(t, secretPreamble+`
required_provider "api" {
  source  = "acme/api"
  version = "1.0"
}

provider "api" {
  value = secret.token
}
stack "app" {
  envs      = [envs.dev]
  providers = [provider.api]
}`)
			cfg.Instances[0].Providers[0].Config.Attributes["value"] = val

			_, err := Render(cfg)
			if err == nil || !strings.Contains(err.Error(), "internal error") || !strings.Contains(err.Error(), "dev/app") {
				t.Errorf("error %v is not an internal error of dev/app", err)
			}
		})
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
    literal = "$${not.a.reference} %%{if}"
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
required_provider "api" {
  source  = "acme/api"
  version = "1.0"
}

provider "api" {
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
		{
			"mixed tuple with an object whose keys are not names",
			cty.TupleVal([]cty.Value{
				cty.StringVal("a"),
				cty.ObjectVal(map[string]cty.Value{"foo.bar": cty.NumberIntVal(1)}),
			}),
			"tuple([string,map(number)])",
		},
		{
			"mixed tuple with a mixed object whose keys are not names",
			cty.TupleVal([]cty.Value{
				cty.True,
				cty.ObjectVal(map[string]cty.Value{"foo.bar": cty.NumberIntVal(1), "x": cty.True}),
			}),
			"tuple([bool,any])",
		},
		{
			"object with an attribute named for",
			cty.ObjectVal(map[string]cty.Value{
				"o": cty.ObjectVal(map[string]cty.Value{"for": cty.StringVal("a"), "x": cty.StringVal("c")}),
			}),
			"object({o=object({x=string,for=string})})",
		},
		{
			"object whose only attribute is named for",
			cty.ObjectVal(map[string]cty.Value{"for": cty.StringVal("a")}),
			"map(string)",
		},
		{
			"object with attributes named after other keywords",
			cty.ObjectVal(map[string]cty.Value{"if": cty.StringVal("a"), "in": cty.True}),
			"object({if=string,in=bool})",
		},
		{
			"tuple of mixed objects whose keys are not names",
			cty.TupleVal([]cty.Value{
				cty.ObjectVal(map[string]cty.Value{"a.b": cty.NumberIntVal(1), "c.d": cty.StringVal("x")}),
				cty.ObjectVal(map[string]cty.Value{"e.f": cty.True, "g": cty.TupleVal([]cty.Value{cty.NumberIntVal(1)})}),
			}),
			"tuple([any,any])",
		},
		{
			"tuple of mixed objects whose keys are not names, of one type",
			cty.TupleVal([]cty.Value{
				cty.ObjectVal(map[string]cty.Value{"a.b": cty.NumberIntVal(1), "c.d": cty.StringVal("x")}),
				cty.ObjectVal(map[string]cty.Value{"a.b": cty.NumberIntVal(2), "c.d": cty.StringVal("y")}),
			}),
			"list(any)",
		},
		{
			"tuple of mixed objects whose keys are not names, of types that unify",
			cty.TupleVal([]cty.Value{
				cty.ObjectVal(map[string]cty.Value{"a.b": cty.NumberIntVal(1), "c.d": cty.StringVal("x")}),
				cty.ObjectVal(map[string]cty.Value{"e.f": cty.NumberIntVal(2), "g": cty.StringVal("y")}),
			}),
			"list(any)",
		},
		{
			"tuple of objects whose keys are not names and differ, with empty values",
			cty.TupleVal([]cty.Value{
				cty.ObjectVal(map[string]cty.Value{"a.b": cty.EmptyTupleVal}),
				cty.ObjectVal(map[string]cty.Value{"c.d": cty.EmptyTupleVal}),
			}),
			"list(map(list(any)))",
		},
		{
			"tuple of objects whose keys are not names and differ, with null values",
			cty.TupleVal([]cty.Value{
				cty.ObjectVal(map[string]cty.Value{"a.b": cty.NullVal(cty.DynamicPseudoType)}),
				cty.ObjectVal(map[string]cty.Value{"c.d": cty.NullVal(cty.DynamicPseudoType)}),
			}),
			"list(map(any))",
		},
		{
			"object with keys that are not names and mixed objects as values",
			cty.ObjectVal(map[string]cty.Value{
				"x.y": cty.ObjectVal(map[string]cty.Value{"a.b": cty.NumberIntVal(1), "c.d": cty.StringVal("x")}),
				"z.w": cty.ObjectVal(map[string]cty.Value{"e.f": cty.True, "g": cty.TupleVal([]cty.Value{cty.NumberIntVal(1)})}),
			}),
			"any",
		},
		{
			"tuple of empty tuples",
			cty.TupleVal([]cty.Value{cty.EmptyTupleVal, cty.EmptyTupleVal}),
			"list(list(any))",
		},
		{
			"list of maps without a common inferred type",
			cty.ListVal([]cty.Value{
				cty.MapValEmpty(cty.String),
				cty.MapVal(map[string]cty.Value{"a": cty.StringVal("b")}),
			}),
			"list(any)",
		},
		{
			"set of maps without a common inferred type",
			cty.SetVal([]cty.Value{
				cty.MapValEmpty(cty.String),
				cty.MapVal(map[string]cty.Value{"a": cty.StringVal("b")}),
			}),
			"set(any)",
		},
		{
			"map of objects without a common inferred type",
			cty.MapVal(map[string]cty.Value{
				"a": cty.ObjectVal(map[string]cty.Value{"foo.bar": cty.StringVal("x")}),
				"b": cty.NullVal(cty.Object(map[string]cty.Type{"foo.bar": cty.String})),
			}),
			"map(any)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := TypeString(inferType(tt.val), nil)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("inferType = %s, want %s", got, tt.want)
			}

			// The type is written into the generated files, so OpenTofu must
			// be able to read it.
			expr, diags := hclsyntax.ParseExpression([]byte(got), "type", hcl.InitialPos)
			if diags.HasErrors() {
				t.Fatalf("type does not parse: %s", diags)
			}
			ty, _, diags := typeexpr.TypeConstraintWithDefaults(expr)
			if diags.HasErrors() {
				t.Fatalf("type is not a type constraint: %s", diags)
			}

			// OpenTofu must also accept the value as one of that type, both
			// as it is and as read back from the variables file.
			if _, err := convert.Convert(tt.val, ty); err != nil {
				t.Errorf("value does not convert to %s: %s", got, err)
			}
			js, err := ctyjson.Marshal(tt.val, tt.val.Type())
			if err != nil {
				t.Fatal(err)
			}
			implied, err := ctyjson.ImpliedType(js)
			if err != nil {
				t.Fatal(err)
			}
			read, err := ctyjson.Unmarshal(js, implied)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := convert.Convert(read, ty); err != nil {
				t.Errorf("value from JSON does not convert to %s: %s", got, err)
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

// A symlink in a stack folder must not redirect a write out of the stacks
// folder: the link itself is replaced by the generated file.
func TestWriteReplacesSymlinks(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, []byte("outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "dev", "app", VariablesFile)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dev", "app", ConfigFile), generatedFile(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, target); err != nil {
		t.Skipf("cannot create symlinks: %v", err)
	}

	files := []File{
		{Path: "dev/app/" + ConfigFile, Content: generatedFile(t)},
		{Path: "dev/app/" + VariablesFile, Content: []byte("{}\n")},
	}
	if _, err := Write(dir, files); err != nil {
		t.Fatal(err)
	}

	if content, err := os.ReadFile(outside); err != nil || string(content) != "outside\n" {
		t.Errorf("the symlink's target was changed to %q, %v", content, err)
	}
	info, err := os.Lstat(target)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() {
		t.Errorf("%s is %s, want a regular file", target, info.Mode())
	}
}

func TestWriteKeepsPermissionsAndLeavesNoTemporaryFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix permissions")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, ConfigFile)
	if err := os.WriteFile(target, generatedFile(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o664); err != nil {
		t.Fatal(err)
	}

	changed, err := Write(dir, []File{{Path: ConfigFile, Content: []byte(`{"//": "` + generatedComment + `"}`)}})
	if err != nil || len(changed) != 1 {
		t.Fatalf("Write = %v, %v", changed, err)
	}

	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o664 {
		t.Errorf("permissions = %s, want -rw-rw-r--", info.Mode().Perm())
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("the folder holds %v, want only %s", entries, ConfigFile)
	}
}

func TestRenderDollarBeforeSecret(t *testing.T) {
	cfg, _ := renderOne(t, secretPreamble+`
required_provider "api" {
  source  = "acme/api"
  version = "1.0"
}

provider "api" {
  password = format("$%s", secret.token)
  literal  = "$${x}${secret.token}"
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

// Literal "$" signs right before a reference must stay literal however many
// there are. They come from locals, where "$$" is not an escape sequence.
func TestRenderDollarsBeforeReferences(t *testing.T) {
	src := secretPreamble + `
locals {
  one   = "a$"
  two   = "a$$"
  three = "a$$$"
}
required_provider "api" {
  source  = "acme/api"
  version = "1.0"
}
provider "api" {
  one   = "${local.one}${secret.token}"
  two   = "${local.two}${secret.token}"
  three = "${local.three}${secret.token}"
}
stack "database" {
  envs = [envs.dev]
}
stack "app" {
  envs      = [envs.dev]
  needs     = [stacks.database]
  providers = [provider.api]
  app {
    source = "./apps/app"
    one    = "${local.one}${needs.database.name}"
    two    = "${local.two}${needs.database.name}"
    three  = "${local.three}${needs.database.name}"
  }
}`
	out := renderStack(t, src, "dev/app")

	signs := map[string]string{"one": "$", "two": "$$", "three": "$$$"}
	for name, dollars := range signs {
		want := `a${"` + dollars + `"}${var.token}`
		if got := get(t, out, "provider", "api", 0, name); got != want {
			t.Errorf("provider argument %s = %#v, want %#v", name, got, want)
		}
		want = `a${"` + dollars + `"}${data.terraform_remote_state.dev_database.outputs.name}`
		if got := get(t, out, "module", "app", name); got != want {
			t.Errorf("app argument %s = %#v, want %#v", name, got, want)
		}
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
    m = { "$${k}" = 1 }
  }
}`)

	if _, ok := get(t, cfg, "module", "app", "m").(map[string]any)["$${k}"]; !ok {
		t.Errorf("module argument keys are not escaped: %#v", get(t, cfg, "module", "app", "m"))
	}
	if _, ok := get(t, vars, "m").(map[string]any)["${k}"]; !ok {
		t.Errorf("variable value keys must stay literal: %#v", get(t, vars, "m"))
	}
}

// generatedFile returns the content of a configuration file that OpenCurdle
// generated.
func generatedFile(t *testing.T) []byte {
	t.Helper()

	content, err := encode(map[string]any{"//": generatedComment})
	if err != nil {
		t.Fatal(err)
	}

	return content
}

func TestCompare(t *testing.T) {
	dir := t.TempDir()
	generated := generatedFile(t)
	changed := []byte(`{"//": "` + generatedComment + `", "terraform": {}}`)
	files := []File{
		{Path: "a/config.tf.json", Content: generated},
		{Path: "b/config.tf.json", Content: changed},
		{Path: "c/config.tf.json", Content: generated},
	}
	if _, err := Write(dir, files[:2]); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b", "config.tf.json"), generated, 0o600); err != nil {
		t.Fatal(err)
	}

	changes, err := Compare(dir, files)
	if err != nil {
		t.Fatal(err)
	}
	want := []Change{
		{File: files[1], Old: generated},
		{File: files[2]},
	}
	if diff := cmp.Diff(want, changes); diff != "" {
		t.Errorf("Compare (-want +got):\n%s", diff)
	}
}

// Files that OpenCurdle did not generate, such as hand-written configuration
// that happens to be named like a generated file, are never replaced.
func TestWriteRefusesFilesItDidNotGenerate(t *testing.T) {
	generated := generatedFile(t)
	files := func(stack string) []File {
		return []File{
			{Path: stack + "/" + ConfigFile, Content: generated},
			{Path: stack + "/" + VariablesFile, Content: []byte("{\"a\": 1}\n")},
		}
	}

	tests := []struct {
		name     string
		existing map[string]string
		want     []string
	}{
		{
			name:     "hand-written configuration",
			existing: map[string]string{ConfigFile: `{"resource": {}}`, VariablesFile: `{"a": 2}`},
			want:     []string{"app/" + ConfigFile, "app/" + VariablesFile},
		},
		{
			name:     "variables without a configuration file",
			existing: map[string]string{VariablesFile: `{"a": 2}`},
			want:     []string{"app/" + VariablesFile},
		},
		{
			name:     "variables next to a generated configuration file",
			existing: map[string]string{ConfigFile: string(generated), VariablesFile: `{"a": 2}`},
		},
		{
			name:     "an edited generated file",
			existing: map[string]string{ConfigFile: `{"//": "` + generatedComment + `", "x": 1}`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			// Another stack's files show that nothing at all is written
			// when one file is in the way.
			for name, content := range tt.existing {
				target := filepath.Join(dir, "app", name)
				if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			_, err := Write(dir, append(files("app"), files("other")...))
			var notGenerated *NotGeneratedError
			if !errors.As(err, &notGenerated) {
				if tt.want != nil || err != nil {
					t.Fatalf("Write returned %v, want the files %v", err, tt.want)
				}
				return
			}
			if diff := cmp.Diff(tt.want, notGenerated.Paths); diff != "" {
				t.Errorf("not generated (-want +got):\n%s", diff)
			}
			for name, content := range tt.existing {
				if got, err := os.ReadFile(filepath.Join(dir, "app", name)); err != nil || string(got) != content {
					t.Errorf("%s became %q, %v", name, got, err)
				}
			}
			if _, err := os.Stat(filepath.Join(dir, "other")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the other stack was written: %v", err)
			}
		})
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
	// A stack that moved from dev into dev/db leaves its old files around
	// the new folder.
	write("dev/config.tf.json", generated)
	write("dev/db/config.tf.json", generated)

	files := []File{
		{Path: "dev/app/config.tf.json", Content: generated},
		{Path: "dev/db/config.tf.json", Content: generated},
	}
	orphans, misnamed, err := Orphans(dir, files)
	if err != nil {
		t.Fatal(err)
	}
	if len(misnamed) > 0 {
		t.Errorf("misnamed folders: %v", misnamed)
	}
	want := []Orphan{
		{Dir: "dev", Stacks: []string{"dev/app", "dev/db"}},
		{Dir: "dev/old"},
		{Dir: "removed_stack"},
	}
	if diff := cmp.Diff(want, orphans); diff != "" {
		t.Errorf("Orphans (-want +got):\n%s", diff)
	}

	if orphans, _, err := Orphans(filepath.Join(dir, "does-not-exist"), files); err != nil || len(orphans) != 0 {
		t.Errorf("Orphans of a missing folder = %v, %v", orphans, err)
	}
}

// caseInsensitive reports whether the file system of dir ignores case in
// names, as the default ones of macOS and Windows do.
func caseInsensitive(t *testing.T, dir string) bool {
	t.Helper()

	if err := os.Mkdir(filepath.Join(dir, "CaseProbe"), 0o755); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(filepath.Join(dir, "CaseProbe"))
	_, err := os.Stat(filepath.Join(dir, "caseprobe"))

	return err == nil
}

// After an env is renamed from Prod to prod, a file system that ignores case
// keeps the folder Prod, and generating writes into it. That folder is the
// stack's own, not a leftover, but its name needs to change.
func TestOrphansCaseOnlyRename(t *testing.T) {
	dir := t.TempDir()
	generated, err := encode(map[string]any{"//": generatedComment})
	if err != nil {
		t.Fatal(err)
	}
	// Prod itself is a leftover of a stack whose folder it was.
	for _, rel := range []string{"Prod", "Prod/a", "Prod/b", "dev/App"} {
		target := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(target, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(target, ConfigFile), generated, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	files := []File{
		{Path: "prod/a/config.tf.json", Content: generated},
		{Path: "prod/b/config.tf.json", Content: generated},
		{Path: "dev/app/config.tf.json", Content: generated},
	}
	orphans, misnamed, err := Orphans(dir, files)
	if err != nil {
		t.Fatal(err)
	}

	var wantOrphans []Orphan
	var wantMisnamed []Misnamed
	if caseInsensitive(t, dir) {
		// One rename of each folder fixes all the stack folders below it.
		// The leftover holds the stack folders under their old names, so
		// deleting all of it would delete them.
		wantOrphans = []Orphan{{Dir: "Prod", Stacks: []string{"prod/a", "prod/b"}}}
		wantMisnamed = []Misnamed{{Dir: "Prod", Want: "prod"}, {Dir: "dev/App", Want: "dev/app"}}
	} else {
		// Where case matters, the folders are different ones, and the
		// stacks' own folders have not been generated yet.
		wantOrphans = []Orphan{{Dir: "Prod"}, {Dir: "Prod/a"}, {Dir: "Prod/b"}, {Dir: "dev/App"}}
	}
	if diff := cmp.Diff(wantOrphans, orphans); diff != "" {
		t.Errorf("orphans (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(wantMisnamed, misnamed); diff != "" {
		t.Errorf("misnamed (-want +got):\n%s", diff)
	}
}

func TestIsGenerated(t *testing.T) {
	tests := []struct {
		content string
		want    bool
	}{
		{`{"//": "` + generatedComment + `"}`, true},
		// The rest of the comment may be reworded without existing folders
		// becoming unrecognisable.
		{`{"//": "Generated by OpenCurdle. Edit the configuration instead."}`, true},
		{`{"//": "Generated by another tool."}`, false},
		{`{"//": "generated by opencurdle."}`, false},
		{`{"terraform": {}}`, false},
		{`not json`, false},
	}
	for _, tt := range tests {
		if got := IsGenerated([]byte(tt.content)); got != tt.want {
			t.Errorf("IsGenerated(%s) = %t, want %t", tt.content, got, tt.want)
		}
	}
}

const aliasProviders = `env "dev" {}

required_provider "aws" {
  source  = "hashicorp/aws"
  version = "~> 6.0"
}

provider "aws" {
  region = "eu-north-1"
}

provider "aws" {
  alias = "us_east_1"

  region = "us-east-1"
}
`

func TestRenderProviderAliases(t *testing.T) {
	cfg, _ := renderOne(t, aliasProviders+`
stack "cdn" {
  envs      = [envs.dev]
  providers = [provider.aws.us_east_1, provider.aws]

  app {
    source = "./app"
  }
}`)

	want := []any{
		map[string]any{"region": "eu-north-1"},
		map[string]any{"alias": "us_east_1", "region": "us-east-1"},
	}
	if diff := cmp.Diff(want, get(t, cfg, "provider", "aws")); diff != "" {
		t.Errorf("provider blocks (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(map[string]any{"source": "hashicorp/aws", "version": "~> 6.0"}, get(t, cfg, "terraform", "required_providers", "aws")); diff != "" {
		t.Errorf("required_providers (-want +got):\n%s", diff)
	}

	// OpenTofu never passes aliases to a module by itself, so they are passed
	// under their own addresses, while the default configuration is still
	// inherited.
	wantProviders := map[string]any{"aws.us_east_1": "aws.us_east_1"}
	if diff := cmp.Diff(wantProviders, get(t, cfg, "module", "app", "providers")); diff != "" {
		t.Errorf("module providers (-want +got):\n%s", diff)
	}
}

func TestRenderAppProviders(t *testing.T) {
	cfg, _ := renderOne(t, aliasProviders+`
stack "tunnel" {
  envs      = [envs.dev]
  providers = [provider.aws, provider.aws.us_east_1]

  app {
    source = "./app"
    providers = {
      "aws.src" = provider.aws
      "aws.dst" = provider.aws.us_east_1
    }
  }
}`)

	want := map[string]any{"aws.src": "aws", "aws.dst": "aws.us_east_1"}
	if diff := cmp.Diff(want, get(t, cfg, "module", "app", "providers")); diff != "" {
		t.Errorf("module providers (-want +got):\n%s", diff)
	}

	// An empty map passes no providers, which differs from inheriting the
	// default configurations.
	cfg, _ = renderOne(t, aliasProviders+`
stack "tunnel" {
  envs      = [envs.dev]
  providers = [provider.aws.us_east_1]

  app {
    source    = "./app"
    providers = {}
  }
}`)
	if diff := cmp.Diff(map[string]any{}, get(t, cfg, "module", "app", "providers")); diff != "" {
		t.Errorf("empty module providers (-want +got):\n%s", diff)
	}

	// A null map returns to the automatic behaviour, for example after a
	// lower layer set a map.
	cfg, _ = renderOne(t, aliasProviders+`
defaults {
  app {
    providers = { "aws.src" = provider.aws }
  }
}

stack "cdn" {
  envs      = [envs.dev]
  providers = [provider.aws, provider.aws.us_east_1]

  app {
    source    = "./app"
    providers = null
  }
}`)
	if diff := cmp.Diff(map[string]any{"aws.us_east_1": "aws.us_east_1"}, get(t, cfg, "module", "app", "providers")); diff != "" {
		t.Errorf("module providers after null (-want +got):\n%s", diff)
	}

	// Without aliases, the module inherits the default configurations.
	cfg, _ = renderOne(t, aliasProviders+`
stack "plain" {
  envs      = [envs.dev]
  providers = [provider.aws]

  app {
    source = "./app"
  }
}`)
	if _, ok := get(t, cfg, "module", "app").(map[string]any)["providers"]; ok {
		t.Errorf("a stack without aliases must not set the module's providers: %#v", get(t, cfg, "module", "app"))
	}
}

// Stacks can require different versions of one provider, as during a
// migration between major versions, while sharing its configuration.
func TestRenderProviderVersionsPerStack(t *testing.T) {
	src := `env "dev" {}

required_provider "aws" {
  source  = "hashicorp/aws"
  version = "~> 6.0"
}

required_provider "aws_v5" {
  name    = "aws"
  source  = "hashicorp/aws"
  version = "~> 5.0"
}

provider "aws" {
  region = "eu-north-1"
}

defaults {
  providers = [provider.aws]
}

stack "new" {
  envs = [envs.dev]
}

stack "legacy" {
  envs               = [envs.dev]
  required_providers = [required_provider.aws_v5]
}
`
	for stack, version := range map[string]string{"dev/new": "~> 6.0", "dev/legacy": "~> 5.0"} {
		cfg := renderStack(t, src, stack)
		want := map[string]any{"aws": map[string]any{"source": "hashicorp/aws", "version": version}}
		if diff := cmp.Diff(want, get(t, cfg, "terraform", "required_providers")); diff != "" {
			t.Errorf("%s required_providers (-want +got):\n%s", stack, diff)
		}
		if diff := cmp.Diff([]any{map[string]any{"region": "eu-north-1"}}, get(t, cfg, "provider", "aws")); diff != "" {
			t.Errorf("%s provider (-want +got):\n%s", stack, diff)
		}
	}
}

// A stack whose own .tf files configure a provider still gets its
// requirement, since OpenTofu allows only one required_providers block.
func TestRenderRequiredProvidersWithoutConfiguration(t *testing.T) {
	cfg, _ := renderOne(t, `env "dev" {}

required_provider "cloudflare" {
  source  = "cloudflare/cloudflare"
  version = "~> 5.8"
}

stack "dns" {
  envs               = [envs.dev]
  required_providers = [required_provider.cloudflare]
}`)

	want := map[string]any{"cloudflare": map[string]any{"source": "cloudflare/cloudflare", "version": "~> 5.8"}}
	if diff := cmp.Diff(want, get(t, cfg, "terraform", "required_providers")); diff != "" {
		t.Errorf("required_providers (-want +got):\n%s", diff)
	}
	if _, ok := cfg["provider"]; ok {
		t.Errorf("no provider configuration expected: %#v", cfg["provider"])
	}
}

func TestRenderStackOutputs(t *testing.T) {
	src := `env "dev" {}
env "global" {}
defaults {
  dir = "${env.id}_${stack.name}"
}
required_provider "kubernetes" {
  source  = "hashicorp/kubernetes"
  version = "~> 2.0"
}
provider "kubernetes" {
  host = needs.database.endpoint
}
stack "database" {
  envs = [envs.dev]
  backend "gcs" {
    bucket = "acme-state"
    prefix = "dev/database"
  }
}
stack "dns" {
  envs = [envs.global]
}
stack "api" {
  envs      = [envs.dev]
  needs     = [stacks.database, envs.global.stacks.dns]
  providers = [provider.kubernetes]
  app {
    source     = "./apps/api"
    connection = needs.database.connection_name
    url        = "https://${needs.dns.zone}/$"
    subnet     = needs.database.subnets["europe-west1"].id
    first      = needs["dev/database"].hosts[0]
    both       = [needs.database.endpoint, "$${literal}"]
  }
}
`
	out := renderStack(t, src, "dev_api")

	module := get(t, out, "module", "app").(map[string]any)
	want := map[string]any{
		"connection": "${data.terraform_remote_state.dev_database.outputs.connection_name}",
		"url":        "https://${data.terraform_remote_state.global_dns.outputs.zone}/$",
		"subnet":     `${data.terraform_remote_state.dev_database.outputs.subnets["europe-west1"].id}`,
		"first":      "${data.terraform_remote_state.dev_database.outputs.hosts[0]}",
		"both":       []any{"${data.terraform_remote_state.dev_database.outputs.endpoint}", "$${literal}"},
	}
	for name, value := range want {
		if diff := cmp.Diff(value, module[name]); diff != "" {
			t.Errorf("argument %s (-want +got):\n%s", name, diff)
		}
	}

	host := get(t, out, "provider", "kubernetes", 0, "host")
	if host != "${data.terraform_remote_state.dev_database.outputs.endpoint}" {
		t.Errorf("provider host = %v", host)
	}

	wantStates := map[string]any{
		"dev_database": map[string]any{
			"backend": "gcs",
			"config":  map[string]any{"bucket": "acme-state", "prefix": "dev/database"},
		},
		"global_dns": map[string]any{
			"backend": "local",
			"config":  map[string]any{"path": "../global_dns/terraform.tfstate"},
		},
	}
	if diff := cmp.Diff(wantStates, get(t, out, "data", "terraform_remote_state")); diff != "" {
		t.Errorf("remote states (-want +got):\n%s", diff)
	}

	// The stack that is read gets no data source of its own.
	if _, ok := renderStack(t, src, "dev_database")["data"]; ok {
		t.Error("dev_database reads remote state")
	}
}

func TestRenderStackOutputsBackends(t *testing.T) {
	src := `env "dev" {}
stack "network" {
  envs = [envs.dev]
  dir  = "net/dev"
  backend "local" {
    path = "state/network.tfstate"
  }
}
stack "plain" {
  envs = [envs.dev]
  dir  = "plain/dev"
  backend "local" {}
}
stack "remote" {
  envs = [envs.dev]
  dir  = "remote"
  backend "remote" {
    organization = "acme"
    workspaces {
      name = "remote"
    }
  }
}
stack "api" {
  envs  = [envs.dev]
  needs = [stacks.network, stacks.plain, stacks.remote]
  dir   = "api"
  app {
    source  = "./apps/api"
    network = needs.network.id
    plain   = needs.plain.id
    remote  = needs.remote.id
  }
}
`
	want := map[string]any{
		"dev_network": map[string]any{
			"backend": "local",
			"config":  map[string]any{"path": "../net/dev/state/network.tfstate"},
		},
		// The local backend's default path is in the other stack's folder,
		// not the reading one's.
		"dev_plain": map[string]any{
			"backend": "local",
			"config":  map[string]any{"path": "../plain/dev/terraform.tfstate"},
		},
		"dev_remote": map[string]any{
			"backend": "remote",
			"config": map[string]any{
				"organization": "acme",
				"workspaces":   map[string]any{"name": "remote"},
			},
		},
	}
	got := get(t, renderStack(t, src, "api"), "data", "terraform_remote_state")
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("remote states (-want +got):\n%s", diff)
	}
}

// A layer that sets the local backend's path to null drops a lower layer's
// path, so the state is at the default path in the other stack's folder, and
// the data source must not resolve that default against its own folder.
func TestRenderStackOutputsNullLocalPath(t *testing.T) {
	src := `env "dev" {
  backend "local" {
    path          = null
    workspace_dir = null
  }
}

defaults {
  backend "local" {
    path          = "state/terraform.tfstate"
    workspace_dir = "state/workspaces"
  }
}

stack "net" {
  envs = [envs.dev]
}

stack "web" {
  envs  = [envs.dev]
  needs = [stacks.net]

  app {
    source = "./apps/web"
    id     = needs.net.id
  }
}
`
	want := map[string]any{
		"dev_net": map[string]any{
			"backend": "local",
			"config":  map[string]any{"path": "../net/terraform.tfstate"},
		},
	}
	got := get(t, renderStack(t, src, "dev/web"), "data", "terraform_remote_state")
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("remote states (-want +got):\n%s", diff)
	}
}

// Instance IDs such as a/b_c and a_b/c would name their data sources alike,
// so the second gets a suffix that is not the name of a third instance.
func TestRenderRemoteStateNameCollision(t *testing.T) {
	src := `env "a" {}
env "a_b" {}
env "dev" {}

stack "b_c" { envs = [envs.a] }
stack "c" { envs = [envs.a_b] }
stack "c_2" { envs = [envs.a_b] }

stack "r" {
  envs  = [envs.dev]
  needs = [envs.a.stacks.b_c, envs.a_b.stacks.c, envs.a_b.stacks.c_2]

  app {
    source = "./apps/r"
    x      = needs.b_c.o
    y      = needs.c.o
    z      = needs.c_2.o
  }
}
`
	out := renderStack(t, src, "dev/r")
	wantRefs := map[string]any{
		"source": "../../../apps/r",
		"x":      "${data.terraform_remote_state.a_b_c.outputs.o}",
		"y":      "${data.terraform_remote_state.a_b_c_3.outputs.o}",
		"z":      "${data.terraform_remote_state.a_b_c_2.outputs.o}",
	}
	if diff := cmp.Diff(wantRefs, get(t, out, "module", "app")); diff != "" {
		t.Errorf("module (-want +got):\n%s", diff)
	}

	states := get(t, out, "data", "terraform_remote_state").(map[string]any)
	wantPaths := map[string]string{
		"a_b_c":   "../../a/b_c/terraform.tfstate",
		"a_b_c_2": "../../a_b/c_2/terraform.tfstate",
		"a_b_c_3": "../../a_b/c/terraform.tfstate",
	}
	gotPaths := map[string]string{}
	for name, state := range states {
		gotPaths[name], _ = get(t, state.(map[string]any), "config", "path").(string)
	}
	if diff := cmp.Diff(wantPaths, gotPaths); diff != "" {
		t.Errorf("remote states (-want +got):\n%s", diff)
	}
}
