package main

import (
	"context"
	"errors"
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

// options holds the parsed arguments of a command.
type options struct {
	dir         string
	diagnostics string
	withDeps    bool
	autoApprove bool
	check       bool
	json        bool
	filters     []string

	// summary is the format of plan's summary, and failOnDestroy makes plan
	// fail when a stack would destroy or replace a resource.
	// detailedExitcode makes it exit with 2 when a plan has changes.
	summary                         string
	failOnDestroy, detailedExitcode bool

	// These are init's flags of the same names, with noBackend for
	// --backend=false.
	noBackend, upgrade, reconfigure, migrateState, forceCopy bool
	lockfile                                                 string

	// platforms are providers lock's --platform flags.
	platforms []string

	// lockTimeout is plan's and apply's --lock-timeout, and force is
	// force-unlock's --force.
	lockTimeout string
	force       bool

	stdin          io.Reader
	stdout, stderr io.Writer
}

// diagnosticWriter returns a writer for diagnostics in the format chosen
// with --diagnostics. files provides the source for the text format.
func (opts *options) diagnosticWriter(files func() map[string]*hcl.File) *diagnosticWriter {
	return &diagnosticWriter{format: opts.diagnostics, stdout: opts.stdout, stderr: opts.stderr, files: files}
}

// load loads the configuration and prints its diagnostics. It returns nil
// when the configuration has errors. The returned function prints later
// diagnostics with the configuration's source.
func load(opts *options) (*config.Config, func(hcl.Diagnostics)) {
	cfg, _, printDiags := loadWithSource(opts)
	return cfg, printDiags
}

// loadWithSource is load that also returns the loader, whose files hold the
// configuration's source.
func loadWithSource(opts *options) (*config.Config, *config.Loader, func(hcl.Diagnostics)) {
	loader := config.NewLoader()
	writer := opts.diagnosticWriter(loader.Files)
	printDiags := func(diags hcl.Diagnostics) {
		if err := writer.write(diags); err != nil {
			fmt.Fprintf(opts.stderr, "Failed to write diagnostics: %s.\n", err)
		}
	}

	dir, diags := configDir(loader, opts.dir)
	if diags.HasErrors() {
		printDiags(diags)
		return nil, loader, printDiags
	}
	cfg, loadDiags := loader.LoadDir(dir)
	diags = append(diags, loadDiags...)
	printDiags(diags)
	if diags.HasErrors() {
		return nil, loader, printDiags
	}

	return cfg, loader, printDiags
}

// configDir returns the configuration folder: the --dir flag, then the
// CURDLE_DIR environment variable, then the result of searching upwards
// from the working directory. A found folder is relative to the working
// directory, so that file names in diagnostics stay short.
func configDir(loader *config.Loader, flag string) (string, hcl.Diagnostics) {
	if flag != "" {
		return flag, nil
	}
	if env := os.Getenv("CURDLE_DIR"); env != "" {
		return env, nil
	}

	found, diags := loader.FindDir(".")
	if diags.HasErrors() {
		return "", diags
	}
	if wd, err := os.Getwd(); err == nil {
		if rel, err := filepath.Rel(wd, found); err == nil {
			return rel, diags
		}
	}

	return found, diags
}

// loadAndRender loads the configuration in dir and renders its files. It
// returns a nil configuration after printing the reason when either fails.
func loadAndRender(opts *options) (*config.Config, []render.File) {
	cfg, _ := load(opts)
	if cfg == nil {
		return nil, nil
	}

	files, ok := renderFiles(opts, cfg)
	if !ok {
		return nil, nil
	}

	return cfg, files
}

// renderFiles renders the files of every instance. When that fails, it
// reports the reason as a diagnostic, so that it reaches tools in the format
// they read, and returns false. Loading the configuration reports every
// mistake in it, so a failure here is a bug.
func renderFiles(opts *options, cfg *config.Config) ([]render.File, bool) {
	files, err := render.Render(cfg)
	if err != nil {
		_ = opts.diagnosticWriter(nil).write(hcl.Diagnostics{{
			Severity: hcl.DiagError,
			Summary:  "Failed to generate the stacks",
			Detail:   capitalize(err.Error()) + ".\n\nThis is a bug in OpenCurdle. Please report it.",
		}})
		return nil, false
	}

	return files, true
}

func generate(opts *options) int {
	stdout, stderr := opts.stdout, opts.stderr
	cfg, files := loadAndRender(opts)
	if cfg == nil {
		return 1
	}

	changed, ok := writeStacks(opts, cfg, files, stdout)
	if !ok {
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
		fmt.Fprintf(stderr, "Warning: %s\n", orphanMessage(cfg, orphan))
	}

	fmt.Fprintf(stdout, "Generated %s into %s; %d of %s changed.\n",
		plural(len(cfg.Instances), "stack instance"), displayPath(cfg.StacksDir),
		len(changed), plural(len(files), "file"))

	return 0
}

// writeStacks writes the generated files and prints the ones that changed to
// log. When they cannot be written, it prints why and returns false.
func writeStacks(opts *options, cfg *config.Config, files []render.File, log io.Writer) ([]string, bool) {
	changed, err := render.Write(cfg.StacksDir, files)
	for _, p := range changed {
		fmt.Fprintf(log, "Wrote %s.\n", stackPath(cfg, p))
	}

	var notGenerated *render.NotGeneratedError
	switch {
	case errors.As(err, &notGenerated):
		for _, p := range notGenerated.Paths {
			fmt.Fprintf(opts.stderr, "%s was not generated by OpenCurdle.\n", stackPath(cfg, p))
		}
		fmt.Fprintln(opts.stderr, "OpenCurdle only replaces files it generated, so no stack was written. "+
			"Rename or remove the files above and run the command again. "+
			"Hand-written configuration can stay in the stack folder under another name, such as main.tf.json.")
		return nil, false
	case err != nil:
		fmt.Fprintf(opts.stderr, "Failed to write the stacks: %s.\n", err)
		return nil, false
	}

	return changed, true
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

	notGenerated := 0
	for _, change := range changes {
		path := stackPath(cfg, change.File.Path)
		if change.NotGenerated {
			// A diff against a file that OpenCurdle would not replace says
			// nothing useful.
			fmt.Fprintf(stdout, "%s was not generated by OpenCurdle.\n", path)
			notGenerated++
			continue
		}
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
		fmt.Fprintln(stdout, orphanMessage(cfg, orphan))
	}

	var problems []string
	if outOfDate := len(changes) - notGenerated; outOfDate > 0 {
		problems = append(problems, fmt.Sprintf("%s out of date", plural(outOfDate, "generated file")))
	}
	if notGenerated > 0 {
		problems = append(problems, fmt.Sprintf("%s not generated by OpenCurdle", plural(notGenerated, "file")))
	}
	if len(orphans) > 0 {
		problems = append(problems, fmt.Sprintf("%s without a stack instance", plural(len(orphans), "folder")))
	}
	advice := `Run "curdle generate" to update the files`
	if notGenerated > 0 {
		advice = `Rename or remove the files that OpenCurdle did not generate, run "curdle generate" to update the files`
	}
	fmt.Fprintf(stderr, "Found %s. %s, and remove leftover folders once their state is destroyed or moved.\n",
		joinWords(problems), advice)

	return 1
}

// orphanMessage describes a leftover folder. When stack folders sit inside
// it, deleting the whole folder would delete them too, so the message says to
// remove only the old stack's files.
func orphanMessage(cfg *config.Config, orphan render.Orphan) string {
	msg := fmt.Sprintf("%s was generated by OpenCurdle but matches no stack instance.", stackPath(cfg, orphan.Dir))
	if len(orphan.Stacks) == 0 {
		return msg
	}

	// A leftover stacks folder itself holds every stack folder, which would
	// be too many to list.
	const maxListed = 3
	var holds string
	switch n := len(orphan.Stacks); {
	case n == 1:
		holds = "the stack folder " + stackPath(cfg, orphan.Stacks[0])
	case n <= maxListed:
		stacks := make([]string, n)
		for i, s := range orphan.Stacks {
			stacks[i] = stackPath(cfg, s)
		}
		holds = "the stack folders " + joinWords(stacks)
	default:
		holds = fmt.Sprintf("%d stack folders, such as %s", n, stackPath(cfg, orphan.Stacks[0]))
	}

	return fmt.Sprintf("%s It holds %s, so remove only the old stack's files from it, not the whole folder.", msg, holds)
}

// loadGraph loads the configuration, builds its graph and selects the
// instances matching the filters. It returns a nil graph after printing the
// reason when any step fails.
func loadGraph(opts *options) (*config.Config, *graph.Graph, []string) {
	cfg, _ := load(opts)
	if cfg == nil {
		return nil, nil, nil
	}

	g, err := graph.Build(cfg)
	if err != nil {
		fmt.Fprintf(opts.stderr, "Failed to order the stack instances: %s.\n", err)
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
	cfg, g, selected := loadGraph(opts)
	if g == nil {
		return 1
	}

	if opts.json {
		if err := writeJSON(opts.stdout, graphToJSON(cfg, g, selected, matchedIDs(g, opts.filters))); err != nil {
			fmt.Fprintf(opts.stderr, "Failed to write the graph: %s.\n", err)
			return 1
		}
		return 0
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
	cfg, g, selected := loadGraph(opts)
	if g == nil {
		return 1
	}

	if opts.json {
		if err := writeJSON(opts.stdout, listJSON(cfg, g, selected, matchedIDs(g, opts.filters))); err != nil {
			fmt.Fprintf(opts.stderr, "Failed to write the stack instances: %s.\n", err)
			return 1
		}
		return 0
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

		files, ok := renderFiles(opts, cfg)
		if !ok {
			return 1
		}

		// A JSON or Markdown summary is the product of the command, so it has
		// stdout to itself and the log of the run goes to stderr.
		log := opts.stdout
		machineSummary := action == runner.Plan && opts.summary != "" && opts.summary != "text"
		if machineSummary {
			log = opts.stderr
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

		if _, ok := writeStacks(opts, cfg, files, log); !ok {
			return 1
		}

		return runInstances(opts, cfg, action, instances, log, runner.Options{})
	}
}

// forceUnlock releases a state lock of one stack instance. The stack's files
// are left as they are: the lock belongs to the backend of the stack's last
// run, and generating a changed backend would make init refuse to go on.
func forceUnlock(opts *options) int {
	cfg, _ := load(opts)
	if cfg == nil {
		return 1
	}

	inst := findInstance(cfg, opts.filters[0], opts.stderr)
	if inst == nil {
		return 1
	}
	if _, err := os.Stat(filepath.Join(cfg.StacksDir, filepath.FromSlash(inst.Dir))); err != nil {
		fmt.Fprintf(opts.stderr, "The folder of %s, %s, does not exist, so no run can have locked its state. Run \"curdle generate\" to create it.\n",
			inst.ID, stackPath(cfg, inst.Dir))
		return 1
	}

	return runInstances(opts, cfg, runner.ForceUnlock, []*config.Instance{inst}, opts.stdout, runner.Options{
		LockID: opts.filters[1],
		Force:  opts.force,
	})
}

// findInstance returns the instance with the given ID, or prints that there
// is none and returns nil.
func findInstance(cfg *config.Config, id string, stderr io.Writer) *config.Instance {
	idx := slices.IndexFunc(cfg.Instances, func(inst *config.Instance) bool { return inst.ID == id })
	if idx < 0 {
		fmt.Fprintf(stderr, "No stack instance %q exists. Run \"curdle list\" to see the stack instances.\n", id)
		return nil
	}

	return cfg.Instances[idx]
}

// runInstances runs OpenTofu for the instances, writing the log of the run to
// log, and returns the exit status. ropts holds the runner options that the
// command's flags do not set.
func runInstances(opts *options, cfg *config.Config, action runner.Action, instances []*config.Instance, log io.Writer, ropts runner.Options) int {
	executable := os.Getenv("CURDLE_TOFU")
	if cfg.Tool.Name == config.ToolTerraform {
		executable = os.Getenv("CURDLE_TERRAFORM")
	}

	// Signals are handled by the runner, which stops between steps and
	// forwards them to OpenTofu where needed, instead of OpenCurdle exiting
	// while OpenTofu holds state locks.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigs)

	// Platforms given on the command line replace the configured ones.
	platforms := cfg.Tool.LockPlatforms
	if len(opts.platforms) > 0 {
		platforms = opts.platforms
	}

	ropts.Signals = sigs
	// Ctrl-C in a terminal reaches OpenTofu itself, and passing it on as
	// well would interrupt OpenTofu twice, which stops it without releasing
	// state locks. Any other interrupt was sent to OpenCurdle alone.
	ropts.ForwardInterrupt = !inForeground()
	ropts.Executable = executable
	ropts.AutoApprove = opts.autoApprove
	ropts.NoBackend = opts.noBackend
	ropts.Upgrade = opts.upgrade
	ropts.Reconfigure = opts.reconfigure
	ropts.MigrateState = opts.migrateState
	ropts.ForceCopy = opts.forceCopy
	ropts.Lockfile = opts.lockfile
	ropts.Platforms = platforms
	ropts.LockTimeout = opts.lockTimeout
	ropts.Environ = os.Environ()
	ropts.Stdin = opts.stdin
	ropts.Stdout = log
	ropts.Stderr = opts.stderr
	ropts.Display = displayPath
	ropts.PlanText = opts.summary == "markdown"
	results, err := runner.Run(context.Background(), cfg, instances, action, ropts)
	if results != nil {
		if err := writePlanSummary(opts, cfg, results); err != nil {
			fmt.Fprintf(opts.stderr, "Failed to write the plan summary: %s.\n", err)
			return 1
		}
	}
	if err != nil {
		fmt.Fprintf(opts.stderr, "\nThe run failed: %s.\n", err)
		return 1
	}
	if opts.failOnDestroy && failsOnDestroy(results) {
		fmt.Fprintf(opts.stderr, "\nFailing because a plan destroys or replaces resources and --fail-on-destroy is set.\n")
		return 1
	}

	if results == nil {
		fmt.Fprintf(log, "\nRan \"%s\" for %s.\n", action, plural(len(instances), "stack instance"))
	}
	// As with "tofu plan -detailed-exitcode", 2 means that the run
	// succeeded and something would change.
	if opts.detailedExitcode && slices.ContainsFunc(results, func(r *runner.PlanResult) bool { return r.Changes.Any() }) {
		return 2
	}

	return 0
}

func inspect(opts *options) int {
	cfg, _ := load(opts)
	if cfg == nil {
		return 1
	}

	if err := writeJSON(opts.stdout, inspectConfig(cfg)); err != nil {
		fmt.Fprintf(opts.stderr, "Failed to write the configuration: %s.\n", err)
		return 1
	}

	return 0
}

// writePlanSummary writes the summary of a plan run in the format chosen
// with --summary.
func writePlanSummary(opts *options, cfg *config.Config, results []*runner.PlanResult) error {
	switch opts.summary {
	case "json":
		return writeJSON(opts.stdout, planSummary(cfg, results))
	case "markdown":
		writePlanMarkdown(opts.stdout, results, cfg.Tool)
	default:
		writePlanText(opts.stdout, results, cfg.Tool)
	}

	return nil
}

// stackPath turns a path relative to the stacks folder into one for display.
func stackPath(cfg *config.Config, rel string) string {
	return displayPath(filepath.Join(cfg.StacksDir, filepath.FromSlash(rel)))
}

// displayPath shortens an absolute path to one relative to the working
// directory when it is inside it, or inside the same repository, which keeps
// CI logs readable. Other paths stay absolute, since a long chain of parent
// folders would be harder to read.
func displayPath(path string) string {
	wd, err := os.Getwd()
	if err != nil {
		return path
	}
	rel, err := filepath.Rel(wd, path)
	if err != nil {
		return path
	}
	if !isOutside(rel) {
		return rel
	}
	if root := repositoryRoot(wd); root != "" {
		if inRepo, err := filepath.Rel(root, path); err == nil && !isOutside(inRepo) {
			return rel
		}
	}

	return path
}

func isOutside(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// repositoryRoot returns the first folder from dir upwards with a .git entry,
// or an empty string outside a repository.
func repositoryRoot(dir string) string {
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func plural(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}

	return fmt.Sprintf("%d %ss", n, noun)
}

func capitalize(s string) string {
	if s == "" {
		return s
	}

	return strings.ToUpper(s[:1]) + s[1:]
}
