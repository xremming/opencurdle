package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// goldenDir is absolute, so that tests which change the working directory
// still find it.
var goldenDir = func() string {
	dir, err := filepath.Abs("testdata")
	if err != nil {
		panic(err)
	}
	return dir
}()

// golden compares got with the file of that name in testdata, which holds
// output that people or programs rely on, so that every change to it shows
// up in review. Run with -update to rewrite the file after an intended
// change.
func golden(t *testing.T, name, got string) {
	t.Helper()

	file := filepath.Join(goldenDir, name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}

	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("%s; run \"go test ./cmd/curdle -update\" to create it", err)
	}
	if diff := cmp.Diff(string(want), got); diff != "" {
		t.Errorf("output differs from testdata/%s (-want +got):\n%s\nRun \"go test ./cmd/curdle -update\" to accept an intended change.", name, diff)
	}
}
