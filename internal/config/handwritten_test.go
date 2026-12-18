package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// handwrittenSource returns a configuration whose db stack reads an output
// of the net stack, on line 12 when tool and net are a single line each, and
// one line further down for every further line of net.
func handwrittenSource(tool, net string) string {
	return tool + `
env "dev" {}
stack "net" {
  envs = [envs.dev]
` + net + `
}
stack "db" {
  envs  = [envs.dev]
  needs = [stacks.net]
  app {
    source = "./apps/db"
    vpc    = needs.net.vpc_id
  }
}`
}

func TestHandwrittenBackendOfReadStack(t *testing.T) {
	const s3 = `terraform {
  backend "s3" {
    bucket = "state"
  }
}
`

	tests := []struct {
		name  string
		tool  string
		net   string
		files map[string]string

		// detail is a substring of the error, or empty when there must be
		// none.
		detail string
	}{
		{
			name:   "backend block",
			files:  map[string]string{"backend.tf": s3},
			detail: "The stack instance dev/db reads outputs of dev/net, whose state is configured by a hand-written backend block in backend.tf, line 2, of the folder dev/net.",
		},
		{
			name:   "cloud block in JSON",
			files:  map[string]string{"main.tf.json": `{"terraform": {"cloud": {"organization": "acme"}}}`},
			detail: "hand-written cloud block in main.tf.json, line 1,",
		},
		{
			name:   "OpenTofu file",
			files:  map[string]string{"backend.tofu": s3},
			detail: "backend block in backend.tofu",
		},
		{
			name:  "OpenTofu file with Terraform",
			tool:  `terraform {}`,
			files: map[string]string{"backend.tofu": s3},
		},
		{
			name: "backend set in OpenCurdle",
			net: `  backend "s3" {
    bucket = "state"
  }`,
			files: map[string]string{"backend.tf": s3},
		},
		{
			name: "override file with backend set in OpenCurdle",
			net: `  backend "s3" {
    bucket = "state"
  }`,
			files:  map[string]string{"backend_override.tf": s3},
			detail: "The stack instance dev/db reads outputs of dev/net, whose backend set in OpenCurdle is replaced by a hand-written backend block in the override file backend_override.tf, line 2, of the folder dev/net.",
		},
		{
			name: "override.tf.json with backend set in OpenCurdle",
			net: `  backend "s3" {
    bucket = "state"
  }`,
			files:  map[string]string{"override.tf.json": `{"terraform": {"cloud": {"organization": "acme"}}}`},
			detail: "hand-written cloud block in the override file override.tf.json, line 1,",
		},
		{
			name: "OpenTofu override file with backend set in OpenCurdle",
			net: `  backend "s3" {
    bucket = "state"
  }`,
			files:  map[string]string{"state_override.tofu": s3},
			detail: "in the override file state_override.tofu,",
		},
		{
			name: "OpenTofu override file with Terraform",
			tool: `terraform {}`,
			net: `  backend "s3" {
    bucket = "state"
  }`,
			files: map[string]string{"state_override.tofu": s3},
		},
		{
			name: "override file preferred over an ordinary one",
			files: map[string]string{
				"a.tf":          s3,
				"b_override.tf": s3,
			},
			detail: "hand-written backend block in b_override.tf,",
		},
		{
			name: "name that only looks like an override file",
			net: `  backend "s3" {
    bucket = "state"
  }`,
			files: map[string]string{
				"myoverride.tf":   s3,
				"override.tf.bak": s3,
			},
		},
		{
			name:  "no backend",
			files: map[string]string{"main.tf": `resource "terraform_data" "x" {}`},
		},
		{
			name: "generated file",
			files: map[string]string{
				GeneratedConfigFile: `{"terraform": {"backend": {"s3": {"bucket": "state"}}}}`,
			},
		},
		{
			name: "hidden file and editor backup",
			files: map[string]string{
				".backend.tf": s3,
				"backend.tf~": s3,
			},
		},
		{
			name:  "file that does not parse",
			files: map[string]string{"broken.tf": `terraform { backend "s3" {`},
		},
		{
			name: "folder that does not exist",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "curdle.hcl"), []byte(handwrittenSource(tt.tool, tt.net)), 0o600); err != nil {
				t.Fatal(err)
			}
			if tt.files != nil {
				netDir := filepath.Join(dir, "stacks", "dev", "net")
				if err := os.MkdirAll(netDir, 0o750); err != nil {
					t.Fatal(err)
				}
				for name, content := range tt.files {
					if err := os.WriteFile(filepath.Join(netDir, name), []byte(content), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}

			loader := NewLoader()
			_, diags := loader.LoadDir(dir)
			if tt.detail == "" {
				if diags.HasErrors() {
					t.Fatalf("unexpected errors:\n%s", formatDiags(loader, diags))
				}
				return
			}

			if len(diags) != 1 {
				t.Fatalf("got %d diagnostics, want 1:\n%s", len(diags), formatDiags(loader, diags))
			}
			diag := diags[0]
			if diag.Summary != "Backend not set in OpenCurdle" || !strings.Contains(diag.Detail, tt.detail) {
				t.Errorf("diagnostic = %s: %s", diag.Summary, diag.Detail)
			}
			// The error points at the reference that reads the output.
			wantLine := 12 + strings.Count(tt.net, "\n")
			if diag.Subject == nil || diag.Subject.Start.Line != wantLine {
				t.Errorf("subject = %v, want line %d", diag.Subject, wantLine)
			}
		})
	}
}
