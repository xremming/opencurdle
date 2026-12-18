// Package runner runs OpenTofu or Terraform for stack instances, passing each
// instance the secrets its providers need.
package runner

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/xremming/opencurdle/internal/config"
)

// Action is the OpenTofu command to run in each stack folder.
type Action string

const (
	Init  Action = "init"
	Plan  Action = "plan"
	Apply Action = "apply"

	// ProvidersLock records the checksums of each stack's providers for the
	// platforms in Options.Platforms. It runs init without a backend first,
	// since the tools lock providers only once modules are installed.
	ProvidersLock Action = "providers lock"

	// ForceUnlock releases the state lock Options.LockID. Like init, it
	// reads only the secrets of environment variables, which can carry
	// backend credentials.
	ForceUnlock Action = "force-unlock"
)

// Options configure a run.
type Options struct {
	// Executable is the OpenTofu or Terraform executable, matching the
	// configuration's tool. It is looked up in PATH when it has no path
	// separator, and defaults to the tool's usual command.
	Executable string

	// AutoApprove skips OpenTofu's interactive approval of apply.
	AutoApprove bool

	// NoBackend makes an init run pass -backend=false, and read no secrets
	// at all, for jobs that only install providers and modules. The other
	// init options pass the flags of the same names. They all apply only to
	// the init action.
	NoBackend, Upgrade, Reconfigure bool

	// MigrateState passes -migrate-state, and ForceCopy passes -force-copy
	// as well. Without ForceCopy, init runs without -input=false, so that the
	// tool can ask before copying state.
	MigrateState, ForceCopy bool

	// Lockfile is the mode that the init of every action but providers lock
	// passes as -lockfile, or empty for none.
	Lockfile string

	// Platforms are the platforms a providers lock run passes as -platform.
	Platforms []string

	// LockTimeout is the duration plan and apply pass as -lock-timeout, so
	// that they wait for a state lock instead of failing at once. Empty
	// passes none.
	LockTimeout string

	// LockID is the lock a force-unlock run releases. The tool asks before
	// releasing it unless Force is set, which passes -force.
	LockID string
	Force  bool

	// Environ is the environment OpenTofu and secret commands start from,
	// usually os.Environ().
	Environ []string

	Stdin          io.Reader
	Stdout, Stderr io.Writer

	// Display shortens paths for messages. It may be nil.
	Display func(path string) string

	// PlanText makes a plan run also read each plan that has changes as
	// OpenTofu shows it to people, into PlanResult.Text.
	PlanText bool

	// Signals delivers the signals OpenCurdle received. After any of them
	// the run stops before its next step, and fails even when no step
	// follows. A running secret command is sent SIGTERM, and no further
	// secret is read. Every signal except os.Interrupt is also forwarded to
	// the running OpenTofu process. An interrupt from Ctrl-C already
	// reaches OpenTofu through the terminal, and a second one would make it
	// shut down without releasing state locks. It may be nil.
	Signals <-chan os.Signal

	// ForwardInterrupt forwards os.Interrupt as well. Set it when OpenCurdle
	// does not run in the foreground of a terminal, since an interrupt then
	// comes from a process such as a CI runner that signals only
	// OpenCurdle, and would otherwise never reach OpenTofu.
	ForwardInterrupt bool
}

// Run runs action in the folder of each instance, in the given order. The
// secrets the action needs are read before OpenTofu starts, so that a missing
// secret fails the run early: every secret for plan and apply, and for init
// and force-unlock only those in environment variables, since neither
// configures providers. With NoBackend, init reads none, and neither does providers
// lock.
//
// Apply, force-unlock and an init that migrates state stop at the first
// failure. Plan, providers lock and any other init change no state, so they
// go on after a failed instance, to report on every instance. A plan run
// returns the result of each instance, in the given order, even when it
// fails. Once the secrets are read, the error of any other run is a
// *RunError, which says how far each instance got.
func Run(ctx context.Context, cfg *config.Config, instances []*config.Instance, action Action, opts Options) ([]*PlanResult, error) {
	tool := cfg.Tool
	if opts.Executable == "" {
		opts.Executable = tool.Command()
	}
	// The command runs in each stack folder, so a relative path must be
	// resolved against the working directory first.
	executable, err := exec.LookPath(opts.Executable)
	if err == nil {
		executable, err = filepath.Abs(executable)
	}
	if err != nil {
		return nil, fmt.Errorf("cannot find %s: %w", tool.DisplayName(), err)
	}
	opts.Executable = executable

	// Secret commands hold no state locks, so unlike OpenTofu they are
	// stopped as soon as a signal arrives, instead of every remaining one
	// running first, each perhaps asking to unlock a secret manager.
	secretCtx, cancelSecrets := context.WithCancel(ctx)
	defer cancelSecrets()
	sig := &signals{forwardInterrupt: opts.ForwardInterrupt, onSignal: cancelSecrets}
	if opts.Signals != nil {
		done := make(chan struct{})
		defer close(done)
		go sig.watch(opts.Signals, done)
	}

	scope := allSecrets
	switch {
	case action == ProvidersLock, action == Init && opts.NoBackend:
		scope = noSecrets
	case action == Init, action == ForceUnlock:
		scope = environmentSecrets
	}
	display := opts.Display
	if display == nil {
		display = func(path string) string { return path }
	}
	resolver := newSecretResolver(cfg, opts)
	if err := checkWorkspaceVar(resolver.base); err != nil {
		return nil, err
	}
	// workspaces returns the instances whose selected workspace the run
	// must check.
	workspaces := func(instances []*config.Instance) []*config.Instance {
		if !readsWorkspace(action, opts) {
			return nil
		}
		return instances
	}
	// The data folder and the selected workspace of an instance depend only
	// on TF_DATA_DIR and TF_WORKSPACE, which rarely use secrets, so a run
	// that they refuse is refused before any secret command runs. Only an
	// instance whose TF_DATA_DIR uses a secret waits until its secrets are
	// read.
	early := map[string][]string{}
	var known, late []*config.Instance
	for _, inst := range instances {
		environ, unknown := resolver.environWithoutSecrets(inst)
		if slices.Contains(unknown, dataDirVar) {
			late = append(late, inst)
			continue
		}
		early[inst.ID] = environ
		known = append(known, inst)
	}
	earlyOf := func(inst *config.Instance) []string { return early[inst.ID] }
	if err := checkStackFolders(cfg, known, workspaces(known), earlyOf, resolver.base, display); err != nil {
		return nil, err
	}
	environs := map[string][]string{}
	var errs []error
	var omitted []string
	for _, inst := range instances {
		environ, left, err := resolver.environ(secretCtx, inst, scope)
		// A secret command that a signal stopped fails, which is no reason
		// to report it.
		if received := sig.received(); received != nil {
			return nil, fmt.Errorf("stopped while reading secrets, because OpenCurdle received %s", received)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("stack instance %s: %w", inst.ID, err))
			continue
		}
		environs[inst.ID] = environ
		if len(left) > 0 {
			omitted = append(omitted, fmt.Sprintf("  %s: %s", inst.ID, strings.Join(left, ", ")))
		}
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("cannot start %s: %w", tool.DisplayName(), errors.Join(errs...))
	}
	resolver.warnShell(opts.Stderr)
	if len(omitted) > 0 {
		fmt.Fprintf(opts.Stdout, "Note: init without a backend reads no secrets, so these environment variables, which use secrets, are not set:\n%s\nSet them in the environment if %s needs them to install providers or modules.\n",
			strings.Join(omitted, "\n"), tool.DisplayName())
	}
	usePluginCache(cfg, instances, environs, resolver.base, opts)

	if len(late) > 0 {
		environOf := func(inst *config.Instance) []string { return environs[inst.ID] }
		if err := checkStackFolders(cfg, instances, workspaces(late), environOf, resolver.base, display); err != nil {
			return nil, err
		}
	}

	var results []*PlanResult
	var planDir string
	if action == Plan {
		noteReadsWithinRun(instances, tool, opts.Stdout)
		for _, inst := range instances {
			results = append(results, &PlanResult{Instance: inst, Status: NotPlanned})
		}
		// Plan files can hold secrets in plain text, so they are kept out of
		// the stack folders, in a folder only the user can read, and removed
		// after the run.
		planDir, err = os.MkdirTemp("", "curdle-plans")
		if err != nil {
			return results, fmt.Errorf("cannot create a folder for the plans: %w", err)
		}
		defer os.RemoveAll(planDir)
	}
	// interrupted fails a run that received a signal during its last step.
	// No step follows to stop before, but the step may have been cut short,
	// or ignored the signal, so the run must not look complete.
	interrupted := func() error {
		if received := sig.received(); received != nil {
			return fmt.Errorf("OpenCurdle received %s while running %s", received, instances[len(instances)-1].ID)
		}
		return nil
	}
	// outcomes says how far each instance of a run other than a plan got.
	outcomes := make([]InstanceOutcome, len(instances))
	for i, inst := range instances {
		outcomes[i] = InstanceOutcome{ID: inst.ID, Status: NotRun}
	}
	// finish completes the results of a run that ends with err.
	finish := func(err error) ([]*PlanResult, error) {
		if err == nil {
			err = interrupted()
		}
		if action != Plan {
			if err == nil {
				return nil, nil
			}
			return nil, &RunError{Err: err, Instances: outcomes}
		}
		markWaits(results)
		return results, err
	}

	// Apply changes infrastructure that later instances may build on, and
	// migrating state moves it, so after a failure neither should touch
	// further instances. The other actions change no state, and going on
	// shows every failure at once instead of one per run.
	goesOn := action == Plan || action == ProvidersLock || action == Init && !opts.MigrateState && !opts.ForceCopy
	var failed []string
	var failedErr error
	for i, inst := range instances {
		dir := filepath.Join(cfg.StacksDir, filepath.FromSlash(inst.Dir))
		planFile := filepath.Join(planDir, strconv.Itoa(i)+".tfplan")
		steps := [][]string{initArgs(action, opts)}
		switch action {
		case ProvidersLock:
			args := []string{"providers", "lock"}
			for _, p := range opts.Platforms {
				args = append(args, "-platform="+p)
			}
			steps = append(steps, args)
		case ForceUnlock:
			args := []string{"force-unlock"}
			if opts.Force {
				args = append(args, "-force")
			}
			steps = append(steps, append(args, opts.LockID))
		case Plan:
			args := append([]string{"plan", "-input=false"}, lockTimeout(opts)...)
			args = append(args, "-out="+planFile)
			steps = append(steps, append(args, parallelism(inst)...))
		case Apply:
			args := []string{"apply"}
			if opts.AutoApprove {
				args = append(args, "-input=false", "-auto-approve")
			}
			args = append(args, lockTimeout(opts)...)
			steps = append(steps, append(args, parallelism(inst)...))
		}

		var stepErr error
		for j, args := range steps {
			if j > 0 {
				outcomes[i].Status = Stopped
			}
			if err := ctx.Err(); err != nil {
				return finish(err)
			}
			if received := sig.received(); received != nil {
				return finish(&stopError{before: "running " + inst.ID, signal: received})
			}
			fmt.Fprintf(opts.Stdout, "\nRunning \"%s %s\" for %s in %s.\n", tool.Command(), strings.Join(args, " "), inst.ID, display(dir))
			if err := runTool(dir, args, environs[inst.ID], opts, sig); err != nil {
				stepErr = stepError(inst.ID, tool, args, err)
				break
			}
		}
		if stepErr == nil && action == Plan {
			stepErr = readPlan(results[i], tool, dir, planFile, environs[inst.ID], opts, sig)
		}
		var stop *stopError
		switch {
		case stepErr == nil:
			outcomes[i].Status = Completed
		case errors.As(stepErr, &stop):
			return finish(stepErr)
		default:
			outcomes[i].Status = Failed
			outcomes[i].Err = stepErr
			if action == Plan {
				results[i].Status = PlanFailed
				results[i].Err = stepErr
			}
			failed = append(failed, inst.ID)
			failedErr = stepErr
			// A step that failed because of a signal or a cancelled run ends
			// the whole run.
			if !goesOn || sig.received() != nil || ctx.Err() != nil {
				return finish(stepErr)
			}
		}
	}

	switch {
	case len(failed) == 0:
		return finish(nil)
	case action == Plan:
		return finish(fmt.Errorf("planning failed for %s", strings.Join(failed, ", ")))
	case len(failed) == 1:
		return finish(failedErr)
	default:
		return finish(fmt.Errorf("%s failed for %s", action, strings.Join(failed, ", ")))
	}
}

// checkStackFolders rejects a run in which instances would share a data
// folder, or in which a workspace other than the default one is selected in
// the stack folder of one of workspaces.
func checkStackFolders(cfg *config.Config, instances, workspaces []*config.Instance, environOf func(*config.Instance) []string, base map[string]string, display func(string) string) error {
	if err := checkDataDirs(instances, cfg.StacksDir, environOf, base, display); err != nil {
		return err
	}
	var errs []error
	for _, inst := range workspaces {
		dir := filepath.Join(cfg.StacksDir, filepath.FromSlash(inst.Dir))
		if err := checkSelectedWorkspace(inst, cfg.Tool, dir, environOf(inst), display); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// initArgs returns the arguments of the init that starts every action.
func initArgs(action Action, opts Options) []string {
	args := []string{"init"}
	// The tools ask before migrating state, which -input=false forbids,
	// unless -force-copy answers for them.
	if action != Init || !opts.MigrateState || opts.ForceCopy {
		args = append(args, "-input=false")
	}

	switch action {
	case ProvidersLock:
		args = append(args, "-backend=false")
	case Init:
		for _, flag := range []struct {
			set  bool
			name string
		}{
			{opts.NoBackend, "-backend=false"},
			{opts.Upgrade, "-upgrade"},
			{opts.Reconfigure, "-reconfigure"},
			// -force-copy implies -migrate-state in both tools, and
			// passing both says so in the logged command.
			{opts.MigrateState || opts.ForceCopy, "-migrate-state"},
			{opts.ForceCopy, "-force-copy"},
		} {
			if flag.set {
				args = append(args, flag.name)
			}
		}
	}
	// Providers lock exists to change the lock file, so a read-only one
	// would only make it fail.
	if action != ProvidersLock && opts.Lockfile != "" {
		args = append(args, "-lockfile="+opts.Lockfile)
	}

	return args
}

// lockTimeout returns the -lock-timeout argument of plan and apply, if any.
func lockTimeout(opts Options) []string {
	if opts.LockTimeout == "" {
		return nil
	}

	return []string{"-lock-timeout=" + opts.LockTimeout}
}

// stepError is the error of a tool command that failed. It names the tool by
// its usual command, as the log of the run does, even when CURDLE_TOFU or
// CURDLE_TERRAFORM points at a binary with another name.
func stepError(id string, tool config.Tool, args []string, err error) error {
	subcommand := args[0]
	if subcommand == "providers" {
		subcommand = strings.Join(args[:2], " ")
	}
	command := tool.Command() + " " + subcommand

	// Only a command that ran has told the user why it failed.
	if _, ok := errors.AsType[*exec.ExitError](err); ok {
		return &ToolError{Instance: id, Command: command, Err: err}
	}

	return fmt.Errorf("stack instance %s: %s: %w", id, command, err)
}

// ToolError is the error of an OpenTofu or Terraform command that ran and
// failed. The tool has said why in its own output, which the error does not
// repeat, so a summary of the run can point there instead.
type ToolError struct {
	// Instance is the ID of the stack instance, and Command the command
	// that failed, such as "tofu plan".
	Instance, Command string

	Err error
}

func (e *ToolError) Error() string {
	return fmt.Sprintf("stack instance %s: %s: %s", e.Instance, e.Command, e.Err)
}

func (e *ToolError) Unwrap() error { return e.Err }

// readPlan reads a saved plan with "show -json", and with "show" for people
// when the options ask for it, into a result. A signal that arrived since
// the plan was made stops it before it starts "show", which would get the
// signal at once and fail, although the plan succeeded.
func readPlan(result *PlanResult, tool config.Tool, dir, planFile string, environ []string, opts Options, sig *signals) error {
	show := func(args []string, stdout io.Writer) error {
		if received := sig.received(); received != nil {
			return &stopError{before: "reading the plan of " + result.Instance.ID, signal: received}
		}
		if err := runToolTo(dir, args, environ, stdout, opts, sig); err != nil {
			return stepError(result.Instance.ID, tool, args, err)
		}
		return nil
	}

	var data bytes.Buffer
	if err := show([]string{"show", "-json", planFile}, &data); err != nil {
		return err
	}
	changes, err := parsePlan(data.Bytes())
	if err != nil {
		return fmt.Errorf("stack instance %s: %w", result.Instance.ID, err)
	}

	// A plan without changes has nothing to show people, and reading it
	// would start the tool once more for every quiet stack.
	if opts.PlanText && changes.Any() {
		var text bytes.Buffer
		if err := show([]string{"show", "-no-color", planFile}, &text); err != nil {
			return err
		}
		result.Text = text.String()
	}

	result.Status = Planned
	result.Changes = changes

	return nil
}

// usePluginCache points the OpenTofu processes at a provider plugin cache
// shared by all stacks, so that a provider is downloaded once instead of once
// per stack folder. The cache is only an optimisation: OpenTofu uses a cached
// provider only when it matches the checksums in the stack's lock file, so a
// stack behaves the same without it. An instance whose environment block sets
// the variable, or points TF_CLI_CONFIG_FILE at a file that sets a cache,
// keeps its own cache, which the variable would replace.
func usePluginCache(cfg *config.Config, instances []*config.Instance, environs map[string][]string, base map[string]string, opts Options) {
	dir := pluginCacheDir(cfg.Tool.PluginCacheDir, base)
	if dir == "" {
		return
	}

	var ids []string
	for _, inst := range instances {
		if _, ok := inst.Environment[pluginCacheVar]; ok {
			continue
		}
		stackDir := filepath.Join(cfg.StacksDir, filepath.FromSlash(inst.Dir))
		if instanceSetsPluginCache(stackDir, environs[inst.ID], base) {
			continue
		}
		ids = append(ids, inst.ID)
	}
	if len(ids) == 0 {
		return
	}

	// Neither OpenTofu nor Terraform creates the folder itself.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintf(opts.Stderr, "Warning: cannot create the provider plugin cache: %s. %s runs without it.\n", err, cfg.Tool.DisplayName())
		return
	}
	for _, id := range ids {
		environs[id] = append(environs[id], pluginCacheVar+"="+dir)
	}
}

// noteReadsWithinRun explains that a plan of a stack that reads outputs of
// another stack in the same run is based on that stack's current state. The
// plans are not adjusted for it, because every stack folder must keep working
// with plain OpenTofu; apply is not affected, since it applies each stack
// before planning the next.
func noteReadsWithinRun(instances []*config.Instance, tool config.Tool, w io.Writer) {
	planned := map[string]bool{}
	for _, inst := range instances {
		planned[inst.ID] = true
	}

	var lines []string
	for _, inst := range instances {
		var read []string
		for _, r := range inst.Reads {
			if planned[r.Instance] {
				read = append(read, r.Instance)
			}
		}
		if len(read) > 0 {
			lines = append(lines, fmt.Sprintf("  %s reads outputs of %s.", inst.ID, strings.Join(read, ", ")))
		}
	}
	if len(lines) == 0 {
		return
	}

	fmt.Fprintf(w, "Note: some stack instances read outputs of other instances in this plan:\n%s\n"+
		"%s reads those outputs from the current state, so these plans do not show the changes planned "+
		"for the other instances, and they fail for an instance that has never been applied. "+
		"Apply the other instances first to see complete plans.\n",
		strings.Join(lines, "\n"), tool.DisplayName())
}

// parallelism limits OpenTofu to one operation at a time for stacks whose
// providers are not safe to call concurrently.
func parallelism(inst *config.Instance) []string {
	if inst.Parallelism {
		return nil
	}

	return []string{"-parallelism=1"}
}

// runTool runs OpenTofu or Terraform to completion. It is deliberately not
// tied to the run's context, because killing it can leave state locked;
// signals reach it through the signals watcher instead.
func runTool(dir string, args, environ []string, opts Options, sig *signals) error {
	return runToolTo(dir, args, environ, opts.Stdout, opts, sig)
}

// runToolTo is runTool with the standard output going to stdout.
func runToolTo(dir string, args, environ []string, stdout io.Writer, opts Options, sig *signals) error {
	cmd := exec.Command(opts.Executable, args...)
	cmd.Dir = dir
	cmd.Env = environ
	cmd.Stdin = opts.Stdin
	cmd.Stdout = stdout
	cmd.Stderr = opts.Stderr

	if err := cmd.Start(); err != nil {
		return err
	}
	sig.setProcess(cmd.Process)
	defer sig.setProcess(nil)

	return cmd.Wait()
}

// RunError is the error of an init, apply, providers lock or force-unlock run
// that failed or stopped once an instance had started. After a partial apply,
// which instances were applied matters as much as the error.
type RunError struct {
	Err error

	// Instances says how far each instance got, in run order.
	Instances []InstanceOutcome
}

func (e *RunError) Error() string { return e.Err.Error() }

func (e *RunError) Unwrap() error { return e.Err }

// InstanceOutcome is how far a run got with one instance.
type InstanceOutcome struct {
	ID     string
	Status RunStatus

	// Err is why the instance failed.
	Err error
}

// RunStatus says how far a run got with an instance.
type RunStatus string

const (
	// Completed means that every step of the instance succeeded.
	Completed RunStatus = "completed"

	// Failed means that a step of the instance failed.
	Failed RunStatus = "failed"

	// Stopped means that the run stopped after some steps of the instance,
	// such as after the init of an apply.
	Stopped RunStatus = "stopped"

	// NotRun means that the run stopped before the instance.
	NotRun RunStatus = "not_run"
)

// stopError is the error of a run that a signal stopped before a step.
type stopError struct {
	before string
	signal os.Signal
}

func (e *stopError) Error() string {
	return fmt.Sprintf("stopped before %s, because OpenCurdle received %s", e.before, e.signal)
}

// signals records the signals a run received and forwards them to the
// running OpenTofu process.
type signals struct {
	mu      sync.Mutex
	process *os.Process
	last    os.Signal

	// forwardInterrupt forwards os.Interrupt too, for runs outside a
	// terminal.
	forwardInterrupt bool

	// onSignal is called on every signal. It may be nil.
	onSignal func()
}

func (s *signals) watch(ch <-chan os.Signal, done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		case received := <-ch:
			s.mu.Lock()
			s.last = received
			if s.process != nil {
				s.forward(s.process, received)
			}
			s.mu.Unlock()
			if s.onSignal != nil {
				s.onSignal()
			}
		}
	}
}

// setProcess records the running process. A signal that arrived just before
// the process started is forwarded to it, so that it is not lost.
func (s *signals) setProcess(p *os.Process) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.process = p
	if p != nil && s.last != nil {
		s.forward(p, s.last)
	}
}

func (s *signals) received() os.Signal {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.last
}

func (s *signals) forward(p *os.Process, sig os.Signal) {
	if sig != os.Interrupt || s.forwardInterrupt {
		// The process may have exited already, which is fine.
		_ = p.Signal(sig)
	}
}

// secretScope says which secrets a run reads.
type secretScope int

const (
	// allSecrets reads the secrets of provider configuration and of
	// environment variables.
	allSecrets secretScope = iota
	// environmentSecrets reads only the secrets of environment variables,
	// which can carry backend credentials and registry tokens that init
	// needs.
	environmentSecrets
	// noSecrets reads none, and leaves out environment variables that use
	// secrets.
	noSecrets
)

// secretResolver works out the environment of each instance's OpenTofu
// process. It reads each secret at most once per run.
type secretResolver struct {
	sources map[string]*config.SecretSource
	opts    Options
	base    map[string]string

	// cache holds values by source and key, since a secret can have a
	// different key in every env.
	cache map[[2]string]string

	// shell records the variables of the base environment that were used
	// instead of a value the configuration gives, by name, so that a run
	// can warn about them once.
	shell map[string]*shellUse
}

// shellUse is how a variable of the base environment stood in for the
// configuration.
type shellUse struct {
	// secret names the secret that TF_VAR_<secret> stood in for, if any.
	secret string

	// instances lists the instances it stood in for, and keys those
	// instances by the source and key of the secret it stood in for.
	instances []string
	keys      map[[2]string][]string
}

func newSecretResolver(cfg *config.Config, opts Options) *secretResolver {
	r := &secretResolver{
		sources: map[string]*config.SecretSource{},
		opts:    opts,
		base:    map[string]string{},
		cache:   map[[2]string]string{},
		shell:   map[string]*shellUse{},
	}
	for _, source := range cfg.SecretSources {
		r.sources[source.Name] = source
	}
	for _, kv := range opts.Environ {
		if name, value, ok := strings.Cut(kv, "="); ok {
			r.base[name] = value
		}
	}

	return r
}

// environ returns the environment for an instance: the base environment plus
// TF_VAR_<name> for the secrets in provider configuration and the instance's
// environment variables, as far as scope allows. Values already in the base
// environment win, which is how CI passes its own secrets. It also returns
// the environment variables it left out because scope reads no secrets.
func (r *secretResolver) environ(ctx context.Context, inst *config.Instance, scope secretScope) ([]string, []string, error) {
	secrets := map[string]*config.InstanceSecret{}
	for _, s := range inst.Secrets {
		secrets[s.Name] = s
	}

	value := func(name string) (string, error) {
		if v, ok := r.base["TF_VAR_"+name]; ok {
			r.noteSecret(name, inst, secrets[name])
			return v, nil
		}
		s := secrets[name]
		if s == nil {
			return "", fmt.Errorf("internal error: the secret %q is not declared for this instance", name)
		}
		return r.read(ctx, s)
	}

	extra := map[string]string{}
	var errs []error

	// The secrets of provider configuration become TF_VAR_<name> variables,
	// matching how the renderer declares them.
	var used []string
	for _, s := range inst.Secrets {
		if s.Provider {
			used = append(used, s.Name)
		}
	}
	// Init never configures providers, so it skips their secrets.
	if scope == allSecrets {
		for _, name := range used {
			envName := "TF_VAR_" + name
			if _, ok := r.base[envName]; ok {
				r.noteSecret(name, inst, secrets[name])
				continue
			}
			v, err := value(name)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			extra[envName] = v
		}
	}

	var omitted []string
	for _, envName := range sortedKeys(inst.Environment) {
		if shell, ok := r.base[envName]; ok {
			r.noteEnvironment(envName, inst, shell)
			continue
		}
		t, err := config.TemplateOf(inst.Environment[envName])
		if err != nil {
			errs = append(errs, fmt.Errorf("environment variable %s: internal error: %w", envName, err))
			continue
		}
		if scope == noSecrets && t.HasRefs() {
			omitted = append(omitted, envName)
			continue
		}
		v, err := t.Resolve(func(p config.StringPart) (string, error) {
			if p.Secret == "" {
				return "", errors.New("internal error: an output in an environment variable")
			}
			return value(p.Secret)
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("environment variable %s: %w", envName, err))
			continue
		}
		extra[envName] = v
	}

	if len(errs) > 0 {
		return nil, nil, errors.Join(errs...)
	}

	environ := slices.Clone(r.opts.Environ)
	for _, name := range sortedKeys(extra) {
		environ = append(environ, name+"="+extra[name])
	}

	return environ, omitted, nil
}

// environWithoutSecrets returns the environment of an instance as far as it
// is known before any secret is read: the base environment, and the
// variables of the instance's environment block that use no secret. It also
// returns the variables it left out because they use one.
func (r *secretResolver) environWithoutSecrets(inst *config.Instance) ([]string, []string) {
	environ := slices.Clone(r.opts.Environ)
	var unknown []string
	for _, envName := range sortedKeys(inst.Environment) {
		if _, ok := r.base[envName]; ok {
			continue
		}
		t, err := config.TemplateOf(inst.Environment[envName])
		if err != nil || t.HasRefs() {
			unknown = append(unknown, envName)
			continue
		}
		v, err := t.Resolve(noRefs)
		if err != nil {
			unknown = append(unknown, envName)
			continue
		}
		environ = append(environ, envName+"="+v)
	}

	return environ, unknown
}

// noRefs resolves the references of a template that has none.
func noRefs(config.StringPart) (string, error) { return "", errors.New("no reference") }

// noteEnvironment records that a variable of an instance's environment block
// is taken from the base environment. A value that is the same as the
// configured one, which reads no secret, changes nothing and is left out.
func (r *secretResolver) noteEnvironment(envName string, inst *config.Instance, shell string) {
	if t, err := config.TemplateOf(inst.Environment[envName]); err == nil && !t.HasRefs() {
		if configured, err := t.Resolve(noRefs); err == nil && configured == shell {
			return
		}
	}
	r.use(envName, inst)
}

// noteSecret records that TF_VAR_<name> from the base environment stands in
// for an instance's secret.
func (r *secretResolver) noteSecret(name string, inst *config.Instance, s *config.InstanceSecret) {
	use := r.use("TF_VAR_"+name, inst)
	use.secret = name
	if s == nil {
		return
	}
	key := [2]string{s.Source, s.Key}
	if !slices.Contains(use.keys[key], inst.ID) {
		use.keys[key] = append(use.keys[key], inst.ID)
	}
}

func (r *secretResolver) use(envName string, inst *config.Instance) *shellUse {
	use := r.shell[envName]
	if use == nil {
		use = &shellUse{keys: map[[2]string][]string{}}
		r.shell[envName] = use
	}
	if !slices.Contains(use.instances, inst.ID) {
		use.instances = append(use.instances, inst.ID)
	}

	return use
}

// warnShell warns about the variables of the base environment that were used
// instead of the configuration. Precedence goes to the environment so that CI
// can pass its own secrets, but a variable exported for something else, such
// as AWS_PROFILE, silently points every stack of the run at the same account.
func (r *secretResolver) warnShell(w io.Writer) {
	if len(r.shell) == 0 {
		return
	}

	var lines []string
	for _, name := range sortedKeys(r.shell) {
		use := r.shell[name]
		what := "the environment block"
		if use.secret != "" {
			what = fmt.Sprintf("the secret %q", use.secret)
		}
		lines = append(lines, fmt.Sprintf("  %s, instead of %s of %s", name, what, strings.Join(use.instances, ", ")))
	}
	fmt.Fprintf(w, "Warning: these variables are already set in the environment, so they are used instead of what the configuration gives them:\n%s\nUnset them to use the configuration.\n",
		strings.Join(lines, "\n"))

	// One value cannot be right for a secret that has a different key in
	// each instance, such as a password per env.
	for _, name := range sortedKeys(r.shell) {
		use := r.shell[name]
		if len(use.keys) < 2 {
			continue
		}
		keys := make([][2]string, 0, len(use.keys))
		for key := range use.keys {
			keys = append(keys, key)
		}
		slices.SortFunc(keys, func(a, b [2]string) int {
			return cmp.Or(strings.Compare(a[0], b[0]), strings.Compare(a[1], b[1]))
		})
		var parts []string
		for _, key := range keys {
			parts = append(parts, fmt.Sprintf("%q for %s", key[1], strings.Join(use.keys[key], ", ")))
		}
		fmt.Fprintf(w, "Warning: %s from the environment stands in for the secret %q of %s, although its key differs between them: %s. Unset %s, or run the instances separately.\n",
			name, use.secret, strings.Join(use.instances, ", "), strings.Join(parts, "; "), name)
	}
}

// secretStopDelay is how long a secret command may take to end after a
// signal stopped the run, before it is killed.
const secretStopDelay = 5 * time.Second

// read runs a secret's source command, substituting its key for "$KEY".
func (r *secretResolver) read(ctx context.Context, s *config.InstanceSecret) (string, error) {
	cacheKey := [2]string{s.Source, s.Key}
	if v, ok := r.cache[cacheKey]; ok {
		return v, nil
	}

	source := r.sources[s.Source]
	if source == nil || len(source.Command) == 0 {
		return "", fmt.Errorf("internal error: the secret source %q of secret %q is not declared", s.Source, s.Name)
	}

	args := make([]string, len(source.Command))
	for i, arg := range source.Command {
		args[i] = strings.ReplaceAll(arg, "$KEY", s.Key)
	}

	var stdout strings.Builder
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	// A stopped run asks the command to end, so that one waiting for a
	// password can restore the terminal, and kills it only if it does not.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = secretStopDelay
	cmd.Env = r.opts.Environ
	// Secret managers may ask the user to unlock them, so the command gets
	// the terminal; only its output is captured.
	cmd.Stdin = r.opts.Stdin
	cmd.Stdout = &stdout
	cmd.Stderr = r.opts.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("reading the secret %q with key %q from %q: %w", s.Name, s.Key, s.Source, err)
	}

	// Commands print a trailing newline that is not part of the value.
	v := strings.TrimSuffix(stdout.String(), "\n")
	v = strings.TrimSuffix(v, "\r")
	if v == "" {
		return "", fmt.Errorf("reading the secret %q with key %q from %q returned an empty value", s.Name, s.Key, s.Source)
	}
	r.cache[cacheKey] = v

	return v, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)

	return keys
}
