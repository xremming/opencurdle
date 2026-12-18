package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// writeTree creates files under a temporary folder and returns its path.
// Paths ending in a slash are created as empty folders.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()

	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if strings.HasSuffix(name, "/") {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Temporary folders can sit behind symbolic links, such as /var on
	// macOS, which FindDir does not resolve.
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}

	return resolved
}

func TestFindDir(t *testing.T) {
	root := writeTree(t, map[string]string{
		".git/":                    "",
		".curdle":                  `dir = "infra"`,
		"infra/curdle.hcl":         "",
		"infra/apps/api/main.tf":   "",
		"src/deep/folder/":         "",
		"other/.config/curdle.hcl": `dir = "../infra"`,
		"other/sub/":               "",
		// Neither a file named .config nor folders named like a marker or
		// a pointer are one, so the search goes on past them.
		"file/.config":        "",
		"folders/curdle.hcl/": "",
		"folders/.curdle/":    "",
	})
	infra := filepath.Join(root, "infra")

	for _, start := range []string{"", "infra", "infra/apps/api", "src/deep/folder", "other/sub", "file", "folders"} {
		got, diags := NewLoader().FindDir(filepath.Join(root, start))
		if diags.HasErrors() {
			t.Errorf("from %q: %s", start, diags.Error())
			continue
		}
		if got != infra {
			t.Errorf("from %q: got %s, want %s", start, got, infra)
		}
	}
}

func TestFindDirErrors(t *testing.T) {
	tests := []struct {
		name    string
		files   map[string]string
		start   string
		summary string
		detail  string
	}{
		{
			name:    "nothing up to the repository root",
			files:   map[string]string{"repo/.git/": "", "repo/a/b/": "", "curdle.hcl": ""},
			start:   "repo/a/b",
			summary: "No configuration found",
			detail:  "--dir",
		},
		{
			name:    "pointer to a folder without a marker",
			files:   map[string]string{".git/": "", ".curdle": `dir = "infra"`, "infra/main.hcl": ""},
			summary: "Invalid configuration pointer",
		},
		{
			name: "two pointers",
			files: map[string]string{
				".git/":              "",
				".curdle":            `dir = "infra"`,
				".config/curdle.hcl": `dir = "infra"`,
				"infra/curdle.hcl":   "",
			},
			summary: "Conflicting configuration pointers",
		},
		{
			name:    "pointer without dir",
			files:   map[string]string{".git/": "", ".curdle": `folder = "infra"`},
			summary: "Missing required argument",
		},
		{
			name:    "pointer with a reference",
			files:   map[string]string{".git/": "", ".curdle": `dir = local.infra`},
			summary: "Reference not allowed here",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := writeTree(t, tt.files)
			_, diags := NewLoader().FindDir(filepath.Join(root, tt.start))
			if !diags.HasErrors() {
				t.Fatal("expected an error")
			}
			if diags[0].Summary != tt.summary || !strings.Contains(diags[0].Detail, tt.detail) {
				t.Errorf("got %q: %s", diags[0].Summary, diags[0].Detail)
			}
		})
	}
}

// TestFindDirUnreadableCandidate checks that a marker the search cannot
// check is not skipped for a configuration further up, which someone else
// may have planted.
func TestFindDirUnreadableCandidate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no permission bits for folders")
	}
	if os.Getuid() == 0 {
		t.Skip("root can read every folder")
	}

	root := writeTree(t, map[string]string{
		".git/":      "",
		"curdle.hcl": "",
		"locked/a/":  "",
	})
	locked := filepath.Join(root, "locked")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	if got, _ := NewLoader().FindDir(filepath.Join(locked, "a")); got == root {
		t.Errorf("got %s, the configuration above a folder that cannot be read", got)
	}
}

// TestFindDirStopsAtHome checks that outside a repository the search does
// not look in the home folder, where .config/curdle.hcl is the user's own
// settings rather than a pointer, or in the folders above it.
func TestFindDirStopsAtHome(t *testing.T) {
	root := writeTree(t, map[string]string{
		"curdle.hcl":              "",
		"home/.config/curdle.hcl": `dir = "infra"`,
		"home/infra/curdle.hcl":   "",
		"home/scratch/a/":         "",
	})
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("USERPROFILE", filepath.Join(root, "home"))

	_, diags := NewLoader().FindDir(filepath.Join(root, "home", "scratch", "a"))
	if !diags.HasErrors() || !strings.Contains(diags[0].Detail, "does not look in your home folder") {
		t.Errorf("got %s", diags.Error())
	}

	// A configuration below the home folder is still found.
	infra := filepath.Join(root, "home", "infra")
	if got, diags := NewLoader().FindDir(infra); diags.HasErrors() || got != infra {
		t.Errorf("got %s: %s", got, diags.Error())
	}
}

// TestFindDirSkipsSharedFolders checks that the search does not look in a
// folder that other users can add files to, such as /tmp, where anyone could
// plant a configuration. A folder of the user's own that every user can
// write to is still searched, as checkouts on Windows drives under WSL or in
// some CI containers have every folder writable by all.
func TestFindDirSkipsSharedFolders(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no permission bit for every user")
	}

	root := writeTree(t, map[string]string{
		"shared/curdle.hcl": "",
		"shared/mine/a/":    "",
	})
	shared := filepath.Join(root, "shared")
	start := filepath.Join(shared, "mine", "a")

	if err := os.Chmod(shared, 0o777); err != nil {
		t.Fatal(err)
	}
	if got, diags := NewLoader().FindDir(start); diags.HasErrors() || got != shared {
		t.Errorf("own folder writable by all: got %s: %s", got, diags.Error())
	}

	if err := os.Chmod(shared, 0o777|os.ModeSticky); err != nil {
		t.Fatal(err)
	}
	_, diags := NewLoader().FindDir(start)
	if !diags.HasErrors() || !strings.Contains(diags[0].Detail, "because other users can add files to it") {
		t.Errorf("folder with the sticky bit: got %s", diags.Error())
	}
}
