// Command opencurdle generates and runs OpenTofu stacks from an HCL
// configuration.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/xremming/opencurdle/internal/config"
	"github.com/xremming/opencurdle/internal/runner"
)

const rootLong = `opencurdle generates OpenTofu root configurations for every stack in every
env from an HCL configuration, and runs OpenTofu for them in dependency order.
A terraform block in the configuration makes it run Terraform instead.

Every generated stack folder is plain configuration that works without
opencurdle.

The configuration is the folder named by --dir or OPENCURDLE_DIR. Without
either, opencurdle searches upwards from the current folder, up to the
repository root, for a folder with opencurdle.hcl, or for a .opencurdle or
.config/opencurdle.hcl file whose dir argument names the configuration folder.`

const filtersHelp = `
Filters select stack instances: "prod/" selects every stack in the prod env,
"/api" the api stack in every env, and "prod/api" one instance. Without
filters every instance is selected. Dependencies of the selection are added
when their stack sets include_with_dependents, or all of them with
--with-deps.`

const runHelp = filtersHelp + `

The generated files of the selected instances are updated first. OpenTofu
comes from the OPENCURDLE_TOFU environment variable, or "tofu" from PATH.
With a terraform block, Terraform comes from OPENCURDLE_TERRAFORM, or
"terraform" from PATH. The run stops at the first stack that fails. Secrets
are read before OpenTofu or Terraform starts; a secret already set in the environment as TF_VAR_<name>, or as the
environment variable that uses it, is not read again.`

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
// success, 1 when a command fails and 2 for invalid usage.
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
		fmt.Fprintf(stderr, "%s.\nRun \"opencurdle --help\" for usage.\n", capitalize(err.Error()))
		return 2
	}
}

func newRootCommand(stdin io.Reader) *cobra.Command {
	var dir string

	root := &cobra.Command{
		Use:   "opencurdle",
		Short: "Generate and run OpenTofu stacks from an HCL configuration",
		Long:  rootLong,

		// Commands print their own errors in full sentences, and usage is
		// only shown when asked for.
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.PersistentFlags().StringVarP(&dir, "dir", "d", "", "load the configuration in `DIR` instead of searching for it")
	_ = root.MarkPersistentFlagDirname("dir")

	// newOptions builds a command's options from its flags and arguments.
	// Flags a command does not define read as false.
	newOptions := func(cmd *cobra.Command, args []string) *options {
		withDeps, _ := cmd.Flags().GetBool("with-deps")
		autoApprove, _ := cmd.Flags().GetBool("auto-approve")
		return &options{
			dir:         dir,
			withDeps:    withDeps,
			autoApprove: autoApprove,
			filters:     args,
			stdin:       stdin,
			stdout:      cmd.OutOrStdout(),
			stderr:      cmd.ErrOrStderr(),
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

	root.AddCommand(
		plain("generate",
			"Write the generated files of every stack instance",
			"Write the generated files of every stack instance into the stacks folder.\nFiles whose content did not change are left untouched.",
			generate),
		plain("check",
			"Check that the generated files are up to date",
			"Compare the generated files with the stacks folder without writing anything,\nand exit with status 1 if any file differs or a folder matches no stack\ninstance.",
			check),
		selecting("graph",
			"Print the dependencies between stack instances as DOT",
			"Print the dependencies between stack instances in Graphviz's DOT language.\nWith filters, the selected instances are highlighted.\n"+filtersHelp,
			graphCommand),
		selecting("list",
			"Print the selected stack instances in run order",
			"Print the selected stack instances in the order they run, one per line.\n"+filtersHelp,
			list),
		selecting("init",
			`Run "init" for the selected stack instances`,
			`Run "init" for the selected stack instances, in dependency order.`+"\n"+runHelp,
			runAction(runner.Init)),
		selecting("plan",
			`Run "init" and "plan" for the selected stack instances`,
			`Run "init" and "plan" for the selected stack instances, in dependency
order. Plans of stacks that depend on other selected stacks are based on the
current state of those stacks, so they can change once those stacks are
applied.
`+runHelp,
			runAction(runner.Plan)),
		apply,
		plain("inspect",
			"Print the evaluated stack instances as JSON",
			"Print the evaluated configuration and its stack instances as JSON.",
			inspect),
	)

	return root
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
// ID of every instance.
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

		var candidates []string
		seen := map[string]bool{}
		add := func(c string) {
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
		if strings.Contains(toComplete, "/") && !strings.HasPrefix(toComplete, "/") {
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
