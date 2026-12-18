package main

import (
	"context"
	"encoding/csv"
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

// cli holds what every command shares: the configuration folder, the format
// of diagnostics and the standard streams.
type cli struct {
	// dir is the --dir flag.
	dir string

	// diagnostics is the format of the --diagnostics flag. Only validate and
	// fmt have it; the other commands keep the text format.
	diagnostics string

	stdin          io.Reader
	stdout, stderr io.Writer
}

// selection holds the filters of a command that selects stack instances.
type selection struct {
	// filters are the arguments, followed by an excluding filter for every
	// --exclude.
	filters  []string
	excludes excludeFlag
	withDeps bool
}

// excludeFlag is the value of --exclude: filters separated by commas, which
// accumulate when the flag is repeated. Unlike pflag's string slice, it keeps
// empty filters, as from a quoted shell variable that is not set or from a
// trailing comma, so that they are reported rather than silently dropped.
type excludeFlag []string

func (f *excludeFlag) Set(value string) error {
	if value == "" {
		*f = append(*f, "")
		return nil
	}
	filters, err := csv.NewReader(strings.NewReader(value)).Read()
	if err != nil {
		return err
	}
	*f = append(*f, filters...)

	return nil
}

// Type contains "Slice" so that completion offers the flag again after it
// was given, as for pflag's slices.
func (f *excludeFlag) Type() string {
	return "stringSlice"
}

// String is empty without filters, so that the help shows no default.
func (f *excludeFlag) String() string {
	if len(*f) == 0 {
		return ""
	}

	return "[" + strings.Join(*f, ",") + "]"
}

// set sets the filters from the arguments and --exclude.
func (s *selection) set(args []string) error {
	s.filters = slices.Clone(args)
	// An --exclude value is the same filter as one starting with "!", for
	// shells where "!" needs quoting.
	for _, e := range s.excludes {
		if e == "" {
			return errors.New(`--exclude takes a filter, such as "prod/", "/api" or "prod/api", but got an empty one`)
		}
		if strings.HasPrefix(e, "!") {
			return fmt.Errorf("--exclude takes a filter without \"!\", such as %q, but got %q", strings.TrimLeft(e, "!"), e)
		}
		s.filters = append(s.filters, "!"+e)
	}

	return nil
}

// planOptions holds the flags of plan that do not reach the tool.
type planOptions struct {
	// summary is the format of the summary, and failOnDestroy makes plan
	// fail when a stack would destroy or replace a resource.
	// detailedExitcode makes it exit with 2 when a plan has changes.
	summary                         string
	failOnDestroy, detailedExitcode bool
}

// diagnosticWriter returns a writer for diagnostics in the format chosen
// with --diagnostics. files provides the source for the text format.
func (c *cli) diagnosticWriter(files func() map[string]*hcl.File) *diagnosticWriter {
	return &diagnosticWriter{format: c.diagnostics, stdout: c.stdout, stderr: c.stderr, files: files}
}

// load loads the configuration and prints its diagnostics. It returns nil
// when the configuration has errors. The returned function prints later
// diagnostics with the configuration's source.
func load(c *cli) (*config.Config, func(hcl.Diagnostics)) {
	cfg, _, printDiags := loadWithSource(c)
	return cfg, printDiags
}

// loadWithSource is load that also returns the loader, whose files hold the
// configuration's source.
func loadWithSource(c *cli) (*config.Config, *config.Loader, func(hcl.Diagnostics)) {
	loader := config.NewLoader()
	writer := c.diagnosticWriter(loader.Files)
	printDiags := func(diags hcl.Diagnostics) {
		if err := writer.write(diags); err != nil {
			fmt.Fprintf(c.stderr, "Failed to write diagnostics: %s.\n", err)
		}
	}

	dir, diags := configDir(loader, c.dir)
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
func loadAndRender(c *cli) (*config.Config, []render.File) {
	cfg, _ := load(c)
	if cfg == nil {
		return nil, nil
	}

	files, ok := renderFiles(c, cfg)
	if !ok {
		return nil, nil
	}

	return cfg, files
}

// renderFiles renders the files of every instance. When that fails, it
// reports the reason as a diagnostic, so that it reaches tools in the format
// they read, and returns false. Loading the configuration reports every
// mistake in it, so a failure here is a bug.
func renderFiles(c *cli, cfg *config.Config) ([]render.File, bool) {
	files, err := render.Render(cfg)
	if err != nil {
		_ = c.diagnosticWriter(nil).write(hcl.Diagnostics{{
			Severity: hcl.DiagError,
			Summary:  "Failed to generate the stacks",
			Detail:   capitalize(err.Error()) + ".\n\nThis is a bug in OpenCurdle. Please report it.",
		}})
		return nil, false
	}

	return files, true
}

func generate(c *cli) int {
	stdout, stderr := c.stdout, c.stderr
	cfg, files := loadAndRender(c)
	if cfg == nil {
		return 1
	}

	changed, ok := writeStacks(c, cfg, files, stdout)
	if !ok {
		return 1
	}

	// Leftover folders are only reported: deleting them is not safe to do
	// implicitly, because their state may still hold resources.
	orphans, misnamed, err := render.Orphans(cfg.StacksDir, files)
	if err != nil {
		fmt.Fprintf(stderr, "Failed to look for leftover stack folders: %s.\n", err)
		return 1
	}
	for _, orphan := range orphans {
		fmt.Fprintf(stderr, "Warning: %s\n", orphanMessage(cfg, orphan))
	}
	for _, m := range misnamed {
		fmt.Fprintf(stderr, "Warning: %s\n", misnamedMessage(cfg, m))
	}

	fmt.Fprintf(stdout, "Generated %s into %s; %d of %s changed.\n",
		plural(len(cfg.Instances), "stack instance"), displayPath(cfg.StacksDir),
		len(changed), plural(len(files), "file"))

	return 0
}

// writeStacks writes the generated files and prints the ones that changed to
// log. When they cannot be written, it prints why and returns false.
func writeStacks(c *cli, cfg *config.Config, files []render.File, log io.Writer) ([]string, bool) {
	changed, err := render.Write(cfg.StacksDir, files)
	for _, p := range changed {
		fmt.Fprintf(log, "Wrote %s.\n", stackPath(cfg, p))
	}

	var notGenerated *render.NotGeneratedError
	switch {
	case errors.As(err, &notGenerated):
		for _, p := range notGenerated.Paths {
			fmt.Fprintf(c.stderr, "%s was not generated by OpenCurdle.\n", stackPath(cfg, p))
		}
		fmt.Fprintln(c.stderr, "OpenCurdle only replaces files it generated, so no stack was written. "+
			"Rename or remove the files above and run the command again. "+
			"Hand-written configuration can stay in the stack folder under another name, such as main.tf.json.")
		return nil, false
	case err != nil:
		fmt.Fprintf(c.stderr, "Failed to write the stacks: %s.\n", err)
		return nil, false
	}

	return changed, true
}

func check(c *cli) int {
	stdout, stderr := c.stdout, c.stderr
	cfg, files := loadAndRender(c)
	if cfg == nil {
		return 1
	}

	changes, err := render.Compare(cfg.StacksDir, files)
	if err != nil {
		fmt.Fprintf(stderr, "Failed to read the stacks: %s.\n", err)
		return 1
	}
	orphans, misnamed, err := render.Orphans(cfg.StacksDir, files)
	if err != nil {
		fmt.Fprintf(stderr, "Failed to look for leftover stack folders: %s.\n", err)
		return 1
	}
	// The files in a misnamed folder are compared like any others, so it
	// fails nothing here, but a checkout where case matters will miss them.
	for _, m := range misnamed {
		fmt.Fprintf(stderr, "Warning: %s\n", misnamedMessage(cfg, m))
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
	// The advice covers only the problems found, so that it never sends
	// the user to fix something that is fine.
	var advice []string
	if notGenerated > 0 {
		advice = append(advice, "rename or remove the files that OpenCurdle did not generate")
	}
	if len(changes) > 0 {
		advice = append(advice, `run "curdle generate" to update the files`)
	}
	// A leftover folder that holds stack folders must not be removed as a
	// whole, which its own message above says too.
	holdsStacks := slices.ContainsFunc(orphans, func(o render.Orphan) bool { return len(o.Stacks) > 0 })
	switch {
	case len(orphans) == 1 && holdsStacks:
		advice = append(advice, "remove the old stack's files from the leftover folder once its state is destroyed or moved")
	case len(orphans) == 1:
		advice = append(advice, "remove the leftover folder once its state is destroyed or moved")
	case holdsStacks:
		advice = append(advice, "remove the leftover folders, or only the old stack's files from those that hold stack folders, once their state is destroyed or moved")
	case len(orphans) > 1:
		advice = append(advice, "remove the leftover folders once their state is destroyed or moved")
	}
	fmt.Fprintf(stderr, "Found %s. %s.\n", joinWords(problems), capitalize(joinWords(advice)))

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

// misnamedMessage describes a stack folder, or a folder that holds stack
// folders, whose name on disk differs from the configured one. A rename that
// changes only case does nothing on file systems that ignore case, so it
// suggests two renames through another name.
func misnamedMessage(cfg *config.Config, m render.Misnamed) string {
	differs := "is spelled differently"
	if strings.EqualFold(m.Dir, m.Want) {
		differs = "differs only in case"
	}
	got, want := stackPath(cfg, m.Dir), stackPath(cfg, m.Want)
	tmp := got + ".rename"

	return fmt.Sprintf("%s is the folder %s under a name that %s. OpenCurdle writes into it, "+
		"but where case matters, such as in a checkout on Linux, %s is missing and %s is a leftover. "+
		"Rename it in two steps, since file systems that ignore case cannot rename it in one: "+
		"git mv %s %s && git mv %s %s",
		got, want, differs, want, got, shellQuote(got), shellQuote(tmp), shellQuote(tmp), shellQuote(want))
}

// shellQuote quotes s for a POSIX shell when it holds characters other than
// those that paths usually consist of, so that a suggested command can be
// pasted as it is.
func shellQuote(s string) string {
	safe := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_./-+@%=,:", r)
	}
	if s != "" && !strings.ContainsFunc(s, func(r rune) bool { return !safe(r) }) {
		return s
	}

	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// loadGraph loads the configuration, builds its graph and selects the
// instances matching the filters. It returns a nil graph after printing the
// reason when any step fails.
func loadGraph(c *cli, sel *selection) (*config.Config, *graph.Graph, []string) {
	cfg, _ := load(c)
	if cfg == nil {
		return nil, nil, nil
	}

	g, err := graph.Build(cfg)
	if err != nil {
		fmt.Fprintf(c.stderr, "Failed to order the stack instances: %s.\n", err)
		return nil, nil, nil
	}

	var filters []graph.Filter
	for _, arg := range sel.filters {
		filter, err := graph.ParseFilter(arg)
		if err != nil {
			fmt.Fprintf(c.stderr, "%s.\n", capitalize(err.Error()))
			return nil, nil, nil
		}
		filters = append(filters, filter)
	}

	selected, err := g.Select(filters, sel.withDeps)
	if err != nil {
		fmt.Fprintf(c.stderr, "%s.\n", capitalize(err.Error()))
		return nil, nil, nil
	}

	return cfg, g, selected
}

func graphCommand(c *cli, sel *selection, jsonOutput bool) int {
	cfg, g, selected := loadGraph(c, sel)
	if g == nil {
		return 1
	}

	if jsonOutput {
		if err := writeJSON(c.stdout, graphToJSON(cfg, g, selected, matchedIDs(g, sel.filters))); err != nil {
			fmt.Fprintf(c.stderr, "Failed to write the graph: %s.\n", err)
			return 1
		}
		return 0
	}

	// Without filters everything is selected, which highlighting would not
	// make any clearer.
	if len(sel.filters) == 0 {
		selected = nil
	}
	if err := g.WriteDOT(c.stdout, selected, matchedIDs(g, sel.filters)); err != nil {
		fmt.Fprintf(c.stderr, "Failed to write the graph: %s.\n", err)
		return 1
	}

	return 0
}

func list(c *cli, sel *selection, jsonOutput bool) int {
	cfg, g, selected := loadGraph(c, sel)
	if g == nil {
		return 1
	}

	if jsonOutput {
		if err := writeJSON(c.stdout, listJSON(cfg, g, selected, matchedIDs(g, sel.filters))); err != nil {
			fmt.Fprintf(c.stderr, "Failed to write the stack instances: %s.\n", err)
			return 1
		}
		return 0
	}

	for _, id := range selected {
		fmt.Fprintln(c.stdout, id)
	}

	return 0
}

// runSelected runs action for the selected instances, with the runner
// options that the command's flags set. plan holds plan's own flags, and is
// zero for every other action.
func runSelected(c *cli, sel *selection, action runner.Action, ropts runner.Options, plan planOptions) int {
	cfg, g, selected := loadGraph(c, sel)
	if g == nil {
		return 1
	}

	files, ok := renderFiles(c, cfg)
	if !ok {
		return 1
	}

	// A JSON or Markdown summary is the product of the command, so it has
	// stdout to itself and the log of the run goes to stderr.
	log := c.stdout
	if plan.summary != "" && plan.summary != "text" {
		log = c.stderr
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

	if _, ok := writeStacks(c, cfg, files, log); !ok {
		return 1
	}

	return runInstances(c, cfg, action, instances, log, ropts, plan)
}

// forceUnlock releases a state lock of one stack instance. The stack's files
// are left as they are: the lock belongs to the backend of the stack's last
// run, and generating a changed backend would make init refuse to go on.
func forceUnlock(c *cli, id string, ropts runner.Options) int {
	cfg, _ := load(c)
	if cfg == nil {
		return 1
	}

	inst := findInstance(cfg, id, c.stderr)
	if inst == nil {
		return 1
	}
	if _, err := os.Stat(filepath.Join(cfg.StacksDir, filepath.FromSlash(inst.Dir))); err != nil {
		fmt.Fprintf(c.stderr, "The folder of %s, %s, does not exist, so no run can have locked its state. Run \"curdle generate\" to create it.\n",
			inst.ID, stackPath(cfg, inst.Dir))
		return 1
	}

	return runInstances(c, cfg, runner.ForceUnlock, []*config.Instance{inst}, c.stdout, ropts, planOptions{})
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
// command's flags set, and plan holds plan's own flags.
func runInstances(c *cli, cfg *config.Config, action runner.Action, instances []*config.Instance, log io.Writer, ropts runner.Options, plan planOptions) int {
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
	if len(ropts.Platforms) == 0 {
		ropts.Platforms = cfg.Tool.LockPlatforms
	}

	ropts.Signals = sigs
	// Ctrl-C in a terminal reaches OpenTofu itself, and passing it on as
	// well would interrupt OpenTofu twice, which stops it without releasing
	// state locks. Any other interrupt was sent to OpenCurdle alone.
	ropts.ForwardInterrupt = !inForeground()
	ropts.Executable = executable
	ropts.Environ = os.Environ()
	ropts.Stdin = c.stdin
	ropts.Stdout = log
	ropts.Stderr = c.stderr
	ropts.Display = displayPath
	ropts.PlanText = plan.summary == "markdown"
	results, err := runner.Run(context.Background(), cfg, instances, action, ropts)
	// A plan has a summary once it has started, even one of no instances at
	// all, so that a script that reads it gets the documented shape. A plan
	// that stopped before it started, such as when a secret cannot be read,
	// has no results and only its error.
	if action == runner.Plan && (results != nil || err == nil) {
		if err := writePlanSummary(c, plan.summary, cfg, results); err != nil {
			fmt.Fprintf(c.stderr, "Failed to write the plan summary: %s.\n", err)
			return 1
		}
	}
	if err != nil {
		if runErr, ok := errors.AsType[*runner.RunError](err); ok {
			writeRunSummary(log, action, runErr.Instances)
		}
		fmt.Fprintf(c.stderr, "\nThe run failed: %s.\n", err)
		return 1
	}
	if plan.failOnDestroy && failsOnDestroy(results) {
		fmt.Fprintf(c.stderr, "\nFailing because a plan destroys or replaces resources and --fail-on-destroy is set.\n")
		return 1
	}

	if action != runner.Plan {
		fmt.Fprintf(log, "\nRan \"%s\" for %s.\n", action, plural(len(instances), "stack instance"))
	}
	// As with "tofu plan -detailed-exitcode", 2 means that the run
	// succeeded and something would change.
	if plan.detailedExitcode && slices.ContainsFunc(results, func(r *runner.PlanResult) bool { return r.Changes.Any() }) {
		return 2
	}

	return 0
}

// writeRunSummary lists how far a run other than a plan got with each
// instance. A run of one instance needs no list, since its error says it.
func writeRunSummary(w io.Writer, action runner.Action, outcomes []runner.InstanceOutcome) {
	if len(outcomes) < 2 {
		return
	}

	width := 0
	for _, o := range outcomes {
		width = max(width, len(o.ID))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\nSummary of \"%s\" for %s:\n\n", action, plural(len(outcomes), "stack instance"))
	for _, o := range outcomes {
		status := "not run"
		switch o.Status {
		case runner.Completed:
			status = "completed"
		case runner.Failed:
			status = "failed: " + strings.TrimPrefix(o.Err.Error(), "stack instance "+o.ID+": ")
		case runner.Stopped:
			status = "stopped before completing"
		}
		fmt.Fprintf(&b, "  %-*s  %s\n", width, o.ID, status)
	}
	_, _ = io.WriteString(w, b.String())
}

func inspect(c *cli) int {
	cfg, _ := load(c)
	if cfg == nil {
		return 1
	}

	if err := writeJSON(c.stdout, inspectConfig(cfg)); err != nil {
		fmt.Fprintf(c.stderr, "Failed to write the configuration: %s.\n", err)
		return 1
	}

	return 0
}

// writePlanSummary writes the summary of a plan run in the format chosen
// with --summary.
func writePlanSummary(c *cli, format string, cfg *config.Config, results []*runner.PlanResult) error {
	switch format {
	case "json":
		return writeJSON(c.stdout, planSummary(cfg, results))
	case "markdown":
		writePlanMarkdown(c.stdout, results, cfg.Tool)
	default:
		writePlanText(c.stdout, results, cfg.Tool)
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
