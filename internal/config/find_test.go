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

// setHome makes dir the user's home folder for the test.
func setHome(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

// skipInRepository skips a test of the search outside a repository when the
// temporary folder is inside one, where the home folder rules do not apply.
func skipInRepository(t *testing.T, dir string) {
	t.Helper()
	if root, ok := repositoryRoot(dir); ok {
		t.Skipf("the temporary folder is inside the repository at %s", root)
	}
}

// TestFindDirStopsAtHome checks that above the start folder the search does
// not look in the home folder, where .config/curdle.hcl is the user's own
// settings rather than a pointer, or in the folders above it.
func TestFindDirStopsAtHome(t *testing.T) {
	root := writeTree(t, map[string]string{
		"curdle.hcl":              "",
		"home/.config/curdle.hcl": `dir = "infra"`,
		"home/infra/curdle.hcl":   "",
		"home/scratch/a/":         "",
	})
	skipInRepository(t, root)
	home := filepath.Join(root, "home")
	setHome(t, home)

	_, diags := NewLoader().FindDir(filepath.Join(home, "scratch", "a"))
	want := home + " has " + filepath.Join(".config", "curdle.hcl") + ", but the search does not look in it, because it is your home folder and not in a repository."
	if !diags.HasErrors() || !strings.Contains(diags[0].Detail, want) {
		t.Errorf("got %s", diags.Error())
	}

	// A configuration below the home folder is still found.
	infra := filepath.Join(home, "infra")
	if got, diags := NewLoader().FindDir(infra); diags.HasErrors() || got != infra {
		t.Errorf("got %s: %s", got, diags.Error())
	}
}

// TestFindDirInHome checks that the home folder is searched when curdle runs
// there, or when it is the root of the repository, as in containers run with
// the checkout as their home folder.
func TestFindDirInHome(t *testing.T) {
	root := writeTree(t, map[string]string{
		"home/curdle.hcl": "",
		"home/.git/":      "",
		"home/sub/dir/":   "",
	})
	home := filepath.Join(root, "home")
	setHome(t, home)

	for _, start := range []string{home, filepath.Join(home, "sub", "dir")} {
		if got, diags := NewLoader().FindDir(start); diags.HasErrors() || got != home {
			t.Errorf("from %s: got %s: %s", start, got, diags.Error())
		}
	}

	// Without the .git entry, the home folder is searched only when curdle
	// runs there.
	skipInRepository(t, root)
	if err := os.Remove(filepath.Join(home, ".git")); err != nil {
		t.Fatal(err)
	}
	if got, diags := NewLoader().FindDir(home); diags.HasErrors() || got != home {
		t.Errorf("from the home folder: got %s: %s", got, diags.Error())
	}
	if _, diags := NewLoader().FindDir(filepath.Join(home, "sub", "dir")); !diags.HasErrors() {
		t.Error("from below the home folder: expected an error")
	}
}

// TestFindDirStopsAboveHome checks that a search starting outside the home
// folder does not climb into the folders above it, which belong to the
// system or to other users.
func TestFindDirStopsAboveHome(t *testing.T) {
	root := writeTree(t, map[string]string{
		"curdle.hcl":     "",
		"home/":          "",
		"other/project/": "",
	})
	skipInRepository(t, root)
	setHome(t, filepath.Join(root, "home"))

	_, diags := NewLoader().FindDir(filepath.Join(root, "other", "project"))
	if !diags.HasErrors() {
		t.Fatal("expected an error")
	}
	detail := diags[0].Detail
	if want := root + " has curdle.hcl, but the search does not look in it, because it is above your home folder and not in a repository."; !strings.Contains(detail, want) {
		t.Errorf("got %s", detail)
	}
	if !strings.Contains(detail, "Run curdle inside it, or name it with --dir.") || strings.Contains(detail, "configuration folder") {
		t.Errorf("got advice %s", detail)
	}
}

// TestFindDirHomeInRepository checks that inside a repository the search
// looks in the home folder and the folders above it, as in containers whose
// home folder is inside the checkout.
func TestFindDirHomeInRepository(t *testing.T) {
	root := writeTree(t, map[string]string{
		".git/":      "",
		"curdle.hcl": "",
		"ci/home/a/": "",
		"ci/work/a/": "",
	})
	setHome(t, filepath.Join(root, "ci", "home"))

	for _, start := range []string{"ci/home/a", "ci/work/a"} {
		if got, diags := NewLoader().FindDir(filepath.Join(root, start)); diags.HasErrors() || got != root {
			t.Errorf("from %s: got %s: %s", start, got, diags.Error())
		}
	}
}

// TestFindDirSkipsSharedFolders checks that the search does not look in a
// folder above the start folder that other users can add files to, such as
// /tmp, where anyone could plant a configuration. A folder of the user's own
// that every user can write to is still searched, as checkouts on Windows
// drives under WSL or in some CI containers have every folder writable by
// all, and so is a shared folder that curdle runs in.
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
	want := shared + " has curdle.hcl, but the search does not look in it, because other users can add files to it."
	if !diags.HasErrors() || !strings.Contains(diags[0].Detail, want) {
		t.Errorf("folder with the sticky bit: got %s", diags.Error())
	}

	if got, diags := NewLoader().FindDir(shared); diags.HasErrors() || got != shared {
		t.Errorf("from the folder with the sticky bit: got %s: %s", got, diags.Error())
	}
}
