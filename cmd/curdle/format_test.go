package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zclconf/go-cty/cty"

	"github.com/xremming/opencurdle/internal/config"
)

// writeConfig writes a configuration folder with the given files and returns
// its path.
func writeConfig(t *testing.T, files map[string]string) string {
	t.Helper()

	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return dir
}

func TestFormat(t *testing.T) {
	unformatted := "env \"dev\" {}\nstack \"api\" {\n  envs = [envs.dev]\n  dir = \"api\"\n}\n"
	formatted := "env \"dev\" {}\nstack \"api\" {\n  envs = [envs.dev]\n  dir  = \"api\"\n}\n"
	dir := writeConfig(t, map[string]string{"curdle.hcl": unformatted, "notes.txt": "dir = 1\n"})
	file := filepath.Join(dir, "curdle.hcl")

	code, stdout, stderr := runCommand(t, "fmt", "--check", "--dir", dir)
	if code != 1 || !strings.Contains(stdout, "curdle.hcl is not formatted.") || !strings.Contains(stdout, "+  dir  = \"api\"") {
		t.Errorf("fmt --check: code %d, stdout %q", code, stdout)
	}
	if !strings.Contains(stderr, "Found 1 configuration file that is not formatted.") {
		t.Errorf("fmt --check: stderr %q", stderr)
	}
	if content, _ := os.ReadFile(file); string(content) != unformatted {
		t.Errorf("fmt --check changed the file:\n%s", content)
	}

	code, stdout, stderr = runCommand(t, "fmt", "--dir", dir)
	if code != 0 || stderr != "" || !strings.Contains(stdout, "Formatted ") {
		t.Errorf("fmt: code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if content, _ := os.ReadFile(file); string(content) != formatted {
		t.Errorf("fmt wrote:\n%s", content)
	}
	if content, _ := os.ReadFile(filepath.Join(dir, "notes.txt")); string(content) != "dir = 1\n" {
		t.Errorf("fmt changed a file that is not configuration:\n%s", content)
	}

	if code, stdout, stderr := runCommand(t, "fmt", "--check", "--dir", dir); code != 0 || stdout != "" || stderr != "" {
		t.Errorf("fmt --check after fmt: code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

// TestFormatDiagnostics checks that fmt reports unformatted files and
// failures in the format chosen with --diagnostics.
func TestFormatDiagnostics(t *testing.T) {
	dir := writeConfig(t, map[string]string{"curdle.hcl": "env \"dev\" {}\nstack \"api\" {\n  envs = [envs.dev]\n  dir = \"api\"\n}\n"})
	file := filepath.Join(dir, "curdle.hcl")

	tests := []struct {
		format, stdout, stderr string
	}{
		{format: "compact", stderr: file + ":4:1: error: File is not formatted: Run \"curdle fmt\" to format it.\n"},
		{format: "json", stderr: `{"severity":"error","summary":"File is not formatted","detail":"Run \"curdle fmt\" to format it.",` +
			`"range":{"filename":"` + file + `","start":{"line":4,"column":1,"byte":47},"end":{"line":4,"column":14,"byte":60}}}` + "\n"},
		{format: "github", stdout: "::error file=" + githubProperty(file) + ",line=4,col=1,endLine=4,endColumn=14,title=File is not formatted::Run \"curdle fmt\" to format it.\n"},
	}
	for _, tt := range tests {
		t.Run(tt.format, func(t *testing.T) {
			code, stdout, stderr := runCommand(t, "fmt", "--check", "--dir", dir, "--diagnostics", tt.format)
			// The diff is printed before any workflow command.
			_, stdout, _ = strings.Cut(stdout, "\n\n")
			if code != 1 || stdout != tt.stdout || stderr != tt.stderr {
				t.Errorf("code %d\nstdout %q\nwant   %q\nstderr %q\nwant   %q", code, stdout, tt.stdout, stderr, tt.stderr)
			}
		})
	}

	missing := filepath.Join(dir, "missing")
	code, _, stderr := runCommand(t, "fmt", "--dir", missing, "--diagnostics", "json")
	want := `{"severity":"error","summary":"Failed to read configuration directory","detail":"Could not read ` + missing + `: open ` + missing + `: no such file or directory."}` + "\n"
	if code != 1 || stderr != want {
		t.Errorf("fmt of a missing folder: code %d\nstderr %q\nwant   %q", code, stderr, want)
	}
}

func TestFormatLeavesSyntaxErrorsAlone(t *testing.T) {
	broken := "stack \"api\" {\n  envs = [\n"
	dir := writeConfig(t, map[string]string{"curdle.hcl": broken})

	code, _, stderr := runCommand(t, "fmt", "--dir", dir, "--diagnostics", "compact")
	if code != 1 || !strings.Contains(stderr, "curdle.hcl:") || !strings.Contains(stderr, ": error: ") {
		t.Errorf("fmt: code %d, stderr %q", code, stderr)
	}
	if content, _ := os.ReadFile(filepath.Join(dir, "curdle.hcl")); string(content) != broken {
		t.Errorf("fmt changed a file with syntax errors:\n%s", content)
	}
}

// A pre-commit hook runs fmt on a whole folder, so one file that cannot be
// formatted must not keep the others from being formatted or checked.
func TestFormatGoesOnAfterAFailure(t *testing.T) {
	const (
		broken      = "stack \"api\" {\n  envs = [\n"
		unformatted = "env \"dev\" {}\nstack \"web\" {\n  envs = [envs.dev]\n  dir = \"web\"\n}\n"
		formatted   = "env \"dev\" {}\nstack \"web\" {\n  envs = [envs.dev]\n  dir  = \"web\"\n}\n"
	)
	setup := func(t *testing.T) string {
		t.Helper()
		dir := writeConfig(t, map[string]string{"a-broken.hcl": broken, "b-web.hcl": unformatted, "c-readonly.hcl": unformatted})
		// Formatting keeps a file's mode.
		if err := os.Chmod(filepath.Join(dir, "b-web.hcl"), 0o640); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(dir, "c-readonly.hcl"), 0o440); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	read := func(t *testing.T, dir, name string) string {
		t.Helper()
		content, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(content)
	}

	t.Run("check", func(t *testing.T) {
		dir := setup(t)
		code, stdout, stderr := runCommand(t, "fmt", "--check", "--dir", dir, "--diagnostics", "compact")
		if code != 1 {
			t.Errorf("code %d, want 1", code)
		}
		for _, want := range []string{"b-web.hcl is not formatted.", "c-readonly.hcl is not formatted."} {
			if !strings.Contains(stdout, want) {
				t.Errorf("stdout lacks %q:\n%s", want, stdout)
			}
		}
		// With a diagnostics format for tools, each unformatted file gets a
		// diagnostic of its own instead of the summary for people.
		for _, want := range []string{"a-broken.hcl:", "b-web.hcl:4:1: error: File is not formatted", "c-readonly.hcl:4:1: error: File is not formatted"} {
			if !strings.Contains(stderr, want) {
				t.Errorf("stderr lacks %q:\n%s", want, stderr)
			}
		}
		for name, want := range map[string]string{"a-broken.hcl": broken, "b-web.hcl": unformatted, "c-readonly.hcl": unformatted} {
			if got := read(t, dir, name); got != want {
				t.Errorf("fmt --check changed %s:\n%s", name, got)
			}
		}
	})

	t.Run("format", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root can write to a read-only file")
		}
		dir := setup(t)
		code, stdout, stderr := runCommand(t, "fmt", "--dir", dir, "--diagnostics", "compact")
		if code != 1 {
			t.Errorf("code %d, want 1", code)
		}
		if !strings.Contains(stdout, "Formatted "+filepath.Join(dir, "b-web.hcl")+".") {
			t.Errorf("stdout = %q", stdout)
		}
		for _, want := range []string{"a-broken.hcl:", "Failed to write configuration file: Could not write " + filepath.Join(dir, "c-readonly.hcl")} {
			if !strings.Contains(stderr, want) {
				t.Errorf("stderr lacks %q:\n%s", want, stderr)
			}
		}
		if got := read(t, dir, "a-broken.hcl"); got != broken {
			t.Errorf("fmt changed a file with syntax errors:\n%s", got)
		}
		if got := read(t, dir, "b-web.hcl"); got != formatted {
			t.Errorf("fmt wrote:\n%s", got)
		}
		info, err := os.Stat(filepath.Join(dir, "b-web.hcl"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o640 {
			t.Errorf("the formatted file has the mode %v, want 0640", info.Mode().Perm())
		}
	})
}

func TestValidate(t *testing.T) {
	code, stdout, stderr := runCommand(t, "validate", "--dir", exampleDir)
	if code != 0 || stderr != "" || stdout != "The configuration is valid: 23 stack instances.\n" {
		t.Errorf("validate: code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

func TestDiagnosticFormats(t *testing.T) {
	dir := writeConfig(t, map[string]string{"curdle.hcl": `env "dev" {}
stack "api" {
  envs = [envs.dev]
  app {
    source = "./apps/api"
    value  = needs.database.url
  }
}
`})
	file := filepath.Join(dir, "curdle.hcl")

	tests := []struct {
		format         string
		stdout, stderr string
	}{
		{
			format: "compact",
			stderr: file + ":6:14: error: Stack not in needs: This stack instance does not need database, so it cannot read its outputs. " +
				"Add the stack to needs first. This happened while evaluating the stack instance dev/api.\n",
		},
		{
			format: "json",
			stderr: `{"severity":"error","summary":"Stack not in needs","detail":"This stack instance does not need database, so it cannot read its outputs. ` +
				`Add the stack to needs first.\n\nThis happened while evaluating the stack instance dev/api.",` +
				`"range":{"filename":"` + file + `","start":{"line":6,"column":14,"byte":94},"end":{"line":6,"column":32,"byte":112}}}` + "\n",
		},
		{
			format: "github",
			stdout: "::error file=" + githubProperty(file) + ",line=6,col=14,endLine=6,endColumn=32,title=Stack not in needs::" +
				"This stack instance does not need database, so it cannot read its outputs. Add the stack to needs first." +
				"%0A%0AThis happened while evaluating the stack instance dev/api.\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.format, func(t *testing.T) {
			code, stdout, stderr := runCommand(t, "validate", "--dir", dir, "--diagnostics", tt.format)
			if code != 1 || stdout != tt.stdout || stderr != tt.stderr {
				t.Errorf("code %d\nstdout %q\nwant   %q\nstderr %q\nwant   %q", code, stdout, tt.stdout, stderr, tt.stderr)
			}
		})
	}

	if code, _, stderr := runCommand(t, "validate", "--dir", dir, "--diagnostics", "xml"); code != 1 || !strings.Contains(stderr, "--diagnostics must be one of") {
		t.Errorf("unknown format: code %d, stderr %q", code, stderr)
	}
}

// TestGithubPaths checks that annotations name files relative to the
// repository root, which GitHub resolves them against, from any folder.
func TestGithubPaths(t *testing.T) {
	t.Setenv("GITHUB_WORKSPACE", "")
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	infra := filepath.Join(root, "infra")
	if err := os.MkdirAll(infra, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(infra, "curdle.hcl"), []byte("stack \"x\" {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct{ wd, dir string }{
		{root, "infra"},
		{infra, ""},
		{t.TempDir(), infra},
	} {
		t.Chdir(tt.wd)
		args := []string{"validate", "--diagnostics", "github"}
		if tt.dir != "" {
			args = append(args, "--dir", tt.dir)
		}
		code, stdout, stderr := runCommand(t, args...)
		if code != 1 || !strings.HasPrefix(stdout, "::error file=infra/curdle.hcl,line=1,") {
			t.Errorf("validate from %s with --dir %q: code %d, stdout %q, stderr %q", tt.wd, tt.dir, code, stdout, stderr)
		}
	}

	// Without a repository, GITHUB_WORKSPACE is the root, and files outside
	// it keep their name.
	if err := os.Remove(filepath.Join(root, ".git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_WORKSPACE", root)
	if got := githubPath(filepath.Join(infra, "curdle.hcl")); got != "infra/curdle.hcl" {
		t.Errorf("githubPath in GITHUB_WORKSPACE = %q", got)
	}
	outside := filepath.Join(t.TempDir(), "curdle.hcl")
	if got := githubPath(outside); got != outside {
		t.Errorf("githubPath outside GITHUB_WORKSPACE = %q", got)
	}
}

func TestGithubEscaping(t *testing.T) {
	if got := githubProperty("a:b,c%d\ne"); got != "a%3Ab%2Cc%25d%0Ae" {
		t.Errorf("githubProperty = %q", got)
	}
	if got := githubData("a:b,c%d\r\ne"); got != "a:b,c%25d%0D%0Ae" {
		t.Errorf("githubData = %q", got)
	}
}

// TestDiagnosticFormatsPointAtValues checks that mistakes in how secrets are
// used, which used to be found only when generating or running, are reported
// at the expression in every format, once for all the instances they affect.
func TestDiagnosticFormatsPointAtValues(t *testing.T) {
	const preamble = `env "dev" {}
env "prod" {}
secret_source "vault" { command = ["vault"] }
secret "token" {
  source = secret_source.vault
  key    = "T"
}
required_provider "p" {
  source  = "acme/p"
  version = "1.0"
}
provider "p" { value = secret.token }
`
	tests := []struct {
		name    string
		stack   string
		summary string
		line    string
	}{
		{
			name:    "secret named like a variable",
			stack:   "stack \"app\" {\n  envs      = [envs.dev, envs.prod]\n  providers = [provider.p]\n  variables {\n    token = \"x\"\n  }\n}\n",
			summary: "Secret named like a variable",
			line:    "17",
		},
		{
			name:    "quoted secret in the environment",
			stack:   "stack \"app\" {\n  envs = [envs.dev, envs.prod]\n  environment {\n    TOKEN = format(\"%q\", secret.token)\n  }\n}\n",
			summary: "Invalid use of a secret or output",
			line:    "16",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := writeConfig(t, map[string]string{"curdle.hcl": preamble + tt.stack})
			file := filepath.Join(dir, "curdle.hcl")
			once := "This happened while evaluating the stack instances dev/app and prod/app."

			code, _, stderr := runCommand(t, "validate", "--dir", dir, "--diagnostics", "compact")
			if lines := strings.Split(strings.TrimSpace(stderr), "\n"); code != 1 || len(lines) != 1 ||
				!strings.HasPrefix(stderr, file+":"+tt.line+":") || !strings.Contains(stderr, ": error: "+tt.summary+": ") ||
				!strings.Contains(stderr, once) {
				t.Errorf("compact: code %d, stderr %q", code, stderr)
			}

			code, stdout, _ := runCommand(t, "validate", "--dir", dir, "--diagnostics", "github")
			if code != 1 || strings.Count(stdout, "::error ") != 1 ||
				!strings.HasPrefix(stdout, "::error file="+githubProperty(file)+",line="+tt.line+",") {
				t.Errorf("github: code %d, stdout %q", code, stdout)
			}

			code, _, stderr = runCommand(t, "validate", "--dir", dir, "--diagnostics", "json")
			if code != 1 || strings.Count(stderr, "\n") != 1 ||
				!strings.Contains(stderr, `"summary":"`+tt.summary+`"`) ||
				!strings.Contains(stderr, `"range":{"filename":"`+file+`","start":{"line":`+tt.line+",") {
				t.Errorf("json: code %d, stderr %q", code, stderr)
			}
		})
	}
}

// TestRenderFailureIsABug checks the diagnostic for a configuration that
// cannot be rendered. Loading rules that out, so the configuration is built
// by hand.
func TestRenderFailureIsABug(t *testing.T) {
	cfg := &config.Config{StacksDir: t.TempDir(), Instances: []*config.Instance{{
		ID:        "dev/app",
		Env:       "dev",
		Name:      "app",
		Dir:       "dev/app",
		Variables: map[string]*config.Variable{"v": {Value: cty.UnknownVal(cty.String), Type: cty.String}},
	}}}

	var stdout, stderr bytes.Buffer
	c := &cli{diagnostics: "compact", stdout: &stdout, stderr: &stderr}
	if files, ok := renderFiles(c, cfg); ok {
		t.Fatalf("renderFiles succeeded with %d files", len(files))
	}

	want := `error: Failed to generate the stacks: Stack instance dev/app: variable "v": internal error: the value is not known when generating stacks. This is a bug in OpenCurdle. Please report it.` + "\n"
	if stdout.String() != "" || stderr.String() != want {
		t.Errorf("stdout %q\nstderr %q\nwant   %q", stdout.String(), stderr.String(), want)
	}
}
