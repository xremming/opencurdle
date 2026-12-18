package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"github.com/rogpeppe/go-internal/testscript"
)

// TestScriptCoverDirs checks that scripts, which run in parallel, never
// share a GOCOVERDIR: processes of a binary built with coverage that start
// at once in one folder can collide on its meta-data file.
func TestScriptCoverDirs(t *testing.T) {
	scripts := t.TempDir()
	for _, name := range []string{"a", "b", "c"} {
		if err := os.WriteFile(filepath.Join(scripts, name+".txtar"), []byte("exists $GOCOVERDIR\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files, err := filepath.Glob(filepath.Join(scripts, "*.txtar"))
	if err != nil {
		t.Fatal(err)
	}

	var (
		mu   sync.Mutex
		dirs = map[string]int{}
	)
	p := params(nil, files, "", false)
	setup := p.Setup
	p.Setup = func(env *testscript.Env) error {
		if err := setup(env); err != nil {
			return err
		}
		mu.Lock()
		defer mu.Unlock()
		dirs[env.Getenv("GOCOVERDIR")]++
		return nil
	}
	t.Run("scripts", func(t *testing.T) {
		testscript.Run(t, p)
	})

	if len(dirs) != len(files) {
		t.Errorf("%d scripts ran with GOCOVERDIR %v, want a folder each", len(files), dirs)
	}
	if _, ok := dirs[""]; ok {
		t.Error("a script ran without GOCOVERDIR")
	}
}

// TestMergeCoverage checks that the counters of every script reach the
// coverage folder, also when a script never ran curdle and left its folder
// empty.
func TestMergeCoverage(t *testing.T) {
	// A small program built with coverage stands in for curdle, which is
	// slower to build that way.
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "go.mod"), []byte("module example.com/cover\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "cover")
	build := exec.Command("go", "build", "-cover", "-o", bin, ".")
	build.Dir = src
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the program: %v\n%s", err, out)
	}

	root := t.TempDir()
	for _, name := range []string{"a", "b", "empty"} {
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if name == "empty" {
			continue
		}
		run := exec.Command(bin)
		run.Env = append(os.Environ(), "GOCOVERDIR="+dir)
		if out, err := run.CombinedOutput(); err != nil {
			t.Fatalf("running the program: %v\n%s", err, out)
		}
	}

	dir := t.TempDir()
	if err := mergeCoverage(root, dir); err != nil {
		t.Fatal(err)
	}
	for _, pattern := range []string{"covmeta.*", "covcounters.*"} {
		files, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			t.Fatal(err)
		}
		if len(files) != 1 {
			t.Errorf("merged folder has %d %s files, want 1", len(files), pattern)
		}
	}
	percent := exec.Command("go", "tool", "covdata", "percent", "-i="+dir)
	if out, err := percent.CombinedOutput(); err != nil {
		t.Errorf("reading the merged coverage: %v\n%s", err, out)
	}
}
