package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/xremming/opencurdle/internal/config"
	"github.com/xremming/opencurdle/internal/jsondiff"
	"github.com/xremming/opencurdle/internal/render"
)

var update = flag.Bool("update", false, "regenerate the example's stacks folder and the expected output in testdata")

var exampleDir = filepath.Join("..", "..", "examples", "multi-env")

// TestExample is the acceptance test of the generator: the committed stacks
// folder of the multi-env example is its expected output. Run with -update to
// regenerate it after an intended change.
func TestExample(t *testing.T) {
	cfg := loadConfig(t, exampleDir)
	files, err := render.Render(cfg)
	if err != nil {
		t.Fatal(err)
	}

	if *update {
		if _, err := render.Write(cfg.StacksDir, files); err != nil {
			t.Fatal(err)
		}
	}

	for _, problem := range compareStacks(t, files, cfg.StacksDir, nil) {
		t.Errorf("%s; run \"go test ./cmd/curdle -run TestExample -update\" to accept intended changes", problem)
	}

	orphans, misnamed, err := render.Orphans(cfg.StacksDir, files)
	if err != nil {
		t.Fatal(err)
	}
	for _, orphan := range orphans {
		t.Errorf("examples/multi-env/stacks/%s matches no stack instance; remove it", orphan.Dir)
	}
	for _, m := range misnamed {
		t.Errorf("examples/multi-env/stacks/%s should be named %s; rename it", m.Dir, m.Want)
	}
}

func TestExampleOrder(t *testing.T) {
	code, stdout, stderr := runCommand(t, "list", "--dir", exampleDir)
	if code != 0 {
		t.Fatalf("list failed: %s", stderr)
	}

	// Layer by layer: the projects stack first, since everything else runs
	// in the projects it creates, then the rest of the shared
	// infrastructure, and then each deployment env after the one before it.
	want := []string{
		"global/projects",
		"global/dns",
		"backups/backup-storage", "dev/network", "local/identity", "tools/ci-runners", "tools/monitoring",
		"dev/database", "local/identity-config",
		"dev/identity", "local/api",
		"dev/identity-config",
		"dev/api",
		"staging/network",
		"staging/database",
		"staging/identity",
		"staging/identity-config",
		"staging/api",
		"prod/network",
		"prod/database",
		"prod/identity",
		"prod/identity-config",
		"prod/api",
	}
	if diff := cmp.Diff(want, strings.Fields(stdout)); diff != "" {
		t.Errorf("run order (-want +got):\n%s", diff)
	}

	// Planning one stack pulls in the projects stack, because it sets
	// include_with_dependents: through the env order for other envs, and
	// through needs for global/dns.
	for _, id := range []string{"prod/api", "local/identity", "global/dns"} {
		code, stdout, _ = runCommand(t, "list", "--dir", exampleDir, id)
		if code != 0 || stdout != "global/projects\n"+id+"\n" {
			t.Errorf("list %s: code %d, stdout %q", id, code, stdout)
		}
	}
}

// TestExampleOutputs compares the output that programs and people read for
// the example with golden files: the JSON of list and graph is a documented
// contract, and explain shows where every setting comes from. Run with
// -update to accept an intended change.
func TestExampleOutputs(t *testing.T) {
	tests := []struct {
		golden string
		args   []string
	}{
		{"example/list-prod-api.json", []string{"list", "--json", "--with-deps", "prod/api"}},
		{"example/graph-prod-api.json", []string{"graph", "--json", "prod/api"}},
		{"example/graph-prod.dot", []string{"graph", "prod/"}},
		{"example/explain-prod-api.txt", []string{"explain", "prod/api"}},
		{"example/explain-prod-api-min-instances.json", []string{"explain", "--json", "prod/api", "app.min_instances"}},
		{"example/explain-backup-storage-variable.txt", []string{"explain", "backups/backup-storage", "variable.tenants"}},
	}
	// The commands run in the example's folder, since they show the paths
	// of files outside the working folder relative to it only inside a git
	// repository, which a copy of the source may not be.
	t.Chdir(exampleDir)
	for _, tt := range tests {
		t.Run(tt.golden, func(t *testing.T) {
			code, stdout, stderr := runCommand(t, tt.args...)
			if code != 0 || stderr != "" {
				t.Fatalf("%q: code %d, stderr %q", tt.args, code, stderr)
			}
			golden(t, tt.golden, stdout)
		})
	}
}

// TestOutputIsStable runs the commands whose output programs read several
// times on the example, each loading the configuration afresh, and expects
// the same output every time.
func TestOutputIsStable(t *testing.T) {
	for _, args := range [][]string{
		{"inspect"},
		{"list", "--json"},
		{"graph"},
		{"graph", "--json", "prod/"},
		{"explain", "--json", "prod/api"},
	} {
		args = append(args, "--dir", exampleDir)
		_, first, _ := runCommand(t, args...)
		for range 5 {
			code, again, stderr := runCommand(t, args...)
			if code != 0 {
				t.Fatalf("%q: code %d, stderr %q", args, code, stderr)
			}
			if again != first {
				t.Fatalf("%q gave different output:\n%s", args, cmp.Diff(first, again))
			}
		}
	}
}

// TestCompareWithExistingOutput compares OpenCurdle's output for a private
// configuration with files another generator produced, to check a migration
// without committing either. It only runs when CURDLE_COMPARE_CONFIG
// names the folder of the OpenCurdle configuration:
//
//   - CURDLE_COMPARE_STACKS is the folder with the existing files. It
//     defaults to the configuration's stacks folder.
//   - CURDLE_COMPARE_DIFFERENCES is a JSON file listing the intended
//     differences, as objects with "file" and "path" glob patterns and a
//     "reason". "file" matches paths relative to the stacks folder, and
//     "path" matches JSON pointers, or "" for a file that only one side has.
//     It defaults to compare-differences.json in the configuration folder,
//     if that exists. Entries that match nothing fail the test, so that the
//     list stays exact.
func TestCompareWithExistingOutput(t *testing.T) {
	configDir := os.Getenv("CURDLE_COMPARE_CONFIG")
	if configDir == "" {
		t.Skip("CURDLE_COMPARE_CONFIG is not set")
	}

	cfg := loadConfig(t, configDir)
	files, err := render.Render(cfg)
	if err != nil {
		t.Fatal(err)
	}

	stacksDir := os.Getenv("CURDLE_COMPARE_STACKS")
	if stacksDir == "" {
		stacksDir = cfg.StacksDir
	}
	differencesFile := os.Getenv("CURDLE_COMPARE_DIFFERENCES")
	if differencesFile == "" {
		if p := filepath.Join(configDir, "compare-differences.json"); fileExists(p) {
			differencesFile = p
		}
	}

	var allowed []*allowance
	if differencesFile != "" {
		content, err := os.ReadFile(differencesFile)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(content, &allowed); err != nil {
			t.Fatalf("reading %s: %s", differencesFile, err)
		}
	}

	problems := compareWithAllowances(t, files, stacksDir, allowed)
	for _, problem := range problems {
		t.Error(problem)
	}
	if len(problems) == 0 {
		t.Logf("%d files match, with %d intended differences.", len(files), len(allowed))
	}
}

// compareWithAllowances returns the differences between the generated files
// and the files in dir that no allowance covers, followed by the allowances
// without a reason and those that match nothing, so that the list of
// intended differences stays exact.
func compareWithAllowances(t *testing.T, files []render.File, dir string, allowed []*allowance) []string {
	t.Helper()

	problems := compareStacks(t, files, dir, allowed)
	for _, a := range allowed {
		if a.Reason == "" {
			problems = append(problems, fmt.Sprintf("the intended difference %q in %q has no reason", a.Path, a.File))
		}
		if a.used == 0 {
			problems = append(problems, fmt.Sprintf("the intended difference %q in %q matches nothing; remove it", a.Path, a.File))
		}
	}

	return problems
}

func TestCompareWithAllowances(t *testing.T) {
	dir := t.TempDir()
	existing := map[string]string{
		"dev_app/config.tf.json":       `{"terraform": {"required_version": ">= 1.6"}, "variable": {"region": {"type": "string"}}, "locals": {"a": 1}}`,
		"dev_web/config.tf.json":       `{}`,
		"old_stack/config.tf.json":     `{}`,
		"old_stack/notes.txt":          "Not a generated file name.",
		".terraform/x/config.tf.json":  `{}`,
		"dev_web/.terraform/a/b.json":  `{}`,
		"dev_app/variables.auto.json":  `{}`,
		"dev_db/variables.auto.tfvars": `{}`,
	}
	for name, content := range existing {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files := []render.File{
		{Path: "dev_app/config.tf.json", Content: []byte(`{"terraform": {"required_version": ">= 1.8"}, "variable": {"region": {"type": "number"}}, "locals": {"a": 2}}`)},
		{Path: "dev_app/" + render.VariablesFile, Content: []byte(`{}`)},
		{Path: "dev_web/config.tf.json", Content: []byte(`{}`)},
		{Path: "dev_db/config.tf.json", Content: []byte(`{}`)},
	}
	allowed := []*allowance{
		{File: "*/config.tf.json", Path: "/terraform/required_version", Reason: "The version constraint is tightened."},
		// A file that only one side has is a difference at the path "".
		{File: "dev_app/" + render.VariablesFile, Path: "", Reason: "The variables are new."},
		// "*" does not cross a "/" in a JSON pointer either, so this misses
		// /variable/region/type.
		{File: "dev_app/config.tf.json", Path: "/variable/*", Reason: "Too shallow."},
		{File: "dev_app/config.tf.json", Path: "/locals/a"},
	}

	got := compareWithAllowances(t, files, dir, allowed)
	want := []string{
		"dev_app/config.tf.json: /variable/region/type: \"string\" became \"number\"",
		"dev_db/config.tf.json: the file is missing",
		"old_stack/config.tf.json: the file exists but is not generated",
		`the intended difference "/variable/*" in "dev_app/config.tf.json" matches nothing; remove it`,
		`the intended difference "/locals/a" in "dev_app/config.tf.json" has no reason`,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("problems (-want +got):\n%s", diff)
	}
	for i, used := range []int{1, 1, 0, 1} {
		if allowed[i].used != used {
			t.Errorf("allowance %d was used %d times, want %d", i, allowed[i].used, used)
		}
	}
}

// allowance is an intended difference between OpenCurdle's output and the
// existing files.
type allowance struct {
	File   string `json:"file"`
	Path   string `json:"path"`
	Reason string `json:"reason"`

	used int
}

func (a *allowance) matches(file, pointer string) bool {
	fileOK, err := path.Match(a.File, file)
	if err != nil || !fileOK {
		return false
	}
	pathOK, err := path.Match(a.Path, pointer)

	return err == nil && pathOK
}

// compareStacks compares generated files with the files in dir as JSON and
// returns a description of every difference no allowance covers. Generated
// files that dir lacks, and files in dir with a generated file's name that
// were not generated, are differences at the path "".
func compareStacks(t *testing.T, files []render.File, dir string, allowed []*allowance) []string {
	t.Helper()

	var problems []string
	report := func(file string, d jsondiff.Difference, what string) {
		for _, a := range allowed {
			if a.matches(file, d.Path) {
				a.used++
				return
			}
		}
		problems = append(problems, fmt.Sprintf("%s: %s", file, what))
	}

	generated := map[string]bool{}
	for _, f := range files {
		generated[f.Path] = true
		existing, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f.Path)))
		if errors.Is(err, fs.ErrNotExist) {
			report(f.Path, jsondiff.Difference{}, "the file is missing")
			continue
		}
		if err != nil {
			t.Fatal(err)
		}

		diffs, err := jsondiff.Compare(existing, f.Content)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %s", f.Path, err))
			continue
		}
		for _, d := range diffs {
			report(f.Path, d, d.String())
		}
	}

	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		switch {
		case errors.Is(err, fs.ErrNotExist) && p == dir:
			return fs.SkipAll
		case err != nil:
			return err
		case d.IsDir() && strings.HasPrefix(d.Name(), ".") && p != dir:
			return fs.SkipDir
		case d.IsDir() || !slices.Contains([]string{render.ConfigFile, render.VariablesFile}, d.Name()):
			return nil
		}

		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !generated[rel] {
			report(rel, jsondiff.Difference{}, "the file exists but is not generated")
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	slices.Sort(problems)

	return problems
}

func loadConfig(t *testing.T, dir string) *config.Config {
	t.Helper()

	cfg, diags := config.NewLoader().LoadDir(dir)
	if diags.HasErrors() {
		// The CLI prints diagnostics with their source, which is far easier
		// to read than the plain error.
		_, _, stderr := runCommand(t, "inspect", "--dir", dir)
		t.Fatalf("loading %s failed:\n%s", dir, stderr)
	}

	return cfg
}

func fileExists(p string) bool {
	_, err := os.Stat(p)

	return err == nil
}

// TestExampleIsHermetic generates the example from scratch somewhere else,
// with a different working directory and an environment in which no command
// can run, and expects exactly the committed files. Generation must give the
// same result on every machine and in CI. Hand-written files in the stack
// folders stay, and must come through unchanged.
func TestExampleIsHermetic(t *testing.T) {
	ignored := gitignorePatterns(t, filepath.Join(exampleDir, ".gitignore"))
	want := readTree(t, filepath.Join(exampleDir, "stacks"), ignored)

	copyDir := filepath.Join(t.TempDir(), "somewhere", "else", "multi-env")
	if err := os.CopyFS(copyDir, os.DirFS(exampleDir)); err != nil {
		t.Fatal(err)
	}
	for file := range want {
		if name := path.Base(file); name == render.ConfigFile || name == render.VariablesFile {
			if err := os.Remove(filepath.Join(copyDir, "stacks", filepath.FromSlash(file))); err != nil {
				t.Fatal(err)
			}
		}
	}

	t.Chdir(t.TempDir())
	t.Setenv("PATH", "")
	t.Setenv("HOME", filepath.Join(t.TempDir(), "no-home"))
	t.Setenv("CURDLE_DIR", filepath.Join(t.TempDir(), "not-a-configuration"))
	t.Setenv("CURDLE_TOFU", "/nonexistent/tofu")
	t.Setenv("TF_DATA_DIR", "/nonexistent")
	t.Setenv("TF_VAR_location", "from-the-environment")
	t.Setenv("TF_PLUGIN_CACHE_DIR", "/nonexistent")

	code, _, stderr := runCommand(t, "generate", "--dir", copyDir)
	if code != 0 {
		t.Fatalf("generate: code %d, stderr %q", code, stderr)
	}

	got := readTree(t, filepath.Join(copyDir, "stacks"), ignored)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("generated files differ from the committed ones (-want +got):\n%s", diff)
	}
}

// readTree returns the content of every file under dir, by slash-separated
// path, except those that ignored reports: running OpenTofu in an example
// stack leaves files behind that generate never writes.
func readTree(t *testing.T, dir string, ignored func(name string, isDir bool) bool) map[string]string {
	t.Helper()

	files := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ignored(d.Name(), d.IsDir()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		content, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = string(content)

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return files
}

// gitignorePatterns reads a .gitignore that holds only name patterns, such as
// "*.tfstate" or ".terraform/", and returns whether it ignores a file or
// folder of the given name.
func gitignorePatterns(t *testing.T, file string) func(name string, isDir bool) bool {
	t.Helper()

	content, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var patterns []string
	for line := range strings.Lines(string(content)) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Anything else would need a real gitignore matcher.
		if strings.ContainsAny(strings.TrimSuffix(line, "/"), "/!") {
			t.Fatalf("%s: the pattern %q is not a plain name pattern", file, line)
		}
		patterns = append(patterns, line)
	}

	return func(name string, isDir bool) bool {
		for _, pattern := range patterns {
			pattern, dirOnly := strings.CutSuffix(pattern, "/")
			if ok, _ := path.Match(pattern, name); ok && (isDir || !dirOnly) {
				return true
			}
		}
		return false
	}
}
