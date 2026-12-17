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

	orphans, err := render.Orphans(cfg.StacksDir, files)
	if err != nil {
		t.Fatal(err)
	}
	for _, orphan := range orphans {
		t.Errorf("examples/multi-env/stacks/%s matches no stack instance; remove it", orphan.Dir)
	}
}

func TestExampleOrder(t *testing.T) {
	code, stdout, stderr := runCommand(t, "list", "--dir", exampleDir)
	if code != 0 {
		t.Fatalf("list failed: %s", stderr)
	}

	// Layer by layer: shared infrastructure and stacks without dependencies
	// first, then each deployment env after the one before it.
	want := []string{
		"global/dns", "global/projects", "local/identity",
		"backups/backup-storage", "dev/network", "local/identity-config", "tools/ci-runners", "tools/monitoring",
		"dev/database", "local/api",
		"dev/identity",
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

	// Planning one prod stack pulls in the projects stack through the env
	// order, because it sets include_with_dependents.
	code, stdout, _ = runCommand(t, "list", "--dir", exampleDir, "prod/api")
	if code != 0 || stdout != "global/projects\nprod/api\n" {
		t.Errorf("list prod/api: code %d, stdout %q", code, stdout)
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
		{"example/explain-dev-api-variable.txt", []string{"explain", "dev/api", "variable.tenants"}},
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
		for _, a := range allowed {
			if a.Reason == "" {
				t.Errorf("the intended difference %q in %q has no reason", a.Path, a.File)
			}
		}
	}

	problems := compareStacks(t, files, stacksDir, allowed)
	for _, problem := range problems {
		t.Error(problem)
	}
	for _, a := range allowed {
		if a.used == 0 {
			t.Errorf("the intended difference %q in %q matches nothing; remove it", a.Path, a.File)
		}
	}
	if len(problems) == 0 {
		t.Logf("%d files match, with %d intended differences.", len(files), len(allowed))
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
// same result on every machine and in CI.
func TestExampleIsHermetic(t *testing.T) {
	ignored := gitignorePatterns(t, filepath.Join(exampleDir, ".gitignore"))
	want := readTree(t, filepath.Join(exampleDir, "stacks"), ignored)

	copyDir := filepath.Join(t.TempDir(), "somewhere", "else", "multi-env")
	if err := os.CopyFS(copyDir, os.DirFS(exampleDir)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(copyDir, "stacks")); err != nil {
		t.Fatal(err)
	}

	t.Chdir(t.TempDir())
	t.Setenv("PATH", "")
	t.Setenv("HOME", filepath.Join(t.TempDir(), "no-home"))
	t.Setenv("CURDLE_DIR", filepath.Join(t.TempDir(), "not-a-configuration"))
	t.Setenv("CURDLE_TOFU", "/nonexistent/tofu")
	t.Setenv("TF_DATA_DIR", "/nonexistent")
	t.Setenv("TF_VAR_project", "from-the-environment")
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
