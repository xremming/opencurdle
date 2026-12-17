// Command curdle generates and runs OpenTofu stacks from an HCL
// configuration.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/xremming/opencurdle/internal/config"
	"github.com/xremming/opencurdle/internal/runner"
)

const rootLong = `OpenCurdle generates OpenTofu root configurations for every stack in every
env from an HCL configuration, and runs OpenTofu for them in dependency order.
A terraform block in the configuration makes it run Terraform instead.

Every generated stack folder is plain configuration that works without
OpenCurdle.

The configuration is the folder named by --dir or CURDLE_DIR. Without
either, OpenCurdle searches upwards from the current folder, up to the
repository root, for a folder with curdle.hcl, or for a .curdle or
.config/curdle.hcl file whose dir argument names the configuration folder.`

const filtersHelp = `
Filters such as "prod/", "/api" or "prod/api" select stack instances, and
'!prod/api' or --exclude prod/api leaves them out. Without filters every
instance is selected. Run "curdle help filters" for details.`

const filtersTopic = `Filters select the stack instances that graph, list, init, plan, apply and
providers lock work on. Without filters, every instance is selected.

  prod/        every stack instance in the prod env
  /api         the api stack in every env it is deployed to
  prod/api     the single instance prod/api
  '!prod/api'  everything except prod/api; "!" works before any of the above

Several filters select the union of what each selects. A filter starting
with "!" excludes what it matches instead, whatever the order of the
filters; with only such filters, every other instance is selected.

Interactive bash and zsh read "!" as history expansion, so quote such a
filter, or give it to --exclude (-x) without the "!": --exclude prod/api is
the same as '!prod/api'. Repeat --exclude, or separate filters with commas.

Dependencies of the selected instances are added when their stack sets
include_with_dependents = true, or all of them, direct or indirect, with
--with-deps. An excluded instance is never selected, not even as a
dependency.

A filter that matches no instance is an error, so that a typo cannot run
more or less than meant, and so is a set of filters that excludes
everything it selects. Everything after "--" is a filter.

Examples:

  curdle plan prod/                  every instance in prod
  curdle plan /api --exclude dev/    the api stack in every env but dev
  curdle apply prod/api --with-deps  prod/api and everything it depends on
  curdle list -x dev/,local/         every instance outside dev and local`

const runHelp = filtersHelp + `

The generated files of the selected instances are updated first. OpenTofu
comes from the CURDLE_TOFU environment variable, or "tofu" from PATH.
With a terraform block, Terraform comes from CURDLE_TERRAFORM, or
"terraform" from PATH. Init and apply stop at the first stack that fails.
Secrets are read before OpenTofu or Terraform starts; a secret already set in
the environment as TF_VAR_<name>, or as the environment variable that uses it,
is not read again.`

// exitError carries the exit status of a command that has already printed
// why it failed.
type exitError struct {
	code int
}

func (e *exitError) Error() string {
	return fmt.Sprintf("exit status %d", e.code)
}

func exitCode(code int) error {
	if code == 0 {
		return nil
	}

	return &exitError{code: code}
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// run executes the command line in args and returns the exit status: 0 on
// success and 1 when a command fails, including for invalid usage. As with
// tofu, 2 is left to "plan --detailed-exitcode", where it means changes, so
// that a CI script never mistakes a usage error for a plan with changes.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	root := newRootCommand(stdin)
	root.SetArgs(args)
	root.SetIn(stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)

	err := root.Execute()
	var exit *exitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit):
		return exit.code
	default:
		fmt.Fprintf(stderr, "%s.\nRun \"curdle --help\" for usage.\n", capitalize(err.Error()))
		return 1
	}
}

func newRootCommand(stdin io.Reader) *cobra.Command {
	var dir string

	root := &cobra.Command{
		Use:   "curdle",
		Short: "Generate and run OpenTofu stacks from an HCL configuration",
		Long:  rootLong,

		Version: buildVersion(),

		// Commands print their own errors in full sentences, and usage is
		// only shown when asked for.
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.SetVersionTemplate("curdle {{.Version}}\n")
	root.PersistentFlags().StringVarP(&dir, "dir", "d", "", "load the configuration in `DIR` instead of searching for it")
	_ = root.MarkPersistentFlagDirname("dir")

	// newOptions builds a command's options from its flags and arguments.
	// Flags a command does not define read as false.
	newOptions := func(cmd *cobra.Command, args []string) *options {
		withDeps, _ := cmd.Flags().GetBool("with-deps")
		autoApprove, _ := cmd.Flags().GetBool("auto-approve")
		check, _ := cmd.Flags().GetBool("check")
		jsonOutput, _ := cmd.Flags().GetBool("json")
		summary, _ := cmd.Flags().GetString("summary")
		failOnDestroy, _ := cmd.Flags().GetBool("fail-on-destroy")
		detailedExitcode, _ := cmd.Flags().GetBool("detailed-exitcode")
		// Only init has --backend, so a command without it keeps the backend.
		backend, err := cmd.Flags().GetBool("backend")
		noBackend := err == nil && !backend
		upgrade, _ := cmd.Flags().GetBool("upgrade")
		reconfigure, _ := cmd.Flags().GetBool("reconfigure")
		migrateState, _ := cmd.Flags().GetBool("migrate-state")
		forceCopy, _ := cmd.Flags().GetBool("force-copy")
		lockfile, _ := cmd.Flags().GetString("lockfile")
		platforms, _ := cmd.Flags().GetStringSlice("platform")
		lockTimeout, _ := cmd.Flags().GetString("lock-timeout")
		force, _ := cmd.Flags().GetBool("force")
		diagnostics, _ := cmd.Flags().GetString("diagnostics")
		// An --exclude value is the same filter as one starting with "!",
		// for shells where "!" needs quoting.
		excludes, _ := cmd.Flags().GetStringSlice("exclude")
		filters := slices.Clone(args)
		for _, e := range excludes {
			filters = append(filters, "!"+e)
		}
		return &options{
			dir:         dir,
			diagnostics: diagnostics,
			withDeps:    withDeps,
			autoApprove: autoApprove,
			check:       check,
			json:        jsonOutput,

			summary:          summary,
			failOnDestroy:    failOnDestroy,
			detailedExitcode: detailedExitcode,
			noBackend:        noBackend,
			upgrade:          upgrade,
			reconfigure:      reconfigure,
			migrateState:     migrateState,
			forceCopy:        forceCopy,
			lockfile:         lockfile,
			platforms:        platforms,
			lockTimeout:      lockTimeout,
			force:            force,
			filters:          filters,
			stdin:            stdin,
			stdout:           cmd.OutOrStdout(),
			stderr:           cmd.ErrOrStderr(),
		}
	}

	plain := func(use, short, long string, run func(*options) int) *cobra.Command {
		return &cobra.Command{
			Use:   use,
			Short: short,
			Long:  long,
			Args:  noArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				return exitCode(run(newOptions(cmd, args)))
			},
		}
	}

	selecting := func(use, short, long string, run func(*options) int) *cobra.Command {
		cmd := plain(use+" [filters]", short, long, run)
		cmd.Args = cobra.ArbitraryArgs
		cmd.ValidArgsFunction = completeFilters(&dir)
		cmd.Flags().Bool("with-deps", false, "also select every dependency of the selected instances")
		cmd.Flags().StringSliceP("exclude", "x", nil, "exclude the instances that `FILTER` matches, as \"!FILTER\" does; repeat it or separate filters with commas")
		_ = cmd.RegisterFlagCompletionFunc("exclude", completeFilters(&dir))
		cmd.RunE = func(cmd *cobra.Command, args []string) error {
			excludes, _ := cmd.Flags().GetStringSlice("exclude")
			for _, e := range excludes {
				if strings.HasPrefix(e, "!") {
					return fmt.Errorf("--exclude takes a filter without \"!\", such as %q, but got %q", strings.TrimLeft(e, "!"), e)
				}
			}
			return exitCode(run(newOptions(cmd, args)))
		}
		return cmd
	}

	apply := selecting("apply",
		`Run "init" and "apply" for the selected stack instances`,
		`Run "init" and "apply" for the selected stack instances, in dependency
order. OpenTofu or Terraform asks for approval in every stack unless
--auto-approve is given.
`+runHelp,
		runAction(runner.Apply))
	apply.Flags().Bool("auto-approve", false, "apply without asking for approval in every stack")
	withLockTimeout(apply)

	format := plain("fmt",
		"Format the configuration files",
		`Rewrite the .hcl files of the configuration in the canonical HCL style, the
style "tofu fmt" uses for .tf files. Files with syntax errors are left alone.
With --check, nothing is written: the files that are not formatted are
printed with a diff, and the exit status is 1 if there are any.`,
		formatCommand)
	format.Flags().Bool("check", false, "report unformatted files instead of rewriting them")
	withDiagnostics(format)

	initCmd := selecting("init",
		`Run "init" for the selected stack instances`,
		`Run "init" for the selected stack instances, in dependency order.

Init never configures providers, so it does not read the secrets of provider
configuration, only those of environment variables, which can carry backend
credentials. With --backend=false it passes -backend=false and reads no
secrets at all, for jobs that only install providers and modules, such as
before tflint or "tofu validate".

After a change to a backend, which reaches every stack that uses it, init
needs --reconfigure to start afresh in the new backend, or --migrate-state
to copy the existing state into it. With --migrate-state, OpenTofu or
Terraform asks in every stack before copying, unless --force-copy is given.
`+runHelp,
		runAction(runner.Init))
	initCmd.Flags().Bool("backend", true, "configure the state backend; --backend=false only installs providers and modules, and reads no secrets")
	initCmd.Flags().Bool("upgrade", false, "upgrade providers and modules within their version constraints, updating .terraform.lock.hcl")
	initCmd.Flags().Bool("reconfigure", false, "configure the backend afresh, ignoring the saved backend configuration and any existing state")
	initCmd.Flags().Bool("migrate-state", false, "copy the existing state into a changed backend, asking in every stack first")
	initCmd.Flags().Bool("force-copy", false, "copy the existing state into a changed backend without asking; implies --migrate-state")
	initCmd.Flags().String("lockfile", "", "set the lock file `MODE`; readonly fails instead of changing .terraform.lock.hcl")
	_ = initCmd.RegisterFlagCompletionFunc("lockfile", cobra.FixedCompletions([]string{"readonly"}, cobra.ShellCompDirectiveNoFileComp))
	initCmd.PreRunE = checkInitFlags

	planCmd := selecting("plan",
		`Run "init" and "plan" for the selected stack instances`,
		`Run "init" and "plan" for the selected stack instances, in dependency
order, and summarize the plans: what each stack changes, which resources are
destroyed or replaced, and which plans may still change. Plans of stacks that
depend on other selected stacks are based on the current state of those
stacks, so they can change once those stacks are applied. Planning goes on
after a stack fails, so that the summary covers every stack.

With --summary json or markdown, the summary is the only output on stdout,
and the output of the run goes to stderr.
`+runHelp,
		runAction(runner.Plan))
	planCmd.Flags().String("summary", "text", "print the summary as `FORMAT`: text, json or markdown (for a pull request comment)")
	_ = planCmd.RegisterFlagCompletionFunc("summary", cobra.FixedCompletions(summaryFormats, cobra.ShellCompDirectiveNoFileComp))
	planCmd.Flags().Bool("fail-on-destroy", false, "exit with status 1 when a plan destroys or replaces a resource")
	planCmd.Flags().Bool("detailed-exitcode", false, "exit with status 2 when every plan succeeded and any of them has changes")
	withLockTimeout(planCmd)
	checkLockTimeout := planCmd.PreRunE
	planCmd.PreRunE = func(cmd *cobra.Command, args []string) error {
		format, _ := cmd.Flags().GetString("summary")
		if !slices.Contains(summaryFormats, format) {
			return fmt.Errorf("--summary must be one of %s, but got %q", strings.Join(summaryFormats, ", "), format)
		}
		return checkLockTimeout(cmd, args)
	}

	explainCmd := plain("explain <instance> [path]",
		"Show where each setting of a stack instance comes from",
		`Print every setting of one stack instance with its value, the layer that set
it and the lower layers it replaced. Settings in blocks such as labels or
variables are listed one per argument, so that a partial override is visible.
A path such as "labels.team" or "variable.region.value" limits the output to
that setting or block. Values from secrets are shown as references, and a
setting whose value the instance does not keep, such as a variable's type, is
shown as written.`,
		explain)
	explainCmd.Args = explainArgs
	explainCmd.Flags().Bool("json", false, "print the settings as JSON")
	explainCmd.ValidArgsFunction = func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return completeFilters(&dir)(cmd, args, toComplete)
	}

	graphCmd := selecting("graph",
		"Print the dependencies between stack instances as DOT",
		"Print the dependencies between stack instances in Graphviz's DOT language.\nWith filters, the selected instances are highlighted. With --json, the graph\nis printed as nodes and edges instead.\n"+filtersHelp,
		graphCommand)
	graphCmd.Flags().Bool("json", false, "print the graph as JSON nodes and edges")

	listCmd := selecting("list",
		"Print the selected stack instances in run order",
		"Print the selected stack instances in the order they run, one per line. With\n--json, every instance is printed with its env, stack, folder and needs.\n"+filtersHelp,
		list)
	listCmd.Flags().Bool("json", false, "print the instances as JSON")

	consoleCmd := plain("console [instance]",
		"Evaluate expressions in the context of a stack instance",
		`Read expressions from standard input, one per line, and print the value of
each as HCL, the way "tofu console" does. With a stack instance, expressions
see what the instance's own configuration sees: env, stack, stacks, params,
needs, secret and the global names. Without one, they see the global names
only: local, data, envs, provider, required_provider and secret_source.

Secrets and outputs of needed stacks are shown as the references they stand
for, such as "${secret.token}": no secret source runs and no state is read.
The exit status is 1 if any expression failed.

  echo 'params.domain' | curdle console prod/api`,
		console)
	consoleCmd.Args = consoleArgs
	consoleCmd.ValidArgsFunction = func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return completeFilters(&dir)(cmd, args, toComplete)
	}

	forceUnlockCmd := plain("force-unlock <instance> <lock-id>",
		"Release a state lock of a stack instance",
		`Release the state lock with the given ID of one stack instance, such as one
left behind by a run that was killed or lost its connection. The lock ID is
in the error of the run that met the lock. OpenTofu or Terraform asks before
releasing it unless --force is given.

"init" runs first, with the environment variables and secrets that
"curdle init" passes, since backend credentials can come from secrets. The
stack's files are left as they are, so that the lock is released in the
backend of the stack's last run.`,
		forceUnlock)
	forceUnlockCmd.Args = forceUnlockArgs
	forceUnlockCmd.Flags().Bool("force", false, "release the lock without asking")
	forceUnlockCmd.ValidArgsFunction = func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return completeFilters(&dir)(cmd, args, toComplete)
	}

	providersCmd := &cobra.Command{
		Use:   "providers",
		Short: "Manage the providers of the stack instances",
		// Cobra checks no arguments of a command that cannot run, so an
		// unknown subcommand would print the help and succeed.
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("unknown command %q for %q", args[0], cmd.CommandPath())
			}
			return cmd.Help()
		},
	}
	lockCmd := selecting("lock",
		"Record provider checksums for every platform in the lock files",
		`Run "providers lock" for the selected stack instances, so that each stack's
.terraform.lock.hcl holds the checksums of its providers for every platform
that runs it, not only the one where "init" last ran. The platforms come from
--platform, or else from lock_platforms in the opentofu or terraform block.
Without either, the tool records the current platform only.

OpenTofu and Terraform lock providers only once modules are installed, so
"init -backend=false" runs first in each stack. Neither reads any secret.
The generated files of the selected instances are updated first.
`+filtersHelp,
		runAction(runner.ProvidersLock))
	lockCmd.Flags().StringSlice("platform", nil, "record checksums for `PLATFORM`, such as linux_amd64; repeat it or separate platforms with commas")
	providersCmd.AddCommand(lockCmd)

	validateCmd := plain("validate",
		"Check the configuration for errors",
		"Load the configuration, build the dependency graph and generate every stack\ninstance in memory, without writing anything. Exits with status 1 if the\nconfiguration has errors. With --diagnostics, errors are printed in a format\nthat editors and CI systems read.",
		validate)
	withDiagnostics(validateCmd)

	// A command without Run is a help topic: "curdle help filters" shows
	// it, and the root help lists it apart from the commands.
	root.AddCommand(&cobra.Command{
		Use:   "filters",
		Short: "How filters select stack instances",
		Long:  filtersTopic,
	})

	root.AddCommand(
		plain("generate",
			"Write the generated files of every stack instance",
			"Write the generated files of every stack instance into the stacks folder.\nFiles whose content did not change are left untouched.",
			generate),
		validateCmd,
		format,
		plain("check",
			"Check that the generated files are up to date",
			"Compare the generated files with the stacks folder without writing anything,\nand exit with status 1 if any file differs or a folder matches no stack\ninstance.",
			check),
		graphCmd,
		listCmd,
		initCmd,
		planCmd,
		apply,
		forceUnlockCmd,
		providersCmd,
		explainCmd,
		consoleCmd,
		plain("inspect",
			"Print the evaluated stack instances as JSON",
			"Print the evaluated configuration and its stack instances as JSON.",
			inspect),
	)

	return root
}

// withLockTimeout adds the --lock-timeout flag to cmd, and checks that it is
// a duration as the tools read it.
func withLockTimeout(cmd *cobra.Command) {
	cmd.Flags().String("lock-timeout", "", "wait up to `DURATION`, such as 5m, for a state lock held by another run, instead of failing at once")
	cmd.PreRunE = func(cmd *cobra.Command, _ []string) error {
		value, _ := cmd.Flags().GetString("lock-timeout")
		if value == "" {
			return nil
		}
		// Both tools read the flag with Go's duration syntax.
		if d, err := time.ParseDuration(value); err != nil || d < 0 {
			return fmt.Errorf("--lock-timeout must be a duration such as 30s or 5m, but got %q", value)
		}
		return nil
	}
}

// forceUnlockArgs requires a stack instance and a lock ID.
func forceUnlockArgs(cmd *cobra.Command, args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("%s takes a stack instance and a lock ID, but got %q", cmd.Name(), args)
	}

	return nil
}

// checkInitFlags rejects combinations of init's flags that OpenTofu and
// Terraform refuse, before any stack runs.
func checkInitFlags(cmd *cobra.Command, _ []string) error {
	flags := cmd.Flags()
	if mode, _ := flags.GetString("lockfile"); mode != "" && mode != "readonly" {
		return fmt.Errorf("--lockfile must be readonly, but got %q", mode)
	}

	var backendFlags []string
	for _, name := range []string{"reconfigure", "migrate-state", "force-copy"} {
		if set, _ := flags.GetBool(name); set {
			backendFlags = append(backendFlags, "--"+name)
		}
	}
	if backend, _ := flags.GetBool("backend"); !backend && len(backendFlags) > 0 {
		return fmt.Errorf("%s configures the backend, which --backend=false leaves alone", backendFlags[0])
	}
	if len(backendFlags) > 1 && backendFlags[0] == "--reconfigure" {
		return fmt.Errorf("--reconfigure ignores the existing state, so it cannot be combined with %s", backendFlags[1])
	}

	return nil
}

// withDiagnostics adds the --diagnostics flag to cmd. Only validate and fmt
// have it: they are what editors and CI run to report configuration errors,
// and on other commands only part of the output would change.
func withDiagnostics(cmd *cobra.Command) {
	cmd.Flags().String("diagnostics", "text",
		"print configuration errors as `FORMAT`: text, compact (file:line:column: message), json (one object per line) or github (workflow annotations)")
	_ = cmd.RegisterFlagCompletionFunc("diagnostics", cobra.FixedCompletions(diagnosticFormats, cobra.ShellCompDirectiveNoFileComp))
	cmd.PreRunE = func(cmd *cobra.Command, _ []string) error {
		format, _ := cmd.Flags().GetString("diagnostics")
		if !slices.Contains(diagnosticFormats, format) {
			return fmt.Errorf("--diagnostics must be one of %s, but got %q", strings.Join(diagnosticFormats, ", "), format)
		}
		return nil
	}
}

// noArgs rejects arguments with a clearer message than cobra.NoArgs, which
// reports them as unknown subcommands.
func noArgs(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("%s takes no arguments, but got %q", cmd.Name(), args)
	}

	return nil
}

// completeFilters completes filters from the configuration that the other
// commands would load: "env/" for every env, "/stack" for every stack and the
// ID of every instance, each after "!" too when the user has typed it.
func completeFilters(dir *string) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		// Completion must stay quiet, so diagnostics are dropped and a broken
		// configuration simply offers nothing.
		loader := config.NewLoader()
		configDir, diags := configDir(loader, *dir)
		if diags.HasErrors() {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		cfg, diags := loader.LoadDir(configDir)
		if diags.HasErrors() || cfg == nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		pattern, exclude := strings.CutPrefix(toComplete, "!")
		var candidates []string
		seen := map[string]bool{}
		add := func(c string) {
			if exclude {
				c = "!" + c
			}
			if !seen[c] && !slices.Contains(args, c) && strings.HasPrefix(c, toComplete) {
				seen[c] = true
				candidates = append(candidates, c)
			}
		}
		for _, inst := range cfg.Instances {
			add(inst.Env + "/")
			add("/" + inst.Name)
		}

		// Instance IDs are offered once an env is typed, so that the first
		// completion stays short.
		if strings.Contains(pattern, "/") && !strings.HasPrefix(pattern, "/") {
			for _, inst := range cfg.Instances {
				add(inst.ID)
			}
		}
		slices.Sort(candidates)

		// After "env/" the user usually goes on to name a stack, so no space
		// follows while every candidate is an env.
		directive := cobra.ShellCompDirectiveNoFileComp
		if len(candidates) > 0 && !slices.ContainsFunc(candidates, func(c string) bool { return !strings.HasSuffix(c, "/") }) {
			directive |= cobra.ShellCompDirectiveNoSpace
		}

		return candidates, directive
	}
}
