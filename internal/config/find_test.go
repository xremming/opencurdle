package config

import (
	"os"
	"path/filepath"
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
		".git/":                        "",
		".opencurdle":                  `dir = "infra"`,
		"infra/opencurdle.hcl":         "",
		"infra/apps/api/main.tf":       "",
		"src/deep/folder/":             "",
		"other/.config/opencurdle.hcl": `dir = "../infra"`,
		"other/sub/":                   "",
	})
	infra := filepath.Join(root, "infra")

	for _, start := range []string{"", "infra", "infra/apps/api", "src/deep/folder", "other/sub"} {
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
			files:   map[string]string{"repo/.git/": "", "repo/a/b/": "", "opencurdle.hcl": ""},
			start:   "repo/a/b",
			summary: "No configuration found",
			detail:  "--dir",
		},
		{
			name:    "pointer to a folder without a marker",
			files:   map[string]string{".git/": "", ".opencurdle": `dir = "infra"`, "infra/main.hcl": ""},
			summary: "Invalid configuration pointer",
		},
		{
			name: "two pointers",
			files: map[string]string{
				".git/":                  "",
				".opencurdle":            `dir = "infra"`,
				".config/opencurdle.hcl": `dir = "infra"`,
				"infra/opencurdle.hcl":   "",
			},
			summary: "Conflicting configuration pointers",
		},
		{
			name:    "pointer without dir",
			files:   map[string]string{".git/": "", ".opencurdle": `folder = "infra"`},
			summary: "Missing required argument",
		},
		{
			name:    "pointer with a reference",
			files:   map[string]string{".git/": "", ".opencurdle": `dir = local.infra`},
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
