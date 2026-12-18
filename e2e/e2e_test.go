// Package e2e runs curdle the way people do: it builds the binary once and
// runs every script in testdata against it, optionally once per OpenTofu or
// Terraform variant. See testdata/README.md for how to write a script.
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

	// variants holds the OpenTofu and Terraform variants that the scripts
	// which use a tool run with, in the order CURDLE_E2E_TOOLS lists them.
	variants []*variant

	// noTool is what curdle runs as OpenTofu and Terraform outside a
	// variant: a stub that fails with a hint.
	noTool string

	// coverDir is the absolute path of CURDLE_E2E_COVERDIR, or empty. When
	// set, the binary is built with coverage, and its counters are merged
	// there once every script has run.
	coverDir string

	// scriptCoverRoot holds a folder for each script run, its GOCOVERDIR.
	scriptCoverRoot string

	// toolMu is held while OpenTofu or Terraform runs, and while any curdle
	// command of a variant runs. Scripts run in parallel and share one
	// plugin cache, which neither tool promises is safe for concurrent use.
	toolMu sync.Mutex
)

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
	// command's code inside the test process. That hides what the scripts
	// cover from go test -cover, so a coverage run builds it with coverage
	// of every package, to merge with the unit tests' data.
	curdleBin = filepath.Join(bin, "curdle")
	args := []string{"build", "-o", curdleBin}
	if dir := os.Getenv("CURDLE_E2E_COVERDIR"); dir != "" {
		if coverDir, err = filepath.Abs(dir); err != nil {
			return 0, err
		}
		if err := os.MkdirAll(coverDir, 0o755); err != nil {
			return 0, err
		}
		args = append(args, "-cover", "-coverpkg=github.com/xremming/opencurdle/...")
	}
	build := exec.Command("go", append(args, "../cmd/curdle")...)
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	if err := build.Run(); err != nil {
		return 0, fmt.Errorf("building curdle: %w", err)
	}

	noTool = filepath.Join(bin, "no-tool")
	if err := writeStub(noTool, "Running OpenTofu or Terraform needs a tool variant. Guard the line with [tool], [tofu] or [terraform]."); err != nil {
		return 0, err
	}

	if variants, err = findVariants(bin, os.Getenv("CURDLE_E2E_TOOLS")); err != nil {
		return 0, err
	}

	scriptCoverRoot = filepath.Join(bin, "cover")
	if err := os.Mkdir(scriptCoverRoot, 0o755); err != nil {
		return 0, err
	}

	code := m.Run()
	if coverDir != "" {
		if err := mergeCoverage(scriptCoverRoot, coverDir); err != nil {
			return 0, err
		}
	}
	return code, nil
}

// mergeCoverage merges the coverage data in the folders in root into dir.
//
// Every script writes to a folder of its own because each process of a
// binary built with coverage rewrites its meta-data file, through a temporary
// file named only after the time, without the process ID. On macOS the time
// has microsecond resolution, so two scripts sharing a folder could pick the
// same name, and one of them then warned on stderr, failing the script.
func mergeCoverage(root, dir string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	var inputs []string
	for _, e := range entries {
		in := filepath.Join(root, e.Name())
		files, err := os.ReadDir(in)
		if err != nil {
			return err
		}
		// A script that never ran curdle leaves its folder empty. covdata
		// warns when none of its inputs holds data, as when -run picks no
		// script that runs curdle, so such folders are left out.
		if len(files) > 0 {
			inputs = append(inputs, in)
		}
	}
	if len(inputs) == 0 {
		return nil
	}
	merge := exec.Command("go", "tool", "covdata", "merge", "-i="+strings.Join(inputs, ","), "-o="+dir)
	merge.Stdout, merge.Stderr = os.Stdout, os.Stderr
	if err := merge.Run(); err != nil {
		return fmt.Errorf("merging coverage: %w", err)
	}
	return nil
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
	// variant is the variant the script runs with, or nil outside one.
	variant *variant

	// status is the exit status of the last command that ran a binary.
	status int
}

func TestScripts(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "*.txtar"))
	if err != nil {
		t.Fatal(err)
	}

	// Only the scripts that use a tool run once per variant: running the
	// others again would check nothing new.
	var plain, withTool []string
	for _, file := range files {
		uses, err := usesTool(file)
		if err != nil {
			t.Fatal(err)
		}
		if uses && len(variants) > 0 {
			withTool = append(withTool, file)
		} else {
			plain = append(plain, file)
		}
	}

	var cache string
	if len(variants) > 0 {
		if cache, err = pluginCache(); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(cache, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if len(plain) > 0 {
		testscript.Run(t, params(nil, plain, cache, *update))
	}
	for _, file := range withTool {
		t.Run(scriptName(file), func(t *testing.T) {
			t.Parallel()
			for i, v := range variants {
				// Every variant should produce the same output, and several
				// runs updating one file at once would race.
				p := params(v, []string{file}, cache, *update && i == 0)
				if deadline, ok := t.Deadline(); ok {
					p.Deadline = deadline
				}
				testscript.RunT(variantT{T: t, name: v.name}, p)
			}
		})
	}
}

func scriptName(file string) string {
	return strings.TrimSuffix(filepath.Base(file), ".txtar")
}

// params returns the testscript parameters for running files with v, or
// without a tool when v is nil.
func params(v *variant, files []string, cache string, update bool) testscript.Params {
	return testscript.Params{
		Files:               files,
		UpdateScripts:       update,
		RequireExplicitExec: true,
		RequireUniqueNames:  true,
		Setup: func(env *testscript.Env) error {
			env.Values[stateKey{}] = &state{variant: v}

			// Providers talk to OpenTofu over a Unix socket in TMPDIR, and
			// testscript's TMPDIR inside the work folder is longer than the
			// 104 bytes macOS allows in a socket path, and so is t.TempDir.
			tmp, err := os.MkdirTemp("", "ce")
			if err != nil {
				return err
			}
			env.Defer(func() { _ = os.RemoveAll(tmp) })
			env.Setenv("TMPDIR", tmp)

			// Scripts see neither the developer's curdle configuration nor
			// their OpenTofu settings.
			for _, name := range []string{"CURDLE_DIR", "TF_CLI_CONFIG_FILE", "TF_DATA_DIR", "TF_LOG", "TF_WORKSPACE"} {
				env.Setenv(name, "")
			}

			// A binary built with coverage warns on stderr when GOCOVERDIR is
			// not set, which scripts would see. Scripts run in parallel, so
			// each gets a folder of its own; see mergeCoverage.
			cover, err := os.MkdirTemp(scriptCoverRoot, "")
			if err != nil {
				return err
			}
			env.Setenv("GOCOVERDIR", cover)

			// curdle picks OpenTofu or Terraform from the configuration, and
			// these point it at the variant's binary, or at a stub that
			// explains why it cannot run.
			tofu, terraform := noTool, noTool
			if v != nil {
				tofu, terraform = v.curdleTofu, v.curdleTerraform
			}
			env.Setenv("CURDLE_TOFU", tofu)
			env.Setenv("CURDLE_TERRAFORM", terraform)

			env.Setenv("TF_IN_AUTOMATION", "1")
			// Plain output, so that scripts can match it.
			env.Setenv("TF_CLI_ARGS", "-no-color")
			if cache != "" {
				env.Setenv("TF_PLUGIN_CACHE_DIR", cache)
			}
			return nil
		},
		Condition: func(cond string) (bool, error) {
			return v.condition(cond)
		},
		Cmds: map[string]func(ts *testscript.TestScript, neg bool, args []string){
			"curdle": curdleCommand,
			"tf":     tfCommand,
			"status": statusCommand,
		},
	}
}

// variantT names the subtest of a script after the variant, because the
// script's own subtest is already its parent: "minimal/tofu-1.13.11".
type variantT struct {
	*testing.T
	name string
}

func (t variantT) Run(_ string, f func(testscript.T)) {
	t.T.Run(t.name, func(t *testing.T) { f(plainT{t}) })
}

func (variantT) Verbose() bool { return testing.Verbose() }

// plainT adapts a testing.T to testscript.T.
type plainT struct {
	*testing.T
}

func (t plainT) Run(name string, f func(testscript.T)) {
	t.T.Run(name, func(t *testing.T) { f(plainT{t}) })
}

func (plainT) Verbose() bool { return testing.Verbose() }

// curdleCommand runs the built binary. It must exit with status 0, or with
// any other status when negated; "status" checks the exact value.
func curdleCommand(ts *testscript.TestScript, neg bool, args []string) {
	if slices.Contains(args, "apply") {
		ts.Fatalf("the end-to-end tests do not run apply")
	}
	// Every curdle command in a variant holds the lock, not only those known
	// to run the tool, so that a new command that runs it, as providers lock
	// and force-unlock do, cannot be missed. The others are quick.
	if ts.Value(stateKey{}).(*state).variant != nil {
		toolMu.Lock()
		defer toolMu.Unlock()
	}

	// The binary is run by its path, so that scripts can change PATH to
	// control which tools curdle finds.
	run(ts, neg, "curdle", curdleBin, args)
}

// tfCommand runs the variant's OpenTofu or Terraform through its wrapper.
// Lines that use it must be guarded by a tool condition, such as [tool].
func tfCommand(ts *testscript.TestScript, neg bool, args []string) {
	v := ts.Value(stateKey{}).(*state).variant
	if v == nil {
		ts.Fatalf("tf needs a tool variant; guard the line with [tool], [tofu] or [terraform]")
	}
	toolMu.Lock()
	defer toolMu.Unlock()
	run(ts, neg, v.tool, v.wrapper, args)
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

// statusCommand checks the exit status of the last curdle or tf command.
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
