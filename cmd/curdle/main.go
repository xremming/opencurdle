// Command curdle generates and runs OpenTofu stacks from an HCL
// configuration.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"slices"
	"strconv"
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
"terraform" from PATH. Apply, and init with --migrate-state or --force-copy,
stop at the first stack that fails; plan and any other init go on.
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
	root := newRootCommand(&cli{diagnostics: "text", stdin: stdin, stdout: stdout, stderr: stderr})
	return execute(root, args, stdin, stdout, stderr)
}

// execute runs the command line in args with root, for run.
func execute(root *cobra.Command, args []string, stdin io.Reader, stdout, stderr io.Writer) (code int) {
	// Go exits with 2 after a panic, which a CI script would read as a plan
	// with changes, so a bug fails like any other error instead.
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(stderr, "OpenCurdle crashed: %v.\n\nThis is a bug in OpenCurdle. Please report it, with the stack trace below.\n\n%s", r, debug.Stack())
			code = 1
		}
	}()

	root.SetArgs(args)
	root.SetIn(stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)

	cmd, err := root.ExecuteC()
	// Cobra shows the help of a command that cannot run, a help topic or a
	// group such as "completion", without checking its arguments, which
	// would let "curdle filters extra" or "curdle completion zhs" succeed.
	// The help is not shown then, so that it does not end up in a file.
	if err == nil && !cmd.Runnable() && cmd.Flags().NArg() > 0 {
		err = extraArgsError(cmd)
	}
	var exit *exitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit):
		return exit.code
	default:
		// The help of the command that failed lists its own arguments and
		// flags, which the root help does not. The help command's own help
		// lists no topics, though, so its errors point to the root help.
		if cmd.Name() == "help" {
			cmd = root
		}
		fmt.Fprintf(stderr, "%s\nRun \"%s --help\" for usage.\n", usageMessage(err), cmd.CommandPath())
		return 1
	}
}

// extraArgsError is the usage error of a command that cannot run but was
// given arguments: a help topic takes none, and the first argument of a
// group of commands is not one of them.
func extraArgsError(cmd *cobra.Command) error {
	args := cmd.Flags().Args()
	if cmd.IsAdditionalHelpTopicCommand() {
		return fmt.Errorf("%q takes no arguments, but got %s", cmd.Name(), gotArgs(args))
	}

	// As for an unknown command of curdle itself, a typo such as "curdle
	// completion zhs" is followed by the commands that were likely meant.
	if cmd.SuggestionsMinimumDistance <= 0 {
		cmd.SuggestionsMinimumDistance = 2
	}
	message := fmt.Sprintf("unknown command %q for %q", args[0], cmd.CommandPath())
	if suggestions := cmd.SuggestionsFor(args[0]); len(suggestions) > 0 {
		message += "\n\nDid you mean this?\n\t" + strings.Join(suggestions, "\n\t")
	}

	return errors.New(message)
}

// usageMessage turns a usage error into a sentence. Cobra's errors are
// lowercase, and some end in a block of suggestions, such as "Did you mean
// this?" after an unknown command, which goes after the sentence.
func usageMessage(err error) string {
	first, rest, _ := strings.Cut(strings.TrimSpace(err.Error()), "\n")
	message := capitalize(first) + "."
	if rest = strings.TrimSpace(rest); rest != "" {
		message += "\n\n" + rest + "\n"
	}

	return message
}

// newRootCommand builds the command line. Every command binds its flags to
// typed fields, and c to the flags they all share.
func newRootCommand(c *cli) *cobra.Command {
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
	root.PersistentFlags().StringVarP(&c.dir, "dir", "d", "", "load the configuration in `DIR` instead of searching for it")
	_ = root.MarkPersistentFlagDirname("dir")

	root.SetHelpCommand(newHelpCommand())

	// Every command inherits this help, including those cobra adds, such as
	// "completion". A command that cannot run given arguments gets a usage
	// error from run instead.
	showHelp := root.HelpFunc()
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		if cmd.Runnable() || cmd.Flags().NArg() == 0 {
			showHelp(cmd, args)
		}
	})

	// A command without Run is a help topic: "curdle help filters" shows
	// it, and the root help lists it apart from the commands.
	root.AddCommand(&cobra.Command{
		Use:   "filters",
		Short: "How filters select stack instances",
		Long:  filtersTopic,
	})

	root.AddCommand(
		plainCommand("generate",
			"Write the generated files of every stack instance",
			"Write the generated files of every stack instance into the stacks folder.\nFiles whose content did not change are left untouched.",
			func() error { return exitCode(generate(c)) }),
		newValidateCommand(c),
		newFormatCommand(c),
		plainCommand("check",
			"Check that the generated files are up to date",
			"Compare the generated files with the stacks folder without writing anything,\nand exit with status 1 if any file differs or a folder matches no stack\ninstance.",
			func() error { return exitCode(check(c)) }),
		newGraphCommand(c),
		newListCommand(c),
		newInitCommand(c),
		newPlanCommand(c),
		newApplyCommand(c),
		newForceUnlockCommand(c),
		newProvidersCommand(c),
		newExplainCommand(c),
		newConsoleCommand(c),
		plainCommand("inspect",
			"Print the evaluated stack instances as JSON",
			"Print the evaluated configuration and its stack instances as JSON.",
			func() error { return exitCode(inspect(c)) }),
	)

	return root
}

// newHelpCommand returns the help command. It replaces cobra's, which
// prints the root usage and succeeds for an unknown topic.
func newHelpCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "help [command]",
		Short: "Help about any command",
		Long: `Print the help of a command, such as "curdle help plan", or of a help topic,
such as "curdle help filters".`,
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
			parent, _, err := cmd.Root().Find(args)
			if err != nil {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			var completions []cobra.Completion
			for _, sub := range parent.Commands() {
				if (sub.IsAvailableCommand() || sub.IsAdditionalHelpTopicCommand()) && strings.HasPrefix(sub.Name(), toComplete) {
					completions = append(completions, cobra.CompletionWithDesc(sub.Name(), sub.Short))
				}
			}
			return completions, cobra.ShellCompDirectiveNoFileComp
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			target, rest, err := cmd.Root().Find(args)
			if err != nil || len(rest) > 0 {
				return fmt.Errorf("unknown help topic %q", strings.Join(args, " "))
			}
			// The flags are added when a command runs, which the target
			// does not, so that its help lists them.
			target.InitDefaultHelpFlag()
			target.InitDefaultVersionFlag()
			return target.Help()
		},
	}
}

// plainCommand returns a command that takes no arguments.
func plainCommand(use, short, long string, run func() error) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Long:  long,
		Args:  noArgs,
		RunE:  func(*cobra.Command, []string) error { return run() },
	}
}

// selectingCommand returns a command that selects stack instances with
// filters and --exclude, and --with-deps, all of which it stores in sel
// before calling run.
func selectingCommand(c *cli, sel *selection, use, short, long string, run func() error) *cobra.Command {
	cmd := &cobra.Command{
		Use:               use + " [filters]",
		Short:             short,
		Long:              long,
		Args:              cobra.ArbitraryArgs,
		ValidArgsFunction: completeFilters(&c.dir),
		RunE: func(_ *cobra.Command, args []string) error {
			if err := sel.set(args); err != nil {
				return err
			}
			return run()
		},
	}
	cmd.Flags().BoolVar(&sel.withDeps, "with-deps", false, "also select every dependency of the selected instances")
	cmd.Flags().VarP(&sel.excludes, "exclude", "x", "exclude the instances that `FILTER` matches, as \"!FILTER\" does; repeat it or separate filters with commas")
	_ = cmd.RegisterFlagCompletionFunc("exclude", completeExclude(&c.dir))

	return cmd
}

func newValidateCommand(c *cli) *cobra.Command {
	cmd := plainCommand("validate",
		"Check the configuration for errors",
		"Load the configuration, build the dependency graph and generate every stack\ninstance in memory, without writing anything. Exits with status 1 if the\nconfiguration has errors. With --diagnostics, errors are printed in a format\nthat editors and CI systems read.",
		func() error {
			if err := checkDiagnostics(c.diagnostics); err != nil {
				return err
			}
			return exitCode(validate(c))
		})
	addDiagnosticsFlag(cmd, c)

	return cmd
}

func newFormatCommand(c *cli) *cobra.Command {
	var checkOnly bool
	cmd := plainCommand("fmt",
		"Format the configuration files",
		`Rewrite the .hcl files of the configuration in the canonical HCL style, the
style "tofu fmt" uses for .tf files. Files with syntax errors are left alone.
With --check, nothing is written: the files that are not formatted are
printed with a diff, and the exit status is 1 if there are any.`,
		func() error {
			if err := checkDiagnostics(c.diagnostics); err != nil {
				return err
			}
			return exitCode(formatCommand(c, checkOnly))
		})
	cmd.Flags().BoolVar(&checkOnly, "check", false, "report unformatted files instead of rewriting them")
	addDiagnosticsFlag(cmd, c)

	return cmd
}

func newGraphCommand(c *cli) *cobra.Command {
	var sel selection
	var jsonOutput bool
	cmd := selectingCommand(c, &sel, "graph",
		"Print the dependencies between stack instances as DOT",
		"Print the dependencies between stack instances in Graphviz's DOT language.\nWith filters, the instances they select are filled, the dependencies that\nrun along with them are dashed, and the others are grey. With --json, the\ngraph is printed as nodes and edges instead.\n"+filtersHelp,
		func() error { return exitCode(graphCommand(c, &sel, jsonOutput)) })
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "print the graph as JSON nodes and edges")

	return cmd
}

func newListCommand(c *cli) *cobra.Command {
	var sel selection
	var jsonOutput bool
	cmd := selectingCommand(c, &sel, "list",
		"Print the selected stack instances in run order",
		"Print the selected stack instances in the order they run, one per line. With\n--json, every instance is printed with its env, stack, folder and needs.\n"+filtersHelp,
		func() error { return exitCode(list(c, &sel, jsonOutput)) })
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "print the instances as JSON")

	return cmd
}

func newInitCommand(c *cli) *cobra.Command {
	var sel selection
	var ropts runner.Options
	var backend bool
	cmd := selectingCommand(c, &sel, "init",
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
		func() error {
			ropts.NoBackend = !backend
			if err := checkLockfile(ropts.Lockfile); err != nil {
				return err
			}
			if err := checkInitFlags(ropts); err != nil {
				return err
			}
			return exitCode(runSelected(c, &sel, runner.Init, ropts, planOptions{}))
		})
	flags := cmd.Flags()
	flags.BoolVar(&backend, "backend", true, "configure the state backend; --backend=false only installs providers and modules, and reads no secrets")
	flags.BoolVar(&ropts.Upgrade, "upgrade", false, "upgrade providers and modules within their version constraints, updating .terraform.lock.hcl")
	flags.BoolVar(&ropts.Reconfigure, "reconfigure", false, "configure the backend afresh, ignoring the saved backend configuration and any existing state")
	flags.BoolVar(&ropts.MigrateState, "migrate-state", false, "copy the existing state into a changed backend, asking in every stack first")
	flags.BoolVar(&ropts.ForceCopy, "force-copy", false, "copy the existing state into a changed backend without asking; implies --migrate-state")
	addLockfileFlag(cmd, &ropts.Lockfile)

	return cmd
}

func newPlanCommand(c *cli) *cobra.Command {
	var sel selection
	var ropts runner.Options
	var plan planOptions
	cmd := selectingCommand(c, &sel, "plan",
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
		func() error {
			if !slices.Contains(summaryFormats, plan.summary) {
				return fmt.Errorf("--summary must be one of %s, but got %q", strings.Join(summaryFormats, ", "), plan.summary)
			}
			if err := checkLockTimeout(ropts.LockTimeout); err != nil {
				return err
			}
			if err := checkLockfile(ropts.Lockfile); err != nil {
				return err
			}
			return exitCode(runSelected(c, &sel, runner.Plan, ropts, plan))
		})
	cmd.Flags().StringVar(&plan.summary, "summary", "text", "print the summary as `FORMAT`: text, json or markdown (for a pull request comment)")
	_ = cmd.RegisterFlagCompletionFunc("summary", cobra.FixedCompletions(summaryFormats, cobra.ShellCompDirectiveNoFileComp))
	cmd.Flags().BoolVar(&plan.failOnDestroy, "fail-on-destroy", false, "exit with status 1 when a plan destroys or replaces a resource")
	cmd.Flags().BoolVar(&plan.detailedExitcode, "detailed-exitcode", false, "exit with status 2 when every plan succeeded and any of them has changes")
	addLockTimeoutFlag(cmd, &ropts.LockTimeout)
	addLockfileFlag(cmd, &ropts.Lockfile)

	return cmd
}

func newApplyCommand(c *cli) *cobra.Command {
	var sel selection
	var ropts runner.Options
	cmd := selectingCommand(c, &sel, "apply",
		`Run "init" and "apply" for the selected stack instances`,
		`Run "init" and "apply" for the selected stack instances, in dependency
order. OpenTofu or Terraform asks for approval in every stack unless
--auto-approve is given.
`+runHelp,
		func() error {
			if err := checkLockTimeout(ropts.LockTimeout); err != nil {
				return err
			}
			if err := checkLockfile(ropts.Lockfile); err != nil {
				return err
			}
			return exitCode(runSelected(c, &sel, runner.Apply, ropts, planOptions{}))
		})
	cmd.Flags().BoolVar(&ropts.AutoApprove, "auto-approve", false, "apply without asking for approval in every stack")
	addLockTimeoutFlag(cmd, &ropts.LockTimeout)
	addLockfileFlag(cmd, &ropts.Lockfile)

	return cmd
}

func newForceUnlockCommand(c *cli) *cobra.Command {
	var ropts runner.Options
	cmd := &cobra.Command{
		Use:   "force-unlock <instance> <lock-id>",
		Short: "Release a state lock of a stack instance",
		Long: `Release the state lock with the given ID of one stack instance, such as one
left behind by a run that was killed or lost its connection. The lock ID is
in the error of the run that met the lock. OpenTofu or Terraform asks before
releasing it unless --force is given.

"init" runs first, with the environment variables and secrets that
"curdle init" passes, since backend credentials can come from secrets. The
stack's files are left as they are, so that the lock is released in the
backend of the stack's last run.`,
		Args:              forceUnlockArgs,
		ValidArgsFunction: completeFirstArg(completeInstance(&c.dir)),
		RunE: func(_ *cobra.Command, args []string) error {
			ropts.LockID = args[1]
			return exitCode(forceUnlock(c, args[0], ropts))
		},
	}
	cmd.Flags().BoolVar(&ropts.Force, "force", false, "release the lock without asking")

	return cmd
}

func newProvidersCommand(c *cli) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "providers",
		Short: "Manage the providers of the stack instances",
	}

	var sel selection
	var ropts runner.Options
	lockCmd := selectingCommand(c, &sel, "lock",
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
		func() error { return exitCode(runSelected(c, &sel, runner.ProvidersLock, ropts, planOptions{})) })
	lockCmd.Flags().StringSliceVar(&ropts.Platforms, "platform", nil, "record checksums for `PLATFORM`, such as linux_amd64; repeat it or separate platforms with commas")
	cmd.AddCommand(lockCmd)

	return cmd
}

func newExplainCommand(c *cli) *cobra.Command {
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:   "explain <instance> [path]",
		Short: "Show where each setting of a stack instance comes from",
		Long: `Print every setting of one stack instance with its value, the layer that set
it and the lower layers it replaced. Settings in blocks such as labels or
variables are listed one per argument, so that a partial override is visible.
A path such as "labels.team" or "variable.region.value" limits the output to
that setting or block. Values from secrets are shown as references, a
variable's type as in the generated files, and a setting whose value the
instance does not keep, such as the source of an app, as written.`,
		Args:              explainArgs,
		ValidArgsFunction: completeExplain(&c.dir),
		RunE: func(_ *cobra.Command, args []string) error {
			var path []string
			if len(args) == 2 {
				path = strings.Split(args[1], ".")
			}
			return exitCode(explain(c, args[0], path, jsonOutput))
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "print the settings as JSON")

	return cmd
}

func newConsoleCommand(c *cli) *cobra.Command {
	return &cobra.Command{
		Use:   "console [instance]",
		Short: "Evaluate expressions in the context of a stack instance",
		Long: `Read expressions from standard input, one per line, and print the value of
each as HCL, the way "tofu console" does. With a stack instance, expressions
see what the instance's own configuration sees: env, stack, stacks, params,
needs, secret and the global names. Without one, they see the global names
only: local, data, envs, provider, required_provider and secret_source.

Secrets and outputs of needed stacks are shown as the references they stand
for, such as "${secret.token}": no secret source runs and no state is read.
The exit status is 1 if any expression failed.

  echo 'params.domain' | curdle console prod/api`,
		Args:              consoleArgs,
		ValidArgsFunction: completeFirstArg(completeInstance(&c.dir)),
		RunE: func(_ *cobra.Command, args []string) error {
			var id string
			if len(args) == 1 {
				id = args[0]
			}
			return exitCode(console(c, id))
		},
	}
}

// addLockTimeoutFlag adds the --lock-timeout flag to cmd, bound to value.
func addLockTimeoutFlag(cmd *cobra.Command, value *string) {
	cmd.Flags().StringVar(value, "lock-timeout", "", "wait up to `DURATION`, such as 5m, for a state lock held by another run, instead of failing at once")
}

// checkLockTimeout checks that the value of --lock-timeout is a duration as
// the tools read it.
func checkLockTimeout(value string) error {
	if value == "" {
		return nil
	}
	// Both tools read the flag with Go's duration syntax.
	if d, err := time.ParseDuration(value); err != nil || d < 0 {
		return fmt.Errorf("--lock-timeout must be a duration such as 30s or 5m, but got %q", value)
	}

	return nil
}

// forceUnlockArgs requires a stack instance and a lock ID.
func forceUnlockArgs(cmd *cobra.Command, args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("%q takes a stack instance and a lock ID, but got %s", cmd.Name(), gotArgs(args))
	}

	return nil
}

// addLockfileFlag adds the --lockfile flag of the init that cmd runs in
// every stack.
func addLockfileFlag(cmd *cobra.Command, mode *string) {
	cmd.Flags().StringVar(mode, "lockfile", "", "set the lock file `MODE` of init; readonly fails instead of changing .terraform.lock.hcl")
	_ = cmd.RegisterFlagCompletionFunc("lockfile", cobra.FixedCompletions([]string{"readonly"}, cobra.ShellCompDirectiveNoFileComp))
}

// checkLockfile rejects a --lockfile mode that the tools do not know.
func checkLockfile(mode string) error {
	if mode != "" && mode != "readonly" {
		return fmt.Errorf("--lockfile must be readonly, but got %q", mode)
	}

	return nil
}

// checkInitFlags rejects combinations of init's flags that OpenTofu and
// Terraform refuse, before any stack runs.
func checkInitFlags(ropts runner.Options) error {
	var backendFlags []string
	for _, flag := range []struct {
		name string
		set  bool
	}{
		{"--reconfigure", ropts.Reconfigure},
		{"--migrate-state", ropts.MigrateState},
		{"--force-copy", ropts.ForceCopy},
	} {
		if flag.set {
			backendFlags = append(backendFlags, flag.name)
		}
	}
	if ropts.NoBackend && len(backendFlags) > 0 {
		return fmt.Errorf("%s configures the backend, which --backend=false leaves alone", backendFlags[0])
	}
	if len(backendFlags) > 1 && backendFlags[0] == "--reconfigure" {
		return fmt.Errorf("--reconfigure ignores the existing state, so it cannot be combined with %s", backendFlags[1])
	}
	if ropts.Upgrade && ropts.Lockfile == "readonly" {
		return errors.New("--upgrade updates .terraform.lock.hcl, so it conflicts with --lockfile=readonly")
	}

	return nil
}

// addDiagnosticsFlag adds the --diagnostics flag to cmd, bound to
// c.diagnostics. Only validate and fmt have it: they are what editors and CI
// run to report configuration errors, and on other commands only part of the
// output would change.
func addDiagnosticsFlag(cmd *cobra.Command, c *cli) {
	cmd.Flags().StringVar(&c.diagnostics, "diagnostics", "text",
		"print configuration errors as `FORMAT`: text, compact (file:line:column: message), json (one object per line) or github (workflow annotations)")
	_ = cmd.RegisterFlagCompletionFunc("diagnostics", cobra.FixedCompletions(diagnosticFormats, cobra.ShellCompDirectiveNoFileComp))
}

// checkDiagnostics checks the value of --diagnostics.
func checkDiagnostics(format string) error {
	if !slices.Contains(diagnosticFormats, format) {
		return fmt.Errorf("--diagnostics must be one of %s, but got %q", strings.Join(diagnosticFormats, ", "), format)
	}

	return nil
}

// noArgs rejects arguments with a clearer message than cobra.NoArgs, which
// reports them as unknown subcommands.
func noArgs(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("%q takes no arguments, but got %s", cmd.Name(), gotArgs(args))
	}

	return nil
}

// gotArgs lists the arguments a command got, for a usage error: "none",
// "a", "a" and "b".
func gotArgs(args []string) string {
	if len(args) == 0 {
		return "none"
	}

	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = strconv.Quote(arg)
	}

	return joinWords(quoted)
}

// completeFirstArg completes the first argument with complete, and nothing
// after it.
func completeFirstArg(complete cobra.CompletionFunc) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return complete(cmd, args, toComplete)
	}
}

// completionConfig loads the configuration that the other commands would
// load, or returns nil. Completion must stay quiet, so diagnostics are
// dropped and a broken configuration simply offers nothing.
func completionConfig(dir string) *config.Config {
	loader := config.NewLoader()
	configDir, diags := configDir(loader, dir)
	if diags.HasErrors() {
		return nil
	}
	cfg, diags := loader.LoadDir(configDir)
	if diags.HasErrors() {
		return nil
	}

	return cfg
}

// completeFilters completes filters: "env/" for every env, "/stack" for
// every stack and the ID of every instance, each after "!" too when the user
// has typed it.
func completeFilters(dir *string) cobra.CompletionFunc {
	return func(_ *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		cfg := completionConfig(*dir)
		if cfg == nil {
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

		return candidates, envDirective(candidates)
	}
}

// completeExclude completes the value of --exclude, which is a filter
// without "!": a "!" there is an error, so nothing completes after one.
func completeExclude(dir *string) cobra.CompletionFunc {
	complete := completeFilters(dir)
	return func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if strings.HasPrefix(toComplete, "!") {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return complete(cmd, args, toComplete)
	}
}

// completeInstance completes the ID of one stack instance, for the commands
// that take one instead of filters: "env/" for every env, and the IDs of the
// instances once an env is typed.
func completeInstance(dir *string) cobra.CompletionFunc {
	return func(_ *cobra.Command, _ []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		cfg := completionConfig(*dir)
		if cfg == nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		var candidates []string
		for _, inst := range cfg.Instances {
			c := inst.Env + "/"
			if strings.Contains(toComplete, "/") {
				c = inst.ID
			}
			if strings.HasPrefix(c, toComplete) && !slices.Contains(candidates, c) {
				candidates = append(candidates, c)
			}
		}
		slices.Sort(candidates)

		return candidates, envDirective(candidates)
	}
}

// envDirective returns the directive for candidates of completeFilters and
// completeInstance. After "env/" the user usually goes on to name a stack,
// so no space follows while every candidate is an env.
func envDirective(candidates []string) cobra.ShellCompDirective {
	directive := cobra.ShellCompDirectiveNoFileComp
	if len(candidates) > 0 && !slices.ContainsFunc(candidates, func(c string) bool { return !strings.HasSuffix(c, "/") }) {
		directive |= cobra.ShellCompDirectiveNoSpace
	}

	return directive
}

// completeExplain completes explain's arguments: a stack instance, then the
// path of one of its settings, one key at a time.
func completeExplain(dir *string) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		switch len(args) {
		case 0:
			return completeInstance(dir)(cmd, args, toComplete)
		case 1:
		default:
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		cfg := completionConfig(*dir)
		if cfg == nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		idx := slices.IndexFunc(cfg.Instances, func(inst *config.Instance) bool { return inst.ID == args[0] })
		if idx < 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		// Only the keys one level below what is typed are offered, as for
		// filters, so that a block's settings do not crowd out the blocks.
		depth := strings.Count(toComplete, ".") + 1
		var candidates []string
		for _, s := range cfg.Instances[idx].Settings {
			keys := pathKeys(s.Path)
			if len(keys) < depth {
				continue
			}
			c := strings.Join(keys[:depth], ".")
			if strings.HasPrefix(c, toComplete) && !slices.Contains(candidates, c) {
				candidates = append(candidates, c)
			}
		}
		slices.Sort(candidates)

		// The path is the last argument, and the user may go on to a
		// setting in the block, so no space follows.
		return candidates, cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace
	}
}
