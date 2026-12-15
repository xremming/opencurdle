// Command opencurdle generates and runs OpenTofu stacks from an HCL
// configuration.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/hashicorp/hcl/v2"
	"github.com/xremming/opencurdle/internal/config"
	"github.com/xremming/opencurdle/internal/graph"
	"github.com/xremming/opencurdle/internal/render"
	"github.com/xremming/opencurdle/internal/runner"
	"github.com/xremming/opencurdle/internal/textdiff"
)

const usage = `Usage: opencurdle <command> [flags] [filters]

Commands:
  generate  Write the OpenTofu files of every stack instance into the stacks
            folder.
  check     Compare the generated files with the stacks folder without
            writing anything, and exit with status 1 if they differ.
  graph     Print the dependencies between stack instances in Graphviz's DOT
            language. With filters, the selected instances are highlighted.
  list      Print the selected stack instances in the order they run.
  init      Run "tofu init" for the selected stack instances.
  plan      Run "tofu init" and "tofu plan" for the selected stack instances.
  apply     Run "tofu init" and "tofu apply" for the selected stack instances.
  inspect   Print the evaluated stack instances as JSON.

Flags:
  -dir DIR        Load the configuration in DIR instead of the current folder.
  -with-deps      Also select every dependency of the selected instances.
  -auto-approve   Apply without asking for approval in every stack (apply
                  only).

Filters select stack instances for graph, list, init, plan and apply: "prod/"
selects every stack in the prod env, "/api" the api stack in every env, and
"prod/api" one instance. Without filters every instance is selected.
Dependencies of the selection are added when their stack sets
include_with_dependents.

Init, plan and apply first update the generated files of the selected
instances. They run OpenTofu from the OPENCURDLE_TOFU environment variable,
or "tofu" from PATH, and stop at the first stack that fails. Secrets are read
before OpenTofu starts; a secret already set in the environment as
TF_VAR_<name>, or as the provider environment variable that uses it, is not
read again.
`

// options holds the parsed arguments of a command.
type options struct {
	dir         string
	withDeps    bool
	autoApprove bool
	filters     []string

	stdin          io.Reader
	stdout, stderr io.Writer
}

type command struct {
	run func(opts *options) int

	// selects is true for commands that take filters and -with-deps.
	selects bool

	// approves is true for commands that take -auto-approve.
	approves bool
}

var commands = map[string]command{
	"generate": {run: generate},
	"check":    {run: check},
	"graph":    {run: graphCommand, selects: true},
	"list":     {run: list, selects: true},
	"init":     {run: runAction(runner.Init), selects: true},
	"plan":     {run: runAction(runner.Plan), selects: true},
	"apply":    {run: runAction(runner.Apply), selects: true, approves: true},
	"inspect":  {run: inspect},
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}

	switch args[0] {
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	}

	cmd, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(stderr, "Unknown command %q.\n\n%s", args[0], usage)
		return 2
	}

	opts := &options{stdin: os.Stdin, stdout: stdout, stderr: stderr}
	err := parseArgs(args[0], args[1:], cmd, opts)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(stdout, usage)
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "%s.\n\n%s", capitalize(err.Error()), usage)
		return 2
	}

	return cmd.run(opts)
}

// parseArgs parses flags and filters. Unlike the flag package on its own, it
// accepts flags after filters, as in "opencurdle list prod/ -with-deps".
func parseArgs(name string, args []string, cmd command, opts *options) error {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&opts.dir, "dir", ".", "")
	if cmd.selects {
		flags.BoolVar(&opts.withDeps, "with-deps", false, "")
	}
	if cmd.approves {
		flags.BoolVar(&opts.autoApprove, "auto-approve", false, "")
	}

	// Everything after "--" is a filter, even when it looks like a flag.
	var rest []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, rest = args[:i], args[i+1:]
	}

	for {
		if err := flags.Parse(args); err != nil {
			return err
		}
		if flags.NArg() == 0 {
			break
		}
		opts.filters = append(opts.filters, flags.Arg(0))
		args = flags.Args()[1:]
	}
	opts.filters = append(opts.filters, rest...)

	if !cmd.selects && len(opts.filters) > 0 {
		return fmt.Errorf("%s takes no filters, but got %q", name, opts.filters)
	}

	return nil
}

func capitalize(s string) string {
	if s == "" {
		return s
	}

	return strings.ToUpper(s[:1]) + s[1:]
}

// load loads the configuration and prints its diagnostics. It returns nil
// when the configuration has errors. The returned function prints later
// diagnostics with the configuration's source.
func load(opts *options) (*config.Config, func(hcl.Diagnostics)) {
	loader := config.NewLoader()
	printDiags := func(diags hcl.Diagnostics) {
		if len(diags) == 0 {
			return
		}
		writer := hcl.NewDiagnosticTextWriter(opts.stderr, loader.Files(), 100, false)
		if err := writer.WriteDiagnostics(diags); err != nil {
			fmt.Fprintf(opts.stderr, "Failed to write diagnostics: %s.\n", err)
		}
	}

	cfg, diags := loader.LoadDir(opts.dir)
	printDiags(diags)
	if diags.HasErrors() {
		return nil, printDiags
	}

	return cfg, printDiags
}

// loadAndRender loads the configuration in dir and renders its files. It
// returns a nil configuration after printing the reason when either fails.
func loadAndRender(opts *options) (*config.Config, []render.File) {
	cfg, _ := load(opts)
	if cfg == nil {
		return nil, nil
	}

	files, err := render.Render(cfg)
	if err != nil {
		fmt.Fprintf(opts.stderr, "Failed to generate the stacks:\n%s\n", err)
		return nil, nil
	}

	return cfg, files
}

func generate(opts *options) int {
	stdout, stderr := opts.stdout, opts.stderr
	cfg, files := loadAndRender(opts)
	if cfg == nil {
		return 1
	}

	changed, err := render.Write(cfg.StacksDir, files)
	for _, path := range changed {
		fmt.Fprintf(stdout, "Wrote %s.\n", stackPath(cfg, path))
	}
	if err != nil {
		fmt.Fprintf(stderr, "Failed to write the stacks: %s.\n", err)
		return 1
	}

	// Leftover folders are only reported: deleting them is not safe to do
	// implicitly, because their state may still hold resources.
	orphans, err := render.Orphans(cfg.StacksDir, files)
	if err != nil {
		fmt.Fprintf(stderr, "Failed to look for leftover stack folders: %s.\n", err)
		return 1
	}
	for _, orphan := range orphans {
		fmt.Fprintf(stderr, "Warning: %s was generated by opencurdle but matches no stack instance.\n", stackPath(cfg, orphan))
	}

	fmt.Fprintf(stdout, "Generated %s into %s; %d of %s changed.\n",
		plural(len(cfg.Instances), "stack instance"), displayPath(cfg.StacksDir),
		len(changed), plural(len(files), "file"))

	return 0
}

func check(opts *options) int {
	stdout, stderr := opts.stdout, opts.stderr
	cfg, files := loadAndRender(opts)
	if cfg == nil {
		return 1
	}

	changes, err := render.Compare(cfg.StacksDir, files)
	if err != nil {
		fmt.Fprintf(stderr, "Failed to read the stacks: %s.\n", err)
		return 1
	}
	orphans, err := render.Orphans(cfg.StacksDir, files)
	if err != nil {
		fmt.Fprintf(stderr, "Failed to look for leftover stack folders: %s.\n", err)
		return 1
	}

	if len(changes) == 0 && len(orphans) == 0 {
		fmt.Fprintf(stdout, "All %s in %s are up to date.\n", plural(len(files), "generated file"), displayPath(cfg.StacksDir))
		return 0
	}

	for _, change := range changes {
		path := stackPath(cfg, change.File.Path)
		oldName := path
		if change.Old == nil {
			fmt.Fprintf(stdout, "%s is missing.\n", path)
			oldName = "/dev/null"
		} else {
			fmt.Fprintf(stdout, "%s is out of date.\n", path)
		}
		fmt.Fprint(stdout, textdiff.Unified(oldName, path+" (generated)", string(change.Old), string(change.File.Content)))
		fmt.Fprintln(stdout)
	}
	for _, orphan := range orphans {
		fmt.Fprintf(stdout, "%s was generated by opencurdle but matches no stack instance.\n", stackPath(cfg, orphan))
	}

	var problems []string
	if len(changes) > 0 {
		problems = append(problems, fmt.Sprintf("%s out of date", plural(len(changes), "generated file")))
	}
	if len(orphans) > 0 {
		problems = append(problems, fmt.Sprintf("%s without a stack instance", plural(len(orphans), "folder")))
	}
	fmt.Fprintf(stderr, "Found %s. Run \"opencurdle generate\" to update the files, and remove leftover folders once their state is destroyed or moved.\n",
		strings.Join(problems, " and "))

	return 1
}

// loadGraph loads the configuration, builds its graph and selects the
// instances matching the filters. It returns a nil graph after printing the
// reason when any step fails.
func loadGraph(opts *options) (*config.Config, *graph.Graph, []string) {
	cfg, printDiags := load(opts)
	if cfg == nil {
		return nil, nil, nil
	}

	g, diags := graph.Build(cfg)
	printDiags(diags)
	if diags.HasErrors() {
		return nil, nil, nil
	}

	var filters []graph.Filter
	for _, arg := range opts.filters {
		filter, err := graph.ParseFilter(arg)
		if err != nil {
			fmt.Fprintf(opts.stderr, "%s.\n", capitalize(err.Error()))
			return nil, nil, nil
		}
		filters = append(filters, filter)
	}

	selected, err := g.Select(filters, opts.withDeps)
	if err != nil {
		fmt.Fprintf(opts.stderr, "%s.\n", capitalize(err.Error()))
		return nil, nil, nil
	}

	return cfg, g, selected
}

func graphCommand(opts *options) int {
	_, g, selected := loadGraph(opts)
	if g == nil {
		return 1
	}

	// Without filters everything is selected, which highlighting would not
	// make any clearer.
	if len(opts.filters) == 0 {
		selected = nil
	}
	if err := g.WriteDOT(opts.stdout, selected); err != nil {
		fmt.Fprintf(opts.stderr, "Failed to write the graph: %s.\n", err)
		return 1
	}

	return 0
}

func list(opts *options) int {
	_, g, selected := loadGraph(opts)
	if g == nil {
		return 1
	}

	for _, id := range selected {
		fmt.Fprintln(opts.stdout, id)
	}

	return 0
}

// runAction returns a command that runs OpenTofu for the selected instances.
func runAction(action runner.Action) func(opts *options) int {
	return func(opts *options) int {
		cfg, g, selected := loadGraph(opts)
		if g == nil {
			return 1
		}

		files, err := render.Render(cfg)
		if err != nil {
			fmt.Fprintf(opts.stderr, "Failed to generate the stacks:\n%s\n", err)
			return 1
		}

		// Only the selected stacks are updated, so that a run never touches
		// the files of stacks it does not run.
		dirs := map[string]bool{}
		instances := make([]*config.Instance, 0, len(selected))
		for _, id := range selected {
			inst := g.Instance(id)
			dirs[inst.Dir] = true
			instances = append(instances, inst)
		}
		files = slices.DeleteFunc(files, func(f render.File) bool { return !dirs[path.Dir(f.Path)] })

		changed, err := render.Write(cfg.StacksDir, files)
		for _, p := range changed {
			fmt.Fprintf(opts.stdout, "Wrote %s.\n", stackPath(cfg, p))
		}
		if err != nil {
			fmt.Fprintf(opts.stderr, "Failed to write the stacks: %s.\n", err)
			return 1
		}

		tofu := os.Getenv("OPENCURDLE_TOFU")
		if tofu == "" {
			tofu = "tofu"
		}

		// Signals are handled by the runner, which stops between steps and
		// forwards them to OpenTofu where needed, instead of opencurdle exiting
		// while OpenTofu holds state locks.
		sigs := make(chan os.Signal, 1)
		signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
		defer signal.Stop(sigs)

		err = runner.Run(context.Background(), cfg, instances, action, runner.Options{
			Signals:     sigs,
			Tofu:        tofu,
			AutoApprove: opts.autoApprove,
			Environ:     os.Environ(),
			Stdin:       opts.stdin,
			Stdout:      opts.stdout,
			Stderr:      opts.stderr,
			Display:     displayPath,
		})
		if err != nil {
			fmt.Fprintf(opts.stderr, "\nThe run failed: %s.\n", err)
			return 1
		}

		fmt.Fprintf(opts.stdout, "\nRan \"%s\" for %s.\n", action, plural(len(instances), "stack instance"))

		return 0
	}
}

func inspect(opts *options) int {
	cfg, _ := load(opts)
	if cfg == nil {
		return 1
	}

	encoder := json.NewEncoder(opts.stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(inspectConfig(cfg)); err != nil {
		fmt.Fprintf(opts.stderr, "Failed to write the configuration: %s.\n", err)
		return 1
	}

	return 0
}

// stackPath turns a path relative to the stacks folder into one for display.
func stackPath(cfg *config.Config, rel string) string {
	return displayPath(filepath.Join(cfg.StacksDir, filepath.FromSlash(rel)))
}

// displayPath shortens an absolute path to one relative to the working
// directory when it is inside it, which keeps CI logs readable.
func displayPath(path string) string {
	wd, err := os.Getwd()
	if err != nil {
		return path
	}
	rel, err := filepath.Rel(wd, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}

	return rel
}

func plural(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}

	return fmt.Sprintf("%d %ss", n, noun)
}
