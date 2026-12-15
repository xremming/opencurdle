// Package e2e runs curdle the way people do: it builds the binary once and
// runs every script in testdata against it, optionally with real OpenTofu
// and Terraform. See testdata/README.md for how to write a script.
package e2e

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/rogpeppe/go-internal/testscript"
)

var update = flag.Bool("update", false, "update the expected output in the scripts")

var (
	// curdleBin is the absolute path of the built binary.
	curdleBin string

	// tools holds the OpenTofu and Terraform binaries that scripts may run,
	// by command name. A tool without an entry is not enabled.
	tools = map[string]string{}

	// toolMu is held while OpenTofu or Terraform runs. Scripts run in
	// parallel and share one plugin cache, which neither tool promises is
	// safe for concurrent use.
	toolMu sync.Mutex
)

// runnerCommands are the curdle commands that run OpenTofu or Terraform.
var runnerCommands = []string{"init", "plan", "apply"}

func TestMain(m *testing.M) {
	code, err := setup(m)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to set up the end-to-end tests: %s.\n", err)
		os.Exit(1)
	}
	os.Exit(code)
}

func setup(m *testing.M) (int, error) {
	bin, err := os.MkdirTemp("", "curdle-e2e-bin")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(bin)

	// The binary is built once, as people build it, instead of running the
	// command's code inside the test process.
	curdleBin = filepath.Join(bin, "curdle")
	build := exec.Command("go", "build", "-o", curdleBin, "../cmd/curdle")
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	if err := build.Run(); err != nil {
		return 0, fmt.Errorf("building curdle: %w", err)
	}

	if err := findTools(bin); err != nil {
		return 0, err
	}
	// The wrappers come first in PATH, so that curdle runs them too.
	if err := os.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH")); err != nil {
		return 0, err
	}

	return m.Run(), nil
}

// findTools enables the tools named in CURDLE_E2E_TOOLS, a comma-separated
// list such as "tofu,terraform". Real tools are opt-in, because they
// download providers, which makes the tests slower and needs the network.
//
// Each enabled tool is put in bin as a wrapper that refuses every command
// that changes state, so that no script can change infrastructure, even by
// mistake.
func findTools(bin string) error {
	for name := range strings.SplitSeq(os.Getenv("CURDLE_E2E_TOOLS"), ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if name != "tofu" && name != "terraform" {
			return fmt.Errorf("CURDLE_E2E_TOOLS lists %q; the supported tools are tofu and terraform", name)
		}

		path, err := toolPath(name)
		if err != nil {
			return err
		}
		wrapper := fmt.Sprintf(`#!/bin/sh
# Written by the end-to-end tests, which never change state.
for arg in "$@"; do
  case "$arg" in
    apply|destroy|import|taint|untaint|state|force-unlock)
      echo "The end-to-end tests do not run \"%s $arg\"." >&2
      exit 99
      ;;
  esac
done
exec %s "$@"
`, name, shellQuote(path))
		if err := os.WriteFile(filepath.Join(bin, name), []byte(wrapper), 0o755); err != nil { //nolint:gosec // The wrapper must be executable.
			return err
		}
		tools[name] = path
	}

	return nil
}

// toolPath finds the binary of a tool. CURDLE_E2E_TOFU and
// CURDLE_E2E_TERRAFORM name it explicitly; otherwise it is looked up in
// PATH. A mise shim is resolved to the binary it runs, because shims pick
// the version from the working directory, and scripts run outside the
// repository.
func toolPath(name string) (string, error) {
	env := "CURDLE_E2E_" + strings.ToUpper(name)
	if path := os.Getenv(env); path != "" {
		if _, err := os.Stat(path); err != nil {
			return "", fmt.Errorf("%s: %w", env, err)
		}
		return filepath.Abs(path)
	}

	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("CURDLE_E2E_TOOLS enables %s, but it is not installed: %w", name, err)
	}
	if strings.Contains(filepath.ToSlash(path), "/mise/shims/") {
		out, err := exec.Command("mise", "which", name).Output()
		if err != nil {
			return "", fmt.Errorf("resolving the mise shim of %s: %w", name, err)
		}
		path = strings.TrimSpace(string(out))
	}

	return filepath.Abs(path)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// pluginCache returns the provider plugin cache shared by every script:
// CURDLE_E2E_PLUGIN_CACHE, or a folder in the user's cache, the same one CI
// keeps between runs.
func pluginCache() (string, error) {
	if dir := os.Getenv("CURDLE_E2E_PLUGIN_CACHE"); dir != "" {
		return filepath.Abs(dir)
	}
	cache := os.Getenv("XDG_CACHE_HOME")
	if cache == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		cache = filepath.Join(home, ".cache")
	}
	return filepath.Join(cache, "curdle", "e2e-plugins"), nil
}

type stateKey struct{}

// state is the per-script state of the custom commands.
type state struct {
	// status is the exit status of the last command that ran a binary.
	status int
}

func TestScripts(t *testing.T) {
	var cache string
	if len(tools) > 0 {
		var err error
		if cache, err = pluginCache(); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(cache, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	testscript.Run(t, testscript.Params{
		Dir:                 "testdata",
		UpdateScripts:       *update,
		RequireExplicitExec: true,
		RequireUniqueNames:  true,
		Setup: func(env *testscript.Env) error {
			env.Values[stateKey{}] = &state{}

			// Providers talk to OpenTofu over a Unix socket in TMPDIR, and
			// testscript's TMPDIR inside the work folder is longer than the
			// 104 bytes macOS allows in a socket path.
			tmp, err := os.MkdirTemp("", "ce") //nolint:usetesting // t.TempDir is as long as the work folder.
			if err != nil {
				return err
			}
			env.Defer(func() { _ = os.RemoveAll(tmp) })
			env.Setenv("TMPDIR", tmp)

			// Scripts see neither the developer's curdle configuration nor
			// their OpenTofu settings.
			for _, name := range []string{"CURDLE_DIR", "CURDLE_TOFU", "CURDLE_TERRAFORM", "TF_CLI_CONFIG_FILE", "TF_DATA_DIR", "TF_LOG", "TF_WORKSPACE"} {
				env.Setenv(name, "")
			}
			env.Setenv("TF_IN_AUTOMATION", "1")
			// Plain output, so that scripts can match it.
			env.Setenv("TF_CLI_ARGS", "-no-color")
			if cache != "" {
				env.Setenv("TF_PLUGIN_CACHE_DIR", cache)
			}
			return nil
		},
		Condition: func(cond string) (bool, error) {
			switch cond {
			case "tofu", "terraform":
				_, ok := tools[cond]
				return ok, nil
			}
			return false, fmt.Errorf("unknown condition %q", cond)
		},
		Cmds: map[string]func(ts *testscript.TestScript, neg bool, args []string){
			"curdle":    curdleCommand,
			"tofu":      toolCommand("tofu"),
			"terraform": toolCommand("terraform"),
			"status":    statusCommand,
		},
	})
}

// curdleCommand runs the built binary. It must exit with status 0, or with
// any other status when negated; "status" checks the exact value.
func curdleCommand(ts *testscript.TestScript, neg bool, args []string) {
	if slices.Contains(args, "apply") {
		ts.Fatalf("the end-to-end tests do not run apply")
	}
	if slices.ContainsFunc(args, func(arg string) bool { return slices.Contains(runnerCommands, arg) }) {
		toolMu.Lock()
		defer toolMu.Unlock()
	}

	// The binary is run by its path, so that scripts can change PATH to
	// control which tools curdle finds.
	run(ts, neg, "curdle", curdleBin, args)
}

// toolCommand runs OpenTofu or Terraform through its wrapper. Lines that
// use it must be guarded by the tool's condition, such as [tofu].
func toolCommand(name string) func(ts *testscript.TestScript, neg bool, args []string) {
	return func(ts *testscript.TestScript, neg bool, args []string) {
		if _, ok := tools[name]; !ok {
			ts.Fatalf("%s is not enabled; guard the line with [%s]", name, name)
		}
		toolMu.Lock()
		defer toolMu.Unlock()
		run(ts, neg, name, name, args)
	}
}

func run(ts *testscript.TestScript, neg bool, name, path string, args []string) {
	st := ts.Value(stateKey{}).(*state)
	err := ts.Exec(path, args...)
	st.status = 0
	var exitErr *exec.ExitError
	switch {
	case errors.As(err, &exitErr):
		st.status = exitErr.ExitCode()
	case err != nil:
		ts.Fatalf("running %s: %v", name, err)
	}

	switch {
	case neg && st.status == 0:
		ts.Fatalf("%s succeeded unexpectedly", name)
	case !neg && st.status != 0:
		ts.Fatalf("%s failed with status %d", name, st.status)
	}
}

// statusCommand checks the exit status of the last curdle, tofu or
// terraform command.
func statusCommand(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 1 {
		ts.Fatalf("usage: status <code>")
	}
	want, err := strconv.Atoi(args[0])
	ts.Check(err)
	if got := ts.Value(stateKey{}).(*state).status; got != want {
		ts.Fatalf("the last command exited with status %d, want %d", got, want)
	}
}
