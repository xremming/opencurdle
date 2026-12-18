package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"

	"github.com/xremming/opencurdle/internal/config"
)

// fakeTofu logs the folder, arguments and secret-carrying environment of
// every call, with saved plans as PLAN<n>, and fails when its folder and
// command, with or without its first argument, match an entry of the
// comma-separated FAIL_ON. "show -json" prints the plan in
// $PLANS/<folder>.json, or an empty plan.
const fakeTofu = `#!/bin/sh
args=$(echo "$*" | sed -E 's#[^ =]*/([0-9]+)\.tfplan#PLAN\1#g')
echo "$(basename "$PWD") $args TF_VAR_token=${TF_VAR_token-} API_KEY=${API_KEY-}" >> "$TOFU_LOG"
IFS=,
for fail in ${FAIL_ON-}; do
  if [ "$(basename "$PWD") $1" = "$fail" ] || [ "$(basename "$PWD") $1 $2" = "$fail" ]; then
    exit 3
  fi
done
unset IFS
if [ "$1 $2" = "show -json" ]; then
  plan="${PLANS-}/$(basename "$PWD").json"
  if [ -f "$plan" ]; then cat "$plan"; else echo '{"format_version":"1.2"}'; fi
elif [ "$1" = show ]; then
  echo "Plan of $(basename "$PWD")."
fi
`

// fakeSecrets logs every key it is asked for and prints a value derived from
// it, except for the keys "missing" and "empty".
const fakeSecrets = `#!/bin/sh
echo "$1" >> "$SECRET_LOG"
case "$1" in
  missing) exit 1 ;;
  empty) exit 0 ;;
esac
echo "value-of-$1"
`

type harness struct {
	t         *testing.T
	dir       string
	cfg       *config.Config
	tofuLog   string
	secretLog string
	environ   []string

	// output is what the last run wrote to its standard output and error.
	output string
}

func newHarness(t *testing.T, src string, extraEnv ...string) *harness {
	t.Helper()

	dir := t.TempDir()
	h := &harness{
		t:         t,
		dir:       dir,
		tofuLog:   filepath.Join(dir, "tofu.log"),
		secretLog: filepath.Join(dir, "secret.log"),
	}
	h.writeScript("tofu", fakeTofu)
	secrets := h.writeScript("secrets", fakeSecrets)

	src = strings.ReplaceAll(src, "SECRETS", secrets)
	if err := os.WriteFile(filepath.Join(dir, "curdle.hcl"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	loader := config.NewLoader()
	cfg, diags := loader.LoadDir(dir)
	if diags.HasErrors() {
		var out strings.Builder
		_ = hcl.NewDiagnosticTextWriter(&out, loader.Files(), 100, false).WriteDiagnostics(diags)
		t.Fatalf("loading failed:\n%s", out.String())
	}
	h.cfg = cfg

	for _, inst := range cfg.Instances {
		if err := os.MkdirAll(filepath.Join(cfg.StacksDir, inst.Dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	h.environ = append([]string{
		"PATH=" + os.Getenv("PATH"),
		"TOFU_LOG=" + h.tofuLog,
		"SECRET_LOG=" + h.secretLog,
	}, extraEnv...)

	return h
}

func (h *harness) writeScript(name, content string) string {
	h.t.Helper()

	p := filepath.Join(h.dir, name)
	if err := os.WriteFile(p, []byte(content), 0o700); err != nil {
		h.t.Fatal(err)
	}

	return p
}

// instances returns the instances with the given IDs, in that order.
func (h *harness) instances(ids ...string) []*config.Instance {
	h.t.Helper()

	var instances []*config.Instance
	for _, id := range ids {
		for _, inst := range h.cfg.Instances {
			if inst.ID == id {
				instances = append(instances, inst)
			}
		}
	}
	if len(instances) != len(ids) {
		h.t.Fatalf("not every instance of %v exists", ids)
	}

	return instances
}

func (h *harness) run(action Action, autoApprove bool, ids ...string) error {
	h.t.Helper()

	instances := h.instances(ids...)
	var out strings.Builder
	_, err := Run(context.Background(), h.cfg, instances, action, Options{
		Executable:  filepath.Join(h.dir, "tofu"),
		AutoApprove: autoApprove,
		Environ:     h.environ,
		Stdout:      &out,
		Stderr:      &out,
	})
	h.output = out.String()

	return err
}

func (h *harness) lines(path string) []string {
	h.t.Helper()

	content, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		h.t.Fatal(err)
	}

	return strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
}

const twoEnvs = `env "dev" {}
env "prod" {
  after = [envs.dev]
}
defaults {
  dir = "${env.id}_${stack.name}"
}
secret_source "fake" {
  command = ["SECRETS", "$KEY"]
}
secret "token" {
  source = secret_source.fake
  key    = "token-${env.id}"
}
secret "shared" {
  source = secret_source.fake
  key    = "shared"
}
required_provider "api" {
  source  = "acme/api"
  version = "1.0"
}

provider "api" {
  token = secret.token
}
stack "app" {
  envs               = [envs.dev, envs.prod]
  providers = [provider.api]

  environment {
    API_KEY = "key:${secret.shared}"
  }
}
stack "slow" {
  envs        = [envs.dev]
  parallelism = false
}
`

func TestPlanRunsInOrderWithSecrets(t *testing.T) {
	h := newHarness(t, twoEnvs)
	if err := h.run(Plan, false, "dev/slow", "dev/app", "prod/app"); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"dev_slow init -input=false TF_VAR_token= API_KEY=",
		"dev_slow plan -input=false -out=PLAN0 -parallelism=1 TF_VAR_token= API_KEY=",
		"dev_slow show -json PLAN0 TF_VAR_token= API_KEY=",
		"dev_app init -input=false TF_VAR_token=value-of-token-dev API_KEY=key:value-of-shared",
		"dev_app plan -input=false -out=PLAN1 TF_VAR_token=value-of-token-dev API_KEY=key:value-of-shared",
		"dev_app show -json PLAN1 TF_VAR_token=value-of-token-dev API_KEY=key:value-of-shared",
		"prod_app init -input=false TF_VAR_token=value-of-token-prod API_KEY=key:value-of-shared",
		"prod_app plan -input=false -out=PLAN2 TF_VAR_token=value-of-token-prod API_KEY=key:value-of-shared",
		"prod_app show -json PLAN2 TF_VAR_token=value-of-token-prod API_KEY=key:value-of-shared",
	}
	if diff := cmp.Diff(want, h.lines(h.tofuLog)); diff != "" {
		t.Errorf("tofu calls (-want +got):\n%s", diff)
	}

	// The shared secret has the same key in both envs, so it is read once.
	if diff := cmp.Diff([]string{"token-dev", "shared", "token-prod"}, h.lines(h.secretLog)); diff != "" {
		t.Errorf("secret reads (-want +got):\n%s", diff)
	}
}

func TestEnvironmentWins(t *testing.T) {
	h := newHarness(t, twoEnvs, "TF_VAR_token=from-ci", "API_KEY=ci-key")
	if err := h.run(Plan, false, "dev/app"); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"dev_app init -input=false TF_VAR_token=from-ci API_KEY=ci-key",
		"dev_app plan -input=false -out=PLAN0 TF_VAR_token=from-ci API_KEY=ci-key",
		"dev_app show -json PLAN0 TF_VAR_token=from-ci API_KEY=ci-key",
	}
	if diff := cmp.Diff(want, h.lines(h.tofuLog)); diff != "" {
		t.Errorf("tofu calls (-want +got):\n%s", diff)
	}
	if reads := h.lines(h.secretLog); len(reads) != 0 {
		t.Errorf("secrets were read although the environment had them: %v", reads)
	}

	// The variables that override the configuration are named, since an
	// exported variable can point a stack at the wrong account.
	warning := "Warning: these variables are already set in the environment, so they are used instead of what the configuration gives them:\n" +
		"  API_KEY, instead of the environment block of dev/app\n" +
		"  TF_VAR_token, instead of the secret \"token\" of dev/app\n" +
		"Unset them to use the configuration.\n"
	if strings.Count(h.output, "Warning:") != 1 || !strings.Contains(h.output, warning) {
		t.Errorf("output does not warn once about the environment:\n%s", h.output)
	}
}

func TestEnvironmentWarnings(t *testing.T) {
	const src = `env "dev" {}
env "prod" {}
defaults {
  dir = "${env.id}_${stack.name}"
}
secret_source "fake" {
  command = ["SECRETS", "$KEY"]
}
secret "token" {
  source = secret_source.fake
  key    = "token-${env.id}"
}
secret "shared" {
  source = secret_source.fake
  key    = "shared"
}
stack "app" {
  envs = [envs.dev, envs.prod]

  environment {
    AWS_PROFILE = env.id
    REGION      = "eu-north-1"
    API_KEY     = "key:${secret.token}"
    SHARED      = secret.shared
  }
}
`
	tests := []struct {
		name string
		env  []string
		ids  []string
		// want lists the lines of the warnings, or none.
		want []string
	}{
		{
			name: "no overrides",
			ids:  []string{"dev/app", "prod/app"},
		},
		{
			// A variable with the configured value changes nothing.
			name: "same value",
			env:  []string{"REGION=eu-north-1"},
			ids:  []string{"dev/app", "prod/app"},
		},
		{
			// prod/app is configured with the profile it gets anyway.
			name: "profile",
			env:  []string{"AWS_PROFILE=prod", "REGION=us-east-1"},
			ids:  []string{"dev/app", "prod/app"},
			want: []string{
				"Warning: these variables are already set in the environment, so they are used instead of what the configuration gives them:",
				"  AWS_PROFILE, instead of the environment block of dev/app",
				"  REGION, instead of the environment block of dev/app, prod/app",
				"Unset them to use the configuration.",
			},
		},
		{
			// One value cannot be both envs' token, but the shared secret
			// has the same key everywhere.
			name: "secret with different keys",
			env:  []string{"TF_VAR_token=from-shell", "TF_VAR_shared=from-shell"},
			ids:  []string{"dev/app", "prod/app"},
			want: []string{
				"Warning: these variables are already set in the environment, so they are used instead of what the configuration gives them:",
				"  TF_VAR_shared, instead of the secret \"shared\" of dev/app, prod/app",
				"  TF_VAR_token, instead of the secret \"token\" of dev/app, prod/app",
				"Unset them to use the configuration.",
				"Warning: TF_VAR_token from the environment stands in for the secret \"token\" of dev/app, prod/app, although its key differs between them: \"token-dev\" for dev/app; \"token-prod\" for prod/app. Unset TF_VAR_token, or run the instances separately.",
			},
		},
		{
			name: "secret of one instance",
			env:  []string{"TF_VAR_token=from-shell"},
			ids:  []string{"dev/app"},
			want: []string{
				"Warning: these variables are already set in the environment, so they are used instead of what the configuration gives them:",
				"  TF_VAR_token, instead of the secret \"token\" of dev/app",
				"Unset them to use the configuration.",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, src, tt.env...)
			if err := h.run(Plan, false, tt.ids...); err != nil {
				t.Fatal(err)
			}

			// The warnings come first, before the output of the tool,
			// which starts with an empty line.
			var got []string
			if before, _, _ := strings.Cut(h.output, "\n\n"); strings.HasPrefix(before, "Warning:") {
				got = strings.Split(before, "\n")
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("warnings (-want +got):\n%s", diff)
			}
		})
	}
}

func TestTFVarFeedsEnvironmentUses(t *testing.T) {
	h := newHarness(t, twoEnvs, "TF_VAR_shared=from-ci")
	if err := h.run(Plan, false, "dev/app"); err != nil {
		t.Fatal(err)
	}

	if got := h.lines(h.tofuLog); len(got) != 3 || !strings.HasSuffix(got[0], "API_KEY=key:from-ci") {
		t.Errorf("tofu calls = %v", got)
	}
	if diff := cmp.Diff([]string{"token-dev"}, h.lines(h.secretLog)); diff != "" {
		t.Errorf("secret reads (-want +got):\n%s", diff)
	}
}

func TestInitSecrets(t *testing.T) {
	initRun := func(h *harness, opts Options) string {
		var out strings.Builder
		opts.Executable = filepath.Join(h.dir, "tofu")
		opts.Environ = h.environ
		opts.Stdout, opts.Stderr = &out, &out
		if _, err := Run(context.Background(), h.cfg, h.instances("dev/app", "dev/slow"), Init, opts); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}

	// Init never configures providers, so the provider's token is not read,
	// but the environment variable's secret is, since it can carry backend
	// credentials.
	h := newHarness(t, twoEnvs)
	initRun(h, Options{Upgrade: true})
	want := []string{
		"dev_app init -input=false -upgrade TF_VAR_token= API_KEY=key:value-of-shared",
		"dev_slow init -input=false -upgrade TF_VAR_token= API_KEY=",
	}
	if diff := cmp.Diff(want, h.lines(h.tofuLog)); diff != "" {
		t.Errorf("tofu calls (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"shared"}, h.lines(h.secretLog)); diff != "" {
		t.Errorf("secret reads (-want +got):\n%s", diff)
	}

	// Without a backend, init reads no secrets at all and says which
	// environment variables it leaves out.
	h = newHarness(t, twoEnvs)
	out := initRun(h, Options{NoBackend: true})
	want = []string{
		"dev_app init -input=false -backend=false TF_VAR_token= API_KEY=",
		"dev_slow init -input=false -backend=false TF_VAR_token= API_KEY=",
	}
	if diff := cmp.Diff(want, h.lines(h.tofuLog)); diff != "" {
		t.Errorf("tofu calls (-want +got):\n%s", diff)
	}
	if reads := h.lines(h.secretLog); len(reads) != 0 {
		t.Errorf("secrets were read without a backend: %v", reads)
	}
	if !strings.Contains(out, "these environment variables, which use secrets, are not set:\n  dev/app: API_KEY\n") {
		t.Errorf("output = %q", out)
	}

	// A value the environment already has is still passed on.
	h = newHarness(t, twoEnvs, "API_KEY=from-ci")
	out = initRun(h, Options{NoBackend: true})
	if got := h.lines(h.tofuLog); len(got) != 2 || !strings.HasSuffix(got[0], "API_KEY=from-ci") {
		t.Errorf("tofu calls = %v", got)
	}
	if strings.Contains(out, "Note:") {
		t.Errorf("output = %q", out)
	}
}

func TestSecretFailuresStopBeforeOpenTofu(t *testing.T) {
	for _, key := range []string{"missing", "empty"} {
		t.Run(key, func(t *testing.T) {
			src := strings.Replace(twoEnvs, `key    = "token-${env.id}"`, `key    = env.id == "prod" ? "`+key+`" : "token-dev"`, 1)
			h := newHarness(t, src)

			err := h.run(Plan, false, "dev/app", "prod/app")
			if err == nil || !strings.Contains(err.Error(), "prod/app") || !strings.Contains(err.Error(), `"token"`) {
				t.Errorf("error = %v", err)
			}
			if calls := h.lines(h.tofuLog); len(calls) != 0 {
				t.Errorf("OpenTofu ran before secrets were read: %v", calls)
			}
		})
	}
}

func TestApplyStopsAtFirstFailure(t *testing.T) {
	h := newHarness(t, twoEnvs, "FAIL_ON=dev_app apply")

	err := h.run(Apply, true, "dev/slow", "dev/app", "prod/app")
	if err == nil || err.Error() != "stack instance dev/app: tofu apply: exit status 3" {
		t.Errorf("error = %v", err)
	}
	if got := h.lines(h.tofuLog); len(got) != 4 {
		t.Errorf("tofu calls after the failure: %v", got)
	}

	// The error says how far each instance got.
	var runErr *RunError
	if !errors.As(err, &runErr) {
		t.Fatalf("error %v is not a *RunError", err)
	}
	want := []InstanceOutcome{
		{ID: "dev/slow", Status: Completed},
		{ID: "dev/app", Status: Failed, Err: runErr.Err},
		{ID: "prod/app", Status: NotRun},
	}
	if diff := cmp.Diff(want, runErr.Instances, cmpopts.EquateErrors()); diff != "" {
		t.Errorf("outcomes (-want +got):\n%s", diff)
	}
}

func TestStoppedRunOutcomes(t *testing.T) {
	// A run that stops between the steps of an instance has started it,
	// but not completed it.
	release := filepath.Join(t.TempDir(), "release")
	h := newHarness(t, signalStacks, "RELEASE="+release, "SLOW_STEP=init")
	h.writeScript("tofu", signalTofu)

	sigs := make(chan os.Signal)
	done := make(chan outcome, 1)
	go func() {
		results, err := Run(context.Background(), h.cfg, h.instances("dev/first", "dev/slow", "dev/app"), Apply, Options{
			Executable: filepath.Join(h.dir, "tofu"),
			Environ:    h.environ,
			Stdout:     &strings.Builder{},
			Stderr:     &strings.Builder{},
			Signals:    sigs,
		})
		done <- outcome{results, err}
	}()
	waitForLine(t, h.tofuLog, "dev_slow init started")
	sigs <- os.Interrupt
	// A second send returns once the run has recorded the first signal,
	// so the step cannot end before it.
	sigs <- os.Interrupt
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	run := awaitRun(t, done, release)
	var runErr *RunError
	if !errors.As(run.err, &runErr) {
		t.Fatalf("error %v is not a *RunError", run.err)
	}
	want := []InstanceOutcome{
		{ID: "dev/first", Status: Completed},
		{ID: "dev/slow", Status: Stopped},
		{ID: "dev/app", Status: NotRun},
	}
	if diff := cmp.Diff(want, runErr.Instances); diff != "" {
		t.Errorf("outcomes (-want +got):\n%s", diff)
	}
	if got, want := runErr.Error(), "stopped before running dev/slow, because OpenCurdle received interrupt"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
}

func TestPlanGoesOnAfterFailure(t *testing.T) {
	h := newHarness(t, twoEnvs, "FAIL_ON=dev_app plan")

	results, err := Run(context.Background(), h.cfg, h.instances("dev/app", "prod/app"), Plan, Options{
		Executable: filepath.Join(h.dir, "tofu"),
		Environ:    h.environ,
		Stdout:     &strings.Builder{},
		Stderr:     &strings.Builder{},
	})
	if err == nil || err.Error() != "planning failed for dev/app" {
		t.Errorf("error = %v", err)
	}
	if len(results) != 2 || results[0].Status != PlanFailed || results[1].Status != Planned {
		t.Fatalf("results = %+v", results)
	}
	if got := results[0].Err; got == nil || !strings.Contains(got.Error(), "dev/app: tofu plan: exit status 3") {
		t.Errorf("error of dev/app = %v", got)
	}
}

func TestPlanText(t *testing.T) {
	plans := t.TempDir()
	if err := os.WriteFile(filepath.Join(plans, "dev_app.json"), []byte(`{"resource_changes": [{"address": "a.b", "mode": "managed", "change": {"actions": ["create"]}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, twoEnvs, "PLANS="+plans)

	results, err := Run(context.Background(), h.cfg, h.instances("dev/slow", "dev/app"), Plan, Options{
		Executable: filepath.Join(h.dir, "tofu"),
		Environ:    h.environ,
		Stdout:     &strings.Builder{},
		Stderr:     &strings.Builder{},
		PlanText:   true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Only the plan with changes is shown for people.
	var shows []string
	for _, call := range h.lines(h.tofuLog) {
		if strings.Contains(call, " show ") {
			shows = append(shows, strings.Join(strings.Fields(call)[:4], " "))
		}
	}
	want := []string{"dev_slow show -json PLAN0", "dev_app show -json PLAN1", "dev_app show -no-color PLAN1"}
	if diff := cmp.Diff(want, shows); diff != "" {
		t.Errorf("show calls (-want +got):\n%s", diff)
	}
	if results[0].Text != "" || results[1].Text != "Plan of dev_app.\n" {
		t.Errorf("texts = %q, %q", results[0].Text, results[1].Text)
	}
}

func TestShowFails(t *testing.T) {
	h := newHarness(t, twoEnvs, "FAIL_ON=dev_app show")
	// Messages name the tool by its command, whatever the binary is called.
	h.writeScript("tofu-1.9", fakeTofu)

	results, err := Run(context.Background(), h.cfg, h.instances("dev/app", "prod/app"), Plan, Options{
		Executable: filepath.Join(h.dir, "tofu-1.9"),
		Environ:    h.environ,
		Stdout:     &strings.Builder{},
		Stderr:     &strings.Builder{},
	})
	if err == nil || err.Error() != "planning failed for dev/app" {
		t.Errorf("error = %v", err)
	}
	if len(results) != 2 || results[0].Status != PlanFailed || results[1].Status != Planned {
		t.Fatalf("results = %+v", results)
	}
	if got, want := fmt.Sprint(results[0].Err), "stack instance dev/app: tofu show: exit status 3"; got != want {
		t.Errorf("error of dev/app = %q, want %q", got, want)
	}
}

func TestShowTextFails(t *testing.T) {
	plans := t.TempDir()
	if err := os.WriteFile(filepath.Join(plans, "dev_app.json"), []byte(`{"resource_changes": [{"address": "a.b", "mode": "managed", "change": {"actions": ["create"]}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, twoEnvs, "PLANS="+plans, "FAIL_ON=dev_app show -no-color")

	results, err := Run(context.Background(), h.cfg, h.instances("dev/app", "prod/app"), Plan, Options{
		Executable: filepath.Join(h.dir, "tofu"),
		Environ:    h.environ,
		Stdout:     &strings.Builder{},
		Stderr:     &strings.Builder{},
		PlanText:   true,
	})
	if err == nil || err.Error() != "planning failed for dev/app" {
		t.Errorf("error = %v", err)
	}
	if len(results) != 2 || results[0].Status != PlanFailed || results[1].Status != Planned {
		t.Fatalf("results = %+v", results)
	}
	if got, want := fmt.Sprint(results[0].Err), "stack instance dev/app: tofu show: exit status 3"; got != want {
		t.Errorf("error of dev/app = %q, want %q", got, want)
	}
}

func TestToolDoesNotStart(t *testing.T) {
	h := newHarness(t, twoEnvs)
	// The file is executable, but not a program.
	h.writeScript("tofu", "not a program\n")

	err := h.run(Init, false, "dev/slow")
	if err == nil || !strings.Contains(err.Error(), "stack instance dev/slow: tofu init: ") {
		t.Errorf("error = %v", err)
	}
}

func TestPluginCacheCannotBeCreated(t *testing.T) {
	h := newHarness(t, twoEnvs)
	file := h.writeScript("file", "")
	h.cfg.Tool.PluginCacheDir = filepath.Join(file, "cache")

	// The cache is only an optimisation, so the run goes on without it.
	if err := h.run(Init, false, "dev/slow"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.output, "Warning: cannot create the provider plugin cache: ") ||
		!strings.Contains(h.output, ". OpenTofu runs without it.\n") {
		t.Errorf("output = %q", h.output)
	}
	if calls := h.lines(h.tofuLog); len(calls) != 1 {
		t.Errorf("tofu calls = %v", calls)
	}
}

// Loading the configuration checks that every secret is declared, with a
// declared source, so the runner reports either missing as a bug.
func TestUndeclaredSecret(t *testing.T) {
	h := newHarness(t, twoEnvs)
	for _, inst := range h.cfg.Instances {
		inst.Secrets = slices.DeleteFunc(inst.Secrets, func(s *config.InstanceSecret) bool { return s.Name == "shared" })
	}
	err := h.run(Init, false, "dev/app")
	if want := `environment variable API_KEY: internal error: the secret "shared" is not declared for this instance`; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("error = %v, want %q", err, want)
	}

	h = newHarness(t, twoEnvs)
	h.cfg.SecretSources = nil
	err = h.run(Init, false, "dev/app")
	if want := `internal error: the secret source "fake" of secret "shared" is not declared`; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("error = %v, want %q", err, want)
	}
	if calls := h.lines(h.tofuLog); len(calls) != 0 {
		t.Errorf("OpenTofu ran: %v", calls)
	}
}

func TestApplyArguments(t *testing.T) {
	h := newHarness(t, twoEnvs)
	if err := h.run(Apply, false, "dev/slow"); err != nil {
		t.Fatal(err)
	}
	if err := h.run(Apply, true, "dev/slow"); err != nil {
		t.Fatal(err)
	}

	got := h.lines(h.tofuLog)
	want := []string{
		"dev_slow init -input=false TF_VAR_token= API_KEY=",
		"dev_slow apply -parallelism=1 TF_VAR_token= API_KEY=",
		"dev_slow init -input=false TF_VAR_token= API_KEY=",
		"dev_slow apply -input=false -auto-approve -parallelism=1 TF_VAR_token= API_KEY=",
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("tofu calls (-want +got):\n%s", diff)
	}
}

func TestInitArguments(t *testing.T) {
	tests := []struct {
		name string
		opts Options
		want string
	}{
		{"plain", Options{}, "init -input=false"},
		{"reconfigure", Options{Reconfigure: true}, "init -input=false -reconfigure"},
		// The tool asks before copying state, which -input=false would
		// refuse.
		{"migrate state", Options{MigrateState: true}, "init -migrate-state"},
		{"force copy", Options{ForceCopy: true}, "init -input=false -migrate-state -force-copy"},
		{"migrate state and force copy", Options{MigrateState: true, ForceCopy: true}, "init -input=false -migrate-state -force-copy"},
		{"read-only lock file", Options{Lockfile: "readonly", NoBackend: true}, "init -input=false -backend=false -lockfile=readonly"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, twoEnvs)
			tt.opts.Executable = filepath.Join(h.dir, "tofu")
			tt.opts.Environ = h.environ
			tt.opts.Stdout, tt.opts.Stderr = &strings.Builder{}, &strings.Builder{}
			if _, err := Run(context.Background(), h.cfg, h.instances("dev/slow"), Init, tt.opts); err != nil {
				t.Fatal(err)
			}
			want := []string{"dev_slow " + tt.want + " TF_VAR_token= API_KEY="}
			if diff := cmp.Diff(want, h.lines(h.tofuLog)); diff != "" {
				t.Errorf("tofu calls (-want +got):\n%s", diff)
			}
		})
	}

	// The other init flags are init's own, but plan and apply keep a
	// read-only lock file too, so that CI can check it in the same run.
	// Providers lock exists to change it.
	for action, want := range map[Action]string{
		Plan:          "init -input=false -lockfile=readonly",
		Apply:         "init -input=false -lockfile=readonly",
		ProvidersLock: "init -input=false -backend=false",
	} {
		h := newHarness(t, twoEnvs)
		_, err := Run(context.Background(), h.cfg, h.instances("dev/slow"), action, Options{
			Executable:   filepath.Join(h.dir, "tofu"),
			Environ:      h.environ,
			Stdout:       &strings.Builder{},
			Stderr:       &strings.Builder{},
			AutoApprove:  true,
			MigrateState: true,
			Lockfile:     "readonly",
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := h.lines(h.tofuLog); len(got) == 0 || got[0] != "dev_slow "+want+" TF_VAR_token= API_KEY=" {
			t.Errorf("%s: tofu calls = %v", action, got)
		}
	}
}

func TestProvidersLock(t *testing.T) {
	lock := func(h *harness, ids ...string) error {
		_, err := Run(context.Background(), h.cfg, h.instances(ids...), ProvidersLock, Options{
			Executable: filepath.Join(h.dir, "tofu"),
			Environ:    h.environ,
			Stdout:     &strings.Builder{},
			Stderr:     &strings.Builder{},
			Platforms:  []string{"linux_amd64", "darwin_arm64"},
		})
		return err
	}

	// Modules are installed without a backend first, and no secret is read,
	// not even the one of the environment variable.
	h := newHarness(t, twoEnvs)
	if err := lock(h, "dev/app", "dev/slow"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"dev_app init -input=false -backend=false TF_VAR_token= API_KEY=",
		"dev_app providers lock -platform=linux_amd64 -platform=darwin_arm64 TF_VAR_token= API_KEY=",
		"dev_slow init -input=false -backend=false TF_VAR_token= API_KEY=",
		"dev_slow providers lock -platform=linux_amd64 -platform=darwin_arm64 TF_VAR_token= API_KEY=",
	}
	if diff := cmp.Diff(want, h.lines(h.tofuLog)); diff != "" {
		t.Errorf("tofu calls (-want +got):\n%s", diff)
	}
	if reads := h.lines(h.secretLog); len(reads) != 0 {
		t.Errorf("secrets were read: %v", reads)
	}

	// Like init, it goes on after a failure, since it changes no state.
	h = newHarness(t, twoEnvs, "FAIL_ON=dev_app providers")
	err := lock(h, "dev/app", "dev/slow")
	if err == nil || err.Error() != "stack instance dev/app: tofu providers lock: exit status 3" {
		t.Errorf("error = %v", err)
	}
	if got := h.lines(h.tofuLog); len(got) != 4 {
		t.Errorf("tofu calls: %v", got)
	}
}

func TestInitGoesOnAfterFailures(t *testing.T) {
	run := func(h *harness, opts Options) error {
		opts.Executable = filepath.Join(h.dir, "tofu")
		opts.Environ = h.environ
		opts.Stdout = &strings.Builder{}
		opts.Stderr = &strings.Builder{}
		_, err := Run(context.Background(), h.cfg, h.instances("dev/app", "dev/slow", "prod/app"), Init, opts)
		return err
	}

	// Init changes no state, so every failure shows in one run.
	h := newHarness(t, twoEnvs, "FAIL_ON=dev_app init,prod_app init")
	err := run(h, Options{})
	if err == nil || err.Error() != "init failed for dev/app, prod/app" {
		t.Errorf("error = %v", err)
	}
	if got := h.lines(h.tofuLog); len(got) != 3 {
		t.Errorf("tofu calls: %v", got)
	}
	runErr, ok := errors.AsType[*RunError](err)
	if !ok {
		t.Fatalf("error %v is not a *RunError", err)
	}
	var statuses []RunStatus
	for _, o := range runErr.Instances {
		statuses = append(statuses, o.Status)
	}
	if diff := cmp.Diff([]RunStatus{Failed, Completed, Failed}, statuses); diff != "" {
		t.Errorf("statuses (-want +got):\n%s", diff)
	}

	// Migrating state moves it, so a failure stops the run.
	for _, opts := range []Options{{MigrateState: true}, {ForceCopy: true}} {
		h = newHarness(t, twoEnvs, "FAIL_ON=dev_app init")
		err = run(h, opts)
		if err == nil || err.Error() != "stack instance dev/app: tofu init: exit status 3" {
			t.Errorf("%+v: error = %v", opts, err)
		}
		if got := h.lines(h.tofuLog); len(got) != 1 {
			t.Errorf("%+v: tofu calls after the failure: %v", opts, got)
		}
	}
}

func TestLockTimeout(t *testing.T) {
	h := newHarness(t, twoEnvs)
	for _, action := range []Action{Plan, Apply} {
		_, err := Run(context.Background(), h.cfg, h.instances("dev/slow"), action, Options{
			Executable:  filepath.Join(h.dir, "tofu"),
			Environ:     h.environ,
			Stdout:      &strings.Builder{},
			Stderr:      &strings.Builder{},
			AutoApprove: true,
			LockTimeout: "5m",
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	want := []string{
		"dev_slow init -input=false TF_VAR_token= API_KEY=",
		"dev_slow plan -input=false -lock-timeout=5m -out=PLAN0 -parallelism=1 TF_VAR_token= API_KEY=",
		"dev_slow show -json PLAN0 TF_VAR_token= API_KEY=",
		"dev_slow init -input=false TF_VAR_token= API_KEY=",
		"dev_slow apply -input=false -auto-approve -lock-timeout=5m -parallelism=1 TF_VAR_token= API_KEY=",
	}
	if diff := cmp.Diff(want, h.lines(h.tofuLog)); diff != "" {
		t.Errorf("tofu calls (-want +got):\n%s", diff)
	}
}

func TestForceUnlock(t *testing.T) {
	unlock := func(h *harness, force bool) {
		_, err := Run(context.Background(), h.cfg, h.instances("dev/app"), ForceUnlock, Options{
			Executable: filepath.Join(h.dir, "tofu"),
			Environ:    h.environ,
			Stdout:     &strings.Builder{},
			Stderr:     &strings.Builder{},
			LockID:     "1d2e3f",
			Force:      force,
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	// Like init, it reads the secret of the environment variable, which can
	// carry backend credentials, but not the provider's.
	h := newHarness(t, twoEnvs)
	unlock(h, false)
	unlock(h, true)
	want := []string{
		"dev_app init -input=false TF_VAR_token= API_KEY=key:value-of-shared",
		"dev_app force-unlock 1d2e3f TF_VAR_token= API_KEY=key:value-of-shared",
		"dev_app init -input=false TF_VAR_token= API_KEY=key:value-of-shared",
		"dev_app force-unlock -force 1d2e3f TF_VAR_token= API_KEY=key:value-of-shared",
	}
	if diff := cmp.Diff(want, h.lines(h.tofuLog)); diff != "" {
		t.Errorf("tofu calls (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"shared", "shared"}, h.lines(h.secretLog)); diff != "" {
		t.Errorf("secret reads (-want +got):\n%s", diff)
	}
}

func TestCancelledRunStartsNothing(t *testing.T) {
	h := newHarness(t, twoEnvs)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := Run(ctx, h.cfg, h.cfg.Instances[:1], Plan, Options{
		Executable: filepath.Join(h.dir, "tofu"),
		Environ:    h.environ,
		Stdout:     &strings.Builder{},
		Stderr:     &strings.Builder{},
	})
	if err == nil {
		t.Error("expected an error")
	}
	if calls := h.lines(h.tofuLog); len(calls) != 0 {
		t.Errorf("tofu ran after cancellation: %v", calls)
	}
}

// Configuration loading checks every placeholder, so the runner reports a
// malformed one in the environment as a bug in OpenCurdle, before OpenTofu
// starts.
func TestMalformedPlaceholderInEnvironment(t *testing.T) {
	h := newHarness(t, twoEnvs)
	for _, inst := range h.cfg.Instances {
		if inst.ID == "dev/app" {
			inst.Environment["API_KEY"] = cty.StringVal(strings.ToUpper(config.SecretPlaceholder("shared")))
		}
	}

	err := h.run(Init, false, "dev/app")
	if err == nil || !strings.Contains(err.Error(), "environment variable API_KEY: internal error") {
		t.Errorf("error = %v", err)
	}
	if calls := h.lines(h.tofuLog); len(calls) != 0 {
		t.Errorf("OpenTofu ran: %v", calls)
	}
}

func TestRelativeTofuPath(t *testing.T) {
	h := newHarness(t, twoEnvs)
	t.Chdir(h.dir)

	_, err := Run(context.Background(), h.cfg, h.cfg.Instances[:1], Init, Options{
		Executable: "./tofu",
		Environ:    h.environ,
		Stdout:     &strings.Builder{},
		Stderr:     &strings.Builder{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls := h.lines(h.tofuLog); len(calls) != 1 {
		t.Errorf("tofu calls = %v", calls)
	}
}

func TestMissingTofu(t *testing.T) {
	h := newHarness(t, twoEnvs)

	_, err := Run(context.Background(), h.cfg, h.cfg.Instances[:1], Init, Options{
		Executable: filepath.Join(h.dir, "does-not-exist"),
		Environ:    h.environ,
	})
	if err == nil || !strings.Contains(err.Error(), "cannot find OpenTofu") {
		t.Errorf("error = %v", err)
	}
}

func TestTerraform(t *testing.T) {
	h := newHarness(t, "terraform {}\n"+twoEnvs)
	h.writeScript("terraform", fakeTofu)
	// The tool's command is looked up in PATH, which OpenCurdle reads from
	// its own environment.
	t.Setenv("PATH", h.dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	var out strings.Builder
	_, err := Run(context.Background(), h.cfg, h.cfg.Instances[:1], Init, Options{
		Environ: h.environ,
		Stdout:  &out,
		Stderr:  &out,
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls := h.lines(h.tofuLog); len(calls) != 1 {
		t.Errorf("terraform calls = %v", calls)
	}
	if !strings.Contains(out.String(), `Running "terraform init -input=false" for dev/app`) {
		t.Errorf("output = %q", out.String())
	}

	_, err = Run(context.Background(), h.cfg, h.cfg.Instances[:1], Init, Options{
		Executable: filepath.Join(h.dir, "does-not-exist"),
		Environ:    h.environ,
	})
	if err == nil || !strings.Contains(err.Error(), "cannot find Terraform") {
		t.Errorf("error = %v", err)
	}
}

func TestPlanNotesReadsWithinRun(t *testing.T) {
	h := newHarness(t, `env "dev" {}
defaults {
  dir = stack.name
}
stack "database" {
  envs = [envs.dev]
}
stack "api" {
  envs  = [envs.dev]
  needs = [stacks.database]
  app {
    source = "./apps/api"
    name   = needs.database.name
  }
}
`)
	plan := func(action Action, ids ...string) string {
		var instances []*config.Instance
		for _, id := range ids {
			for _, inst := range h.cfg.Instances {
				if inst.ID == id {
					instances = append(instances, inst)
				}
			}
		}
		var out strings.Builder
		_, err := Run(context.Background(), h.cfg, instances, action, Options{
			Executable: filepath.Join(h.dir, "tofu"),
			Environ:    h.environ,
			Stdout:     &out,
			Stderr:     &out,
		})
		if err != nil {
			t.Fatal(err)
		}
		return out.String()
	}

	out := plan(Plan, "dev/database", "dev/api")
	if !strings.Contains(out, "Note: some stack instances read outputs of other instances in this plan:\n  dev/api reads outputs of dev/database.\n") ||
		!strings.Contains(out, "OpenTofu reads those outputs from the current state") {
		t.Errorf("output = %q", out)
	}
	for name, out := range map[string]string{
		"only the reader": plan(Plan, "dev/api"),
		"apply":           plan(Apply, "dev/database", "dev/api"),
	} {
		if strings.Contains(out, "Note:") {
			t.Errorf("%s: output = %q", name, out)
		}
	}
}

// signalTofu logs every call. In the folder dev_slow, the command
// $SLOW_STEP logs when it starts, finishes or receives a signal, and waits
// for $RELEASE to exist before it finishes, so that a test can signal it.
// A signal ends it, unless $IGNORE_SIGNALS is set.
const signalTofu = `#!/bin/sh
folder=$(basename "$PWD")
if [ "$folder $1" != "dev_slow ${SLOW_STEP-}" ]; then
  echo "$folder $1" >> "$TOFU_LOG"
  if [ "$1" = show ]; then echo '{}'; fi
  exit 0
fi
trap 'echo "$folder $1 got INT" >> "$TOFU_LOG"; [ -n "${IGNORE_SIGNALS-}" ] || exit 130' INT
trap 'echo "$folder $1 got TERM" >> "$TOFU_LOG"; [ -n "${IGNORE_SIGNALS-}" ] || exit 143' TERM
echo "$folder $1 started" >> "$TOFU_LOG"
while [ ! -f "$RELEASE" ]; do sleep 0.01; done
echo "$folder $1 finished" >> "$TOFU_LOG"
if [ "$1" = show ]; then echo '{}'; fi
`

// signalStacks has dev/app, which needs dev/slow, and dev/first, which
// needs nothing.
const signalStacks = `env "dev" {}
defaults {
  dir = "${env.id}_${stack.name}"
}
stack "first" {
  envs = [envs.dev]
}
stack "slow" {
  envs = [envs.dev]
}
stack "app" {
  envs  = [envs.dev]
  needs = [stacks.slow]
}
`

func TestSignals(t *testing.T) {
	tests := []struct {
		name             string
		action           Action
		ids              []string
		slowStep         string
		signal           os.Signal
		forwardInterrupt bool
		// ignore makes the slow step carry on after the signal.
		ignore  bool
		want    []string
		wantErr string
		// statuses are the statuses of a plan run's instances.
		statuses []PlanStatus
	}{
		{
			// The terminal delivers Ctrl-C to OpenTofu itself, so the step
			// finishes and the run stops before the next one.
			name:     "interrupt",
			action:   Plan,
			ids:      []string{"dev/slow", "dev/app"},
			slowStep: "init",
			signal:   os.Interrupt,
			want:     []string{"dev_slow init started", "dev_slow init finished"},
			wantErr:  "stopped before running dev/slow, because OpenCurdle received interrupt",
			statuses: []PlanStatus{NotPlanned, NotPlanned},
		},
		{
			name:     "terminate",
			action:   Plan,
			ids:      []string{"dev/slow", "dev/app"},
			slowStep: "init",
			signal:   syscall.SIGTERM,
			want:     []string{"dev_slow init started", "dev_slow init got TERM"},
			wantErr:  "stack instance dev/slow: tofu init: exit status 143",
			statuses: []PlanStatus{PlanFailed, NotPlanned},
		},
		{
			// Outside a terminal, nothing else delivers the interrupt to
			// OpenTofu.
			name:             "interrupt without a terminal",
			action:           Plan,
			ids:              []string{"dev/slow", "dev/app"},
			slowStep:         "init",
			signal:           os.Interrupt,
			forwardInterrupt: true,
			want:             []string{"dev_slow init started", "dev_slow init got INT"},
			wantErr:          "stack instance dev/slow: tofu init: exit status 130",
			statuses:         []PlanStatus{PlanFailed, NotPlanned},
		},
		{
			// A plan that ends successfully after a signal is not read: a
			// "show" would get the signal at once and fail.
			name:     "terminate before reading a plan",
			action:   Plan,
			ids:      []string{"dev/slow", "dev/app"},
			slowStep: "plan",
			signal:   syscall.SIGTERM,
			ignore:   true,
			want:     []string{"dev_slow init", "dev_slow plan started", "dev_slow plan got TERM", "dev_slow plan finished"},
			wantErr:  "stopped before reading the plan of dev/slow, because OpenCurdle received terminated",
			statuses: []PlanStatus{NotPlanned, NotPlanned},
		},
		{
			// A signal during the last step of a run stops nothing, but the
			// run must not succeed as if it had not come.
			name:     "interrupt during the last step",
			action:   Init,
			ids:      []string{"dev/first", "dev/slow"},
			slowStep: "init",
			signal:   os.Interrupt,
			want:     []string{"dev_first init", "dev_slow init started", "dev_slow init finished"},
			wantErr:  "OpenCurdle received interrupt while running dev/slow",
		},
		{
			name:     "interrupt during the last step of a plan",
			action:   Plan,
			ids:      []string{"dev/first", "dev/slow"},
			slowStep: "show",
			signal:   os.Interrupt,
			want: []string{
				"dev_first init", "dev_first plan", "dev_first show",
				"dev_slow init", "dev_slow plan", "dev_slow show started", "dev_slow show finished",
			},
			wantErr:  "OpenCurdle received interrupt while running dev/slow",
			statuses: []PlanStatus{Planned, Planned},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			release := filepath.Join(t.TempDir(), "release")
			env := []string{"RELEASE=" + release, "SLOW_STEP=" + tt.slowStep}
			if tt.ignore {
				env = append(env, "IGNORE_SIGNALS=1")
			}
			h := newHarness(t, signalStacks, env...)
			h.writeScript("tofu", signalTofu)

			// The channel is unbuffered, so that a send returns only once
			// the run has taken the signal.
			sigs := make(chan os.Signal)
			done := make(chan outcome, 1)
			go func() {
				results, err := Run(context.Background(), h.cfg, h.instances(tt.ids...), tt.action, Options{
					Executable:       filepath.Join(h.dir, "tofu"),
					Environ:          h.environ,
					Stdout:           &strings.Builder{},
					Stderr:           &strings.Builder{},
					Signals:          sigs,
					ForwardInterrupt: tt.forwardInterrupt,
				})
				done <- outcome{results, err}
			}()

			waitForLine(t, h.tofuLog, "dev_slow "+tt.slowStep+" started")
			sigs <- tt.signal
			// A step finishes when it does not get the signal, or ignores
			// it.
			forwarded := tt.signal != os.Interrupt || tt.forwardInterrupt
			if tt.ignore {
				waitForLine(t, h.tofuLog, "dev_slow "+tt.slowStep+" got TERM")
			}
			if !forwarded {
				// The run records a signal only after the send returns. A
				// second send returns once it is ready for another, so the
				// step cannot end before the run has the first.
				sigs <- tt.signal
			}
			if !forwarded || tt.ignore {
				if err := os.WriteFile(release, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}

			run := awaitRun(t, done, release)
			if err := run.err; err == nil || err.Error() != tt.wantErr {
				t.Errorf("error = %v, want %q", err, tt.wantErr)
			}
			if diff := cmp.Diff(tt.want, h.lines(h.tofuLog)); diff != "" {
				t.Errorf("tofu log (-want +got):\n%s", diff)
			}

			results := run.results
			var statuses []PlanStatus
			for _, r := range results {
				statuses = append(statuses, r.Status)
			}
			if diff := cmp.Diff(tt.statuses, statuses); diff != "" {
				t.Errorf("statuses (-want +got):\n%s", diff)
			}
			// What an instance needs is still marked when the run stops.
			if len(results) == 2 && results[1].Instance.ID == "dev/app" {
				if diff := cmp.Diff([]string{"dev/slow"}, results[1].WaitsFor); diff != "" {
					t.Errorf("dev/app waits for (-want +got):\n%s", diff)
				}
			}
		})
	}
}

func TestPluginCache(t *testing.T) {
	const logCache = `#!/bin/sh
echo "${TF_PLUGIN_CACHE_DIR-unset}" >> "$TOFU_LOG"
`
	config := func(extra string) string {
		return `env "dev" {}
defaults {
  dir = "app"
}
` + extra + `
stack "app" {
  envs = [envs.dev]
}
`
	}

	tests := []struct {
		name string
		src  string
		// files are written below a home folder, which HOME points at.
		files map[string]string
		// stackFiles are written into the stack folder.
		stackFiles map[string]string
		env        []string
		// want is the cache OpenTofu gets, with DIR for the configuration
		// folder and HOME for the home folder.
		want string
		// created reports whether the default cache folder exists afterwards.
		created bool
	}{
		{
			name:    "default",
			src:     config(""),
			want:    "DIR/stacks/.terraform/plugin-cache",
			created: true,
		},
		{
			name: "variable already set",
			src:  config(""),
			env:  []string{"TF_PLUGIN_CACHE_DIR=/elsewhere"},
			want: "/elsewhere",
		},
		{
			name: "variable set but empty",
			src:  config(""),
			env:  []string{"TF_PLUGIN_CACHE_DIR="},
			want: "",
		},
		{
			name:  "tofurc",
			src:   config(""),
			files: map[string]string{".tofurc": "plugin_cache_dir = \"$HOME/.cache/tofu\"\n"},
			want:  "unset",
		},
		{
			name:  "json in the configuration folder",
			src:   config(""),
			files: map[string]string{".terraform.d/cache.tfrc.json": `{"plugin_cache_dir": "/cache"}`},
			want:  "unset",
		},
		{
			name:  "TF_CLI_CONFIG_FILE",
			src:   config(""),
			files: map[string]string{"custom.tfrc": "  plugin_cache_dir=\"/cache\"\n"},
			env:   []string{"TF_CLI_CONFIG_FILE=HOME/custom.tfrc"},
			want:  "unset",
		},
		{
			name:    "commented out in tofurc",
			src:     config(""),
			files:   map[string]string{".tofurc": "# plugin_cache_dir = \"/cache\"\n"},
			want:    "DIR/stacks/.terraform/plugin-cache",
			created: true,
		},
		{
			name: "turned off",
			src:  config(`opentofu { plugin_cache_dir = "" }`),
			want: "unset",
		},
		{
			name: "own folder",
			src:  config(`opentofu { plugin_cache_dir = "cache" }`),
			want: "DIR/cache",
		},
		{
			name: "environment block",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  dir  = "app"
  environment {
    TF_PLUGIN_CACHE_DIR = "/mine"
  }
}
`,
			want: "/mine",
		},
		{
			// The variable would replace the cache of the instance's own
			// CLI configuration.
			name:  "TF_CLI_CONFIG_FILE in an environment block",
			files: map[string]string{"custom.tfrc": "plugin_cache_dir = \"/cache\"\n"},
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  dir  = "app"
  environment {
    TF_CLI_CONFIG_FILE = "HOME/custom.tfrc"
  }
}
`,
			want: "unset",
		},
		{
			// The tools resolve a relative path against the stack folder.
			name:       "relative TF_CLI_CONFIG_FILE in an environment block",
			stackFiles: map[string]string{"custom.tfrc": "plugin_cache_dir = \"/cache\"\n"},
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  dir  = "app"
  environment {
    TF_CLI_CONFIG_FILE = "custom.tfrc"
  }
}
`,
			want: "unset",
		},
		{
			name: "TF_CLI_CONFIG_FILE without a cache in an environment block",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  dir  = "app"
  environment {
    TF_CLI_CONFIG_FILE = "HOME/missing.tfrc"
  }
}
`,
			want:    "DIR/stacks/.terraform/plugin-cache",
			created: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			tt.src = strings.ReplaceAll(tt.src, "HOME", home)
			for name, content := range tt.files {
				p := filepath.Join(home, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			env := []string{"HOME=" + home}
			for _, kv := range tt.env {
				env = append(env, strings.ReplaceAll(kv, "HOME", home))
			}

			h := newHarness(t, tt.src, env...)
			for name, content := range tt.stackFiles {
				if err := os.WriteFile(filepath.Join(h.cfg.StacksDir, "app", name), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			h.writeScript("tofu", logCache)
			if err := h.run(Init, false, "dev/app"); err != nil {
				t.Fatal(err)
			}

			want := strings.NewReplacer("DIR", h.dir, "HOME", home).Replace(tt.want)
			if got := h.lines(h.tofuLog); !slices.Equal(got, []string{want}) {
				t.Errorf("TF_PLUGIN_CACHE_DIR = %q, want %q", got, want)
			}
			_, err := os.Stat(filepath.Join(h.cfg.StacksDir, ".terraform", "plugin-cache"))
			if created := err == nil; created != tt.created {
				t.Errorf("default cache folder created = %v, want %v", created, tt.created)
			}
		})
	}
}

// waitingSecrets logs every key it is asked for and waits for $RELEASE to
// exist before printing a value, unless SIGTERM ends it first.
const waitingSecrets = `#!/bin/sh
trap 'echo "$1 got TERM" >> "$SECRET_LOG"; exit 143' TERM
echo "$1" >> "$SECRET_LOG"
while [ ! -f "$RELEASE" ]; do sleep 0.01; done
echo "value-of-$1"
`

func TestSignalStopsSecrets(t *testing.T) {
	// Even an interrupt that OpenCurdle does not forward to OpenTofu stops
	// a secret command, which holds no state lock.
	for _, signal := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(signal.String(), func(t *testing.T) {
			release := filepath.Join(t.TempDir(), "release")
			h := newHarness(t, twoEnvs, "RELEASE="+release)
			h.writeScript("secrets", waitingSecrets)

			sigs := make(chan os.Signal)
			done := make(chan outcome, 1)
			go func() {
				results, err := Run(context.Background(), h.cfg, h.instances("dev/app", "prod/app"), Plan, Options{
					Executable: filepath.Join(h.dir, "tofu"),
					Environ:    h.environ,
					Stdout:     &strings.Builder{},
					Stderr:     &strings.Builder{},
					Signals:    sigs,
				})
				done <- outcome{results, err}
			}()

			waitForLine(t, h.secretLog, "token-dev")
			sigs <- signal

			err := awaitRun(t, done, release).err
			if want := "stopped while reading secrets, because OpenCurdle received " + signal.String(); err == nil || err.Error() != want {
				t.Errorf("error = %v, want %q", err, want)
			}
			if diff := cmp.Diff([]string{"token-dev", "token-dev got TERM"}, h.lines(h.secretLog)); diff != "" {
				t.Errorf("secret reads (-want +got):\n%s", diff)
			}
			if calls := h.lines(h.tofuLog); len(calls) != 0 {
				t.Errorf("OpenTofu ran: %v", calls)
			}
		})
	}
}

// waitForLine waits until the file at path has the given line.
func waitForLine(t *testing.T, path, line string) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for {
		content, _ := os.ReadFile(path)
		if slices.Contains(strings.Split(string(content), "\n"), line) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never got the line %q:\n%s", path, line, content)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// outcome is what a run returned.
type outcome struct {
	results []*PlanResult
	err     error
}

// awaitRun returns the outcome of a run, or fails the test when the run
// does not end in time, after releasing what the run waits for.
func awaitRun(t *testing.T, done <-chan outcome, release string) outcome {
	t.Helper()

	select {
	case o := <-done:
		return o
	case <-time.After(10 * time.Second):
		_ = os.WriteFile(release, nil, 0o600)
		t.Fatal("the run did not stop")
		return outcome{}
	}
}

func TestWorkspaces(t *testing.T) {
	run := func(h *harness) error {
		_, err := Run(context.Background(), h.cfg, h.instances("dev/app", "dev/slow"), Plan, Options{
			Executable: filepath.Join(h.dir, "tofu"),
			Environ:    h.environ,
			Stdout:     &strings.Builder{},
			Stderr:     &strings.Builder{},
		})
		return err
	}

	// The default workspace is the one every stack uses anyway.
	for _, env := range []string{"TF_WORKSPACE=", "TF_WORKSPACE=default"} {
		if err := run(newHarness(t, twoEnvs, env)); err != nil {
			t.Errorf("%s: %v", env, err)
		}
	}

	// Another one fails before any secret is read.
	h := newHarness(t, twoEnvs, "TF_WORKSPACE=staging")
	err := run(h)
	if want := `TF_WORKSPACE selects the workspace "staging", but every stack instance uses only the default workspace`; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("error = %v, want it to start with %q", err, want)
	}
	if got := h.lines(h.secretLog); len(got) != 0 {
		t.Errorf("secrets were read: %v", got)
	}

	// So does a workspace selected in a stack folder, in the data folder
	// that TF_DATA_DIR may move.
	for _, tt := range []struct {
		env     []string
		dataDir string
	}{
		{nil, ".terraform"},
		{[]string{"TF_DATA_DIR=.data"}, ".data"},
	} {
		h := newHarness(t, twoEnvs, tt.env...)
		dataDir := filepath.Join(h.cfg.StacksDir, "dev_slow", tt.dataDir)
		if err := os.MkdirAll(dataDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dataDir, "environment"), []byte("staging"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := run(h)
		if want := `stack instance dev/slow: the workspace "staging" is selected in `; err == nil || !strings.HasPrefix(err.Error(), want) || !strings.HasSuffix(err.Error(), `run "tofu workspace select default" there, after "curdle init --reconfigure" or "curdle init --migrate-state" if its backend changed`) {
			t.Errorf("%v: error = %v", tt.env, err)
		}
		if got := h.lines(h.tofuLog); len(got) != 0 {
			t.Errorf("%v: tofu ran: %v", tt.env, got)
		}
		if got := h.lines(h.secretLog); len(got) != 0 {
			t.Errorf("%v: secrets were read: %v", tt.env, got)
		}

		if err := os.WriteFile(filepath.Join(dataDir, "environment"), []byte("default"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := run(h); err != nil {
			t.Errorf("%v: default workspace: %v", tt.env, err)
		}
	}

	// Runs that use no backend, and the inits that recover from a changed
	// backend, after which selecting the default workspace fails until init
	// has run, are let through. Any other init is not.
	for _, tt := range []struct {
		name    string
		action  Action
		opts    Options
		refused bool
	}{
		{"init", Init, Options{}, true},
		{"init --upgrade", Init, Options{Upgrade: true}, true},
		{"init --backend=false", Init, Options{NoBackend: true}, false},
		{"init --reconfigure", Init, Options{Reconfigure: true}, false},
		{"init --migrate-state", Init, Options{MigrateState: true}, false},
		{"init --force-copy", Init, Options{ForceCopy: true}, false},
		{"providers lock", ProvidersLock, Options{}, false},
	} {
		h := newHarness(t, twoEnvs)
		dataDir := filepath.Join(h.cfg.StacksDir, "dev_slow", ".terraform")
		if err := os.MkdirAll(dataDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dataDir, "environment"), []byte("staging"), 0o600); err != nil {
			t.Fatal(err)
		}
		opts := tt.opts
		opts.Executable = filepath.Join(h.dir, "tofu")
		opts.Environ = h.environ
		opts.Stdout = &strings.Builder{}
		opts.Stderr = &strings.Builder{}
		_, err := Run(context.Background(), h.cfg, h.instances("dev/slow"), tt.action, opts)
		if refused := err != nil && strings.Contains(err.Error(), `the workspace "staging" is selected`); refused != tt.refused {
			t.Errorf("%s: error = %v, want refused = %t", tt.name, err, tt.refused)
		}
	}

	// A stack whose state a hand-written block configures may need another
	// workspace, such as the one a cloud block names, since it has no
	// default one, or one of a remote backend with a prefix. TF_WORKSPACE,
	// which can only be default here, wins over a selection.
	for _, tt := range []struct {
		name string
		env  []string
		file string
	}{
		{"cloud block", nil, `terraform {
  cloud {
    workspaces {
      tags = ["app"]
    }
  }
}
`},
		{"remote backend", nil, `terraform {
  backend "remote" {
    workspaces {
      prefix = "app-"
    }
  }
}
`},
		{"TF_WORKSPACE", []string{"TF_WORKSPACE=default"}, ""},
	} {
		h := newHarness(t, twoEnvs, tt.env...)
		dir := filepath.Join(h.cfg.StacksDir, "dev_slow")
		dataDir := filepath.Join(dir, ".terraform")
		if err := os.MkdirAll(dataDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dataDir, "environment"), []byte("app-dev"), 0o600); err != nil {
			t.Fatal(err)
		}
		if tt.file != "" {
			if err := os.WriteFile(filepath.Join(dir, "backend.tf"), []byte(tt.file), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := run(h); err != nil {
			t.Errorf("%s: %v", tt.name, err)
		}
	}

	// Any other backend has a default workspace, including one that
	// OpenCurdle configures, whatever the hand-written files say.
	for _, tt := range []struct {
		name, src, file string
	}{
		{"no backend", twoEnvs, ""},
		{"configured backend", strings.Replace(twoEnvs, `defaults {
  dir = "${env.id}_${stack.name}"
}`, `defaults {
  dir = "${env.id}_${stack.name}"

  backend "local" {
    path = "state.tfstate"
  }
}`, 1), `terraform {
  backend "local" {
    path = "other.tfstate"
  }
}
`},
	} {
		h := newHarness(t, tt.src)
		if configured := h.instances("dev/slow")[0].Backend != nil; configured != (tt.file != "") {
			t.Fatalf("%s: the backend is configured: %t", tt.name, configured)
		}
		dir := filepath.Join(h.cfg.StacksDir, "dev_slow")
		dataDir := filepath.Join(dir, ".terraform")
		if err := os.MkdirAll(dataDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dataDir, "environment"), []byte("staging"), 0o600); err != nil {
			t.Fatal(err)
		}
		if tt.file != "" {
			if err := os.WriteFile(filepath.Join(dir, "backend_override.tf"), []byte(tt.file), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := run(h); err == nil || !strings.Contains(err.Error(), `the workspace "staging" is selected`) {
			t.Errorf("%s: error = %v", tt.name, err)
		}
	}
}

func TestSharedDataDirs(t *testing.T) {
	run := func(h *harness, ids ...string) error {
		_, err := Run(context.Background(), h.cfg, h.instances(ids...), Plan, Options{
			Executable: filepath.Join(h.dir, "tofu"),
			Environ:    h.environ,
			Stdout:     &strings.Builder{},
			Stderr:     &strings.Builder{},
		})
		return err
	}

	// A folder relative to each stack folder is a folder per instance, and
	// one instance cannot share its folder.
	shared := filepath.Join(t.TempDir(), "data")
	for _, tt := range []struct {
		env string
		ids []string
	}{
		{"TF_DATA_DIR=.data", []string{"dev/app", "dev/slow"}},
		{"TF_DATA_DIR=" + shared, []string{"dev/app"}},
	} {
		if err := run(newHarness(t, twoEnvs, tt.env), tt.ids...); err != nil {
			t.Errorf("%s: %v", tt.env, err)
		}
	}

	// A shared folder fails before any secret is read, whether it is
	// absolute or leads out of the stack folders.
	for _, tt := range []struct {
		env, data string
	}{
		{"TF_DATA_DIR=" + shared, shared},
		{"TF_DATA_DIR=../shared", "stacks/shared"},
	} {
		h := newHarness(t, twoEnvs, tt.env)
		err := run(h, "dev/app", "dev/slow", "prod/app")
		data := tt.data
		if !filepath.IsAbs(data) {
			data = filepath.Join(h.dir, data)
		}
		want := "TF_DATA_DIR makes stack instances share the data folder " + data + " for dev/app, dev/slow, prod/app, which holds the backend configuration and modules of one stack; set it to a path inside each stack folder, such as .terraform-ci, or run the instances in separate jobs, each with its own TF_DATA_DIR"
		if err == nil || err.Error() != want {
			t.Errorf("%s: error = %v, want %q", tt.env, err, want)
		}
		if got := h.lines(h.secretLog); len(got) != 0 {
			t.Errorf("%s: secrets were read: %v", tt.env, got)
		}
	}

	// So does one that environment blocks share, and the error names the
	// blocks.
	for _, tt := range []struct {
		stackB, blocks string
	}{
		{"", "the environment block of defaults"},
		{`
  environment {
    TF_DATA_DIR = "` + shared + `"
  }`, `the environment blocks of defaults and stack "b"`},
	} {
		h := newHarness(t, `env "dev" {}
defaults {
  dir = "${env.id}_${stack.name}"
  environment {
    TF_DATA_DIR = "`+shared+`"
  }
}
stack "a" {
  envs = [envs.dev]
}
stack "b" {
  envs = [envs.dev]`+tt.stackB+`
}
`)
		want := "TF_DATA_DIR, set in " + tt.blocks + ", makes stack instances share the data folder " + shared + " for dev/a, dev/b, which holds"
		if err := run(h, "dev/a", "dev/b"); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("environment blocks: error = %v, want it to start with %q", err, want)
		}
		if got := h.lines(h.tofuLog); len(got) != 0 {
			t.Errorf("environment blocks: tofu ran: %v", got)
		}
	}

	// A value from the base environment wins over environment blocks, so
	// the error does not name them.
	h := newHarness(t, `env "dev" {}
defaults {
  dir = "${env.id}_${stack.name}"
  environment {
    TF_DATA_DIR = ".data"
  }
}
stack "a" {
  envs = [envs.dev]
}
stack "b" {
  envs = [envs.dev]
}
`, "TF_DATA_DIR="+shared)
	if err := run(h, "dev/a", "dev/b"); err == nil || !strings.HasPrefix(err.Error(), "TF_DATA_DIR makes stack instances share") {
		t.Errorf("base environment: error = %v", err)
	}

	// A value that does not use a secret is known before any secret is
	// read, so a run it refuses reads none. One that uses a secret is
	// checked once the secret is read.
	for _, tt := range []struct {
		value   string
		secrets []string
	}{
		{shared, nil},
		{shared + "/${secret.dir}", []string{"token", "dir"}},
	} {
		h := newHarness(t, `env "dev" {}
secret_source "fake" {
  command = ["SECRETS", "$KEY"]
}
secret "token" {
  source = secret_source.fake
  key    = "token"
}
secret "dir" {
  source = secret_source.fake
  key    = "dir"
}
required_provider "api" {
  source  = "acme/api"
  version = "1.0"
}
provider "api" {
  token = secret.token
}
defaults {
  dir       = "${env.id}_${stack.name}"
  providers = [provider.api]
  environment {
    TF_DATA_DIR = "`+tt.value+`"
  }
}
stack "a" {
  envs = [envs.dev]
}
stack "b" {
  envs = [envs.dev]
}
`)
		err := run(h, "dev/a", "dev/b")
		if want := "TF_DATA_DIR, set in the environment block of defaults, makes stack instances share the data folder "; err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: error = %v, want it to start with %q", tt.value, err, want)
		}
		if diff := cmp.Diff(tt.secrets, h.lines(h.secretLog), cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("%s: secret reads (-want +got):\n%s", tt.value, diff)
		}
		if got := h.lines(h.tofuLog); len(got) != 0 {
			t.Errorf("%s: tofu ran: %v", tt.value, got)
		}
	}

	// Once its secret is read, a value that uses one is checked against
	// the values that do not, and the workspace selected in the data
	// folder it names is checked too.
	secretDir := `env "dev" {}
secret_source "fake" {
  command = ["SECRETS", "$KEY"]
}
secret "dir" {
  source = secret_source.fake
  key    = "dir"
}
defaults {
  dir = "${env.id}_${stack.name}"
}
stack "a" {
  envs = [envs.dev]
  environment {
    TF_DATA_DIR = "%s"
  }
}
stack "b" {
  envs = [envs.dev]
  environment {
    TF_DATA_DIR = "%s"
  }
}
`
	h = newHarness(t, fmt.Sprintf(secretDir, shared+"/${secret.dir}", shared+"/value-of-dir"))
	err := run(h, "dev/a", "dev/b")
	if want := `TF_DATA_DIR, set in the environment blocks of stack "a" and stack "b", makes stack instances share the data folder ` + shared + "/value-of-dir for dev/a, dev/b, which holds"; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("a value with a secret and one without: error = %v, want it to start with %q", err, want)
	}
	if got := h.lines(h.tofuLog); len(got) != 0 {
		t.Errorf("a value with a secret and one without: tofu ran: %v", got)
	}

	h = newHarness(t, fmt.Sprintf(secretDir, ".data-${secret.dir}", ".data"))
	dataDir := filepath.Join(h.cfg.StacksDir, "dev_a", ".data-value-of-dir")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "environment"), []byte("staging"), 0o600); err != nil {
		t.Fatal(err)
	}
	err = run(h, "dev/a", "dev/b")
	if want := `stack instance dev/a: the workspace "staging" is selected in `; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("a workspace in a data folder with a secret: error = %v, want it to start with %q", err, want)
	}
	if got := h.lines(h.tofuLog); len(got) != 0 {
		t.Errorf("a workspace in a data folder with a secret: tofu ran: %v", got)
	}
}
