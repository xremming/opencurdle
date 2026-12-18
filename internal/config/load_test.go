package config

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"
)

func loadFixture(t *testing.T) *Config {
	t.Helper()

	loader := NewLoader()
	cfg, diags := loader.LoadDir(filepath.Join("testdata", "acme"))
	if len(diags) > 0 {
		t.Fatalf("loading the fixture produced diagnostics:\n%s", formatDiags(loader, diags))
	}

	return cfg
}

func instance(t *testing.T, cfg *Config, id string) *Instance {
	t.Helper()

	for _, inst := range cfg.Instances {
		if inst.ID == id {
			return inst
		}
	}
	t.Fatalf("no instance %s", id)

	return nil
}

func TestLoadInstances(t *testing.T) {
	cfg := loadFixture(t)

	var ids []string
	for _, inst := range cfg.Instances {
		ids = append(ids, inst.ID)
	}

	want := []string{
		"global/projects",
		"global/dns",
		"dev/network", "staging/network", "prod/network",
		"dev/database", "staging/database", "prod/database",
		"local/auth-config", "dev/auth-config", "prod/auth-config",
		"tools/inboxes",
	}
	if diff := cmp.Diff(want, ids); diff != "" {
		t.Errorf("instance IDs (-want +got):\n%s", diff)
	}
}

func TestLoadGlobals(t *testing.T) {
	cfg := loadFixture(t)

	if cfg.Tool.Name != ToolOpenTofu || cfg.Tool.Version != "~> 1.12" {
		t.Errorf("tool = %q, version %q", cfg.Tool.Name, cfg.Tool.Version)
	}

	type envSummary struct {
		ID, Name, Description string
		After                 []string
	}
	var envs []envSummary
	for _, env := range cfg.Envs {
		envs = append(envs, envSummary{env.ID, env.Name, env.Description, env.After})
	}
	wantEnvs := []envSummary{
		{ID: "global", Name: "global"},
		{ID: "tools", Name: "Tools"},
		{ID: "local", Name: "local", Description: "Developer machines."},
		{ID: "dev", Name: "Development", After: []string{"global"}},
		{ID: "staging", Name: "staging", After: []string{"dev"}},
		{ID: "prod", Name: "Production", After: []string{"staging"}},
	}
	if diff := cmp.Diff(wantEnvs, envs); diff != "" {
		t.Errorf("envs (-want +got):\n%s", diff)
	}

	var providers []string
	for _, p := range cfg.RequiredProviders {
		providers = append(providers, p.Name+" "+p.Source+" "+p.Version)
	}
	wantProviders := []string{
		"google hashicorp/google ~> 7.22",
		"keycloak keycloak/keycloak ~> 5.10",
		"googleworkspace hashicorp/googleworkspace ~> 0.7",
	}
	if diff := cmp.Diff(wantProviders, providers); diff != "" {
		t.Errorf("providers (-want +got):\n%s", diff)
	}

	if len(cfg.SecretSources) != 1 || !slices.Equal(cfg.SecretSources[0].Command, []string{"vault-cli", "read", "$KEY"}) {
		t.Errorf("secret sources = %+v", cfg.SecretSources)
	}
}

func TestLoadTool(t *testing.T) {
	tests := []struct {
		name, src        string
		want             Tool
		command, display string
	}{
		{
			name:    "default",
			src:     "",
			want:    Tool{Name: ToolOpenTofu},
			command: "tofu",
			display: "OpenTofu",
		},
		{
			name:    "terraform",
			src:     "terraform {\n  version = \"~> 1.9\"\n  plugin_cache_dir = \"\"\n  lock_platforms = [\"linux_amd64\", \"darwin_arm64\"]\n}\n",
			want:    Tool{Name: ToolTerraform, Version: "~> 1.9", LockPlatforms: []string{"linux_amd64", "darwin_arm64"}},
			command: "terraform",
			display: "Terraform",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, diags, loader := loadSource(t, map[string]string{"curdle.hcl": tt.src + `env "dev" {}`})
			if diags.HasErrors() {
				t.Fatalf("loading failed:\n%s", formatDiags(loader, diags))
			}
			got := cfg.Tool
			got.PluginCacheDir = ""
			if !cmp.Equal(got, tt.want) || got.Command() != tt.command || got.DisplayName() != tt.display {
				t.Errorf("tool = %+v (%s, %s), want %+v (%s, %s)", got, got.Command(), got.DisplayName(), tt.want, tt.command, tt.display)
			}
		})
	}
}

func TestLoadPluginCacheDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	tests := map[string]string{
		`"~"`:                           home,
		`"~/.terraform.d/plugin-cache"`: filepath.Join(home, ".terraform.d", "plugin-cache"),
		`""`:                            "",
	}
	for src, want := range tests {
		cfg, diags, loader := loadSource(t, map[string]string{"curdle.hcl": "opentofu {\n  plugin_cache_dir = " + src + "\n}\n"})
		if diags.HasErrors() {
			t.Fatalf("%s: loading failed:\n%s", src, formatDiags(loader, diags))
		}
		if got := cfg.Tool.PluginCacheDir; got != want {
			t.Errorf("%s: plugin cache = %q, want %q", src, got, want)
		}
	}

	_, diags, loader := loadSource(t, map[string]string{"curdle.hcl": "opentofu {\n  plugin_cache_dir = \"~someone/cache\"\n}\n"})
	if len(diags) != 1 || diags[0].Summary != "Invalid plugin cache folder" {
		t.Errorf("want an error about ~someone, got:\n%s", formatDiags(loader, diags))
	}
}

func TestLoadOverrides(t *testing.T) {
	cfg := loadFixture(t)

	dev := instance(t, cfg, "dev/database")
	prod := instance(t, cfg, "prod/database")

	wantDev := map[string]cty.Value{
		"tier":                cty.StringVal("small"),
		"replicas":            cty.NumberIntVal(1),
		"deletion_protection": cty.False,
	}
	wantProd := map[string]cty.Value{
		"tier":                cty.StringVal("large"),
		"replicas":            cty.NumberIntVal(3),
		"deletion_protection": cty.True,
	}
	assertValues(t, "dev/database app arguments", wantDev, dev.App.Arguments)
	assertValues(t, "prod/database app arguments", wantProd, prod.App.Arguments)

	if !dev.Parallelism || prod.Parallelism {
		t.Errorf("parallelism: dev = %v, prod = %v", dev.Parallelism, prod.Parallelism)
	}

	assertValues(t, "dev/auth-config params", map[string]cty.Value{
		"cloud_project": cty.StringVal("acme-dev"),
		"domain":        cty.StringVal("dev.example.com"),
		"realm":         cty.StringVal("acme-dev"),
	}, instance(t, cfg, "dev/auth-config").Params)
	assertValues(t, "prod/auth-config app arguments", map[string]cty.Value{
		"realm": cty.StringVal("acme"),
	}, instance(t, cfg, "prod/auth-config").App.Arguments)
}

func TestLoadSettings(t *testing.T) {
	cfg := loadFixture(t)

	db := instance(t, cfg, "prod/database")
	if db.Dir != "prod_database" {
		t.Errorf("dir = %q", db.Dir)
	}
	if diff := cmp.Diff([]string{"prod/network"}, db.Needs); diff != "" {
		t.Errorf("needs (-want +got):\n%s", diff)
	}
	wantLabels := map[string]string{"tf-env": "prod", "tf-stack": "prod_database", "criticality": "high"}
	if diff := cmp.Diff(wantLabels, db.Labels); diff != "" {
		t.Errorf("labels (-want +got):\n%s", diff)
	}

	auth := instance(t, cfg, "local/auth-config")
	if diff := cmp.Diff([]string{"global/dns"}, auth.Needs); diff != "" {
		t.Errorf("cross-env needs (-want +got):\n%s", diff)
	}

	if !instance(t, cfg, "global/projects").IncludeWithDependents {
		t.Error("global/projects should be included with its dependents")
	}
	if instance(t, cfg, "global/dns").IncludeWithDependents {
		t.Error("global/dns should not be included with its dependents")
	}

	tenants := db.Variables["tenants"]
	wantType := cty.Map(cty.Object(map[string]cty.Type{"name": cty.String, "domains": cty.List(cty.String)}))
	if !tenants.Type.Equals(wantType) || tenants.Description != "Every tenant, keyed by ID." {
		t.Errorf("tenants variable = %#v", tenants)
	}
	if got := tenants.Value.Index(cty.StringVal("globex")).GetAttr("domains").LengthInt(); got != 2 {
		t.Errorf("globex has %d domains, want 2", got)
	}
	if env := db.Variables["env"]; env.Type != cty.NilType || !env.Value.RawEquals(cty.StringVal("prod")) {
		t.Errorf("env variable = %#v", env)
	}
}

func TestLoadBackends(t *testing.T) {
	cfg := loadFixture(t)

	local := instance(t, cfg, "local/auth-config").Backend
	if local == nil || local.Type != "local" || len(local.Config.Attributes) != 0 {
		t.Errorf("local backend = %+v", local)
	}

	dev := instance(t, cfg, "dev/auth-config").Backend
	if dev == nil || dev.Type != "gcs" {
		t.Fatalf("dev backend = %+v", dev)
	}
	assertValues(t, "dev backend", map[string]cty.Value{
		"bucket": cty.StringVal("acme-terraform-state"),
		"prefix": cty.StringVal("dev_auth-config"),
	}, dev.Config.Attributes)
}

func TestLoadApps(t *testing.T) {
	cfg := loadFixture(t)

	dns := instance(t, cfg, "global/dns").App
	wantSource, err := filepath.Abs(filepath.Join("testdata", "acme", "apps", "dns"))
	if err != nil {
		t.Fatal(err)
	}
	if !dns.Local || dns.Source != wantSource {
		t.Errorf("dns app source = %q (local %v), want %q", dns.Source, dns.Local, wantSource)
	}
	if diff := cmp.Diff(map[string]AppOutput{"zone": {Description: "The DNS zone of the primary domain."}}, dns.Outputs); diff != "" {
		t.Errorf("outputs (-want +got):\n%s", diff)
	}

	inboxes := instance(t, cfg, "tools/inboxes").App
	if inboxes.Local || inboxes.Source != "acme/inboxes/google" || inboxes.Version != "1.2.0" {
		t.Errorf("inboxes app = %+v", inboxes)
	}

	if instance(t, cfg, "global/projects").App != nil {
		t.Error("global/projects should have no app")
	}
}

func TestLoadAppOutputs(t *testing.T) {
	cfg, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `
env "dev" {}

stack "app" {
  envs = [envs.dev]

  app {
    source = "./app"

    outputs {
      url      = "The URL."
      password = "The password."
      token    = { sensitive = true }
      key      = { description = "The key.", sensitive = false }
    }
  }

  # An override replaces an output's whole entry, so it can make an output
  # sensitive without repeating the description.
  override "dev" {
    app {
      outputs {
        password = { description = "The admin password.", sensitive = true }
      }
    }
  }
}
`})
	if diags.HasErrors() {
		t.Fatalf("loading produced diagnostics:\n%s", formatDiags(loader, diags))
	}

	inst := instance(t, cfg, "dev/app")
	want := map[string]AppOutput{
		"url":      {Description: "The URL."},
		"password": {Description: "The admin password.", Sensitive: true},
		"token":    {Sensitive: true},
		"key":      {Description: "The key."},
	}
	if diff := cmp.Diff(want, inst.App.Outputs); diff != "" {
		t.Errorf("outputs (-want +got):\n%s", diff)
	}

	var settings []*Setting
	for _, s := range inst.Settings {
		if len(s.Path) == 3 && s.Path[1] == "outputs" {
			settings = append(settings, s)
		}
	}
	wantSettings := []string{
		`app / outputs / key = cty.StringVal("The key.") <- stack "app"`,
		`app / outputs / password = cty.ObjectVal(map[string]cty.Value{"description":cty.StringVal("The admin password."), "sensitive":cty.True}) <- override "dev", replaces stack "app"`,
		`app / outputs / token = cty.ObjectVal(map[string]cty.Value{"sensitive":cty.True}) <- stack "app"`,
		`app / outputs / url = cty.StringVal("The URL.") <- stack "app"`,
	}
	if diff := cmp.Diff(wantSettings, describeSettings(settings)); diff != "" {
		t.Errorf("settings (-want +got):\n%s", diff)
	}
}

func TestLoadAppUnset(t *testing.T) {
	cfg, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `
env "dev" {}

env "prod" {
  app {
    log_level = "info"
  }
}

stack "api" {
  envs = [envs.dev, envs.prod]

  app {
    source   = "./apps/api"
    hostname = "api.example.com"
    debug    = true

    outputs {
      url    = "The URL."
      health = "The health check URL."
    }
  }

  override "prod" {
    app {
      source = "./apps/api-prod"
      unset  = ["debug", "health", "log_level"]

      outputs {
        url = "The public URL."
      }
    }
  }
}

stack "worker" {
  envs = [envs.prod]

  # The stack drops the env's argument, and its override sets it again.
  app {
    source = "./apps/worker"
    unset  = ["log_level"]
  }

  override "prod" {
    app {
      log_level = "debug"
    }
  }
}
`})
	if diags.HasErrors() {
		t.Fatalf("loading produced diagnostics:\n%s", formatDiags(loader, diags))
	}

	tests := []struct {
		id      string
		args    []string
		outputs []string
	}{
		{"dev/api", []string{"debug", "hostname"}, []string{"health", "url"}},
		{"prod/api", []string{"hostname"}, []string{"url"}},
		{"prod/worker", []string{"log_level"}, nil},
	}
	for _, tt := range tests {
		app := instance(t, cfg, tt.id).App
		if diff := cmp.Diff(tt.args, slices.Sorted(maps.Keys(app.Arguments))); diff != "" {
			t.Errorf("%s arguments (-want +got):\n%s", tt.id, diff)
		}
		if diff := cmp.Diff(tt.outputs, slices.Sorted(maps.Keys(app.Outputs))); diff != "" {
			t.Errorf("%s outputs (-want +got):\n%s", tt.id, diff)
		}
	}
	assertValues(t, "prod/worker arguments", map[string]cty.Value{"log_level": cty.StringVal("debug")},
		instance(t, cfg, "prod/worker").App.Arguments)

	// explain does not list what was unset, only the unset list itself.
	var settings []*Setting
	for _, s := range instance(t, cfg, "prod/api").Settings {
		if s.Path[0] == "app" {
			settings = append(settings, s)
		}
	}
	want := []string{
		`app / hostname = cty.StringVal("api.example.com") <- stack "api"`,
		`app / source <- override "prod", replaces stack "api"`,
		`app / unset <- override "prod"`,
		`app / outputs / url = cty.StringVal("The public URL.") <- override "prod", replaces stack "api"`,
	}
	if diff := cmp.Diff(want, describeSettings(settings)); diff != "" {
		t.Errorf("settings (-want +got):\n%s", diff)
	}
}

func TestLoadProviders(t *testing.T) {
	cfg := loadFixture(t)

	network := instance(t, cfg, "dev/network")
	if len(network.Providers) != 1 || network.Providers[0].Name != "google" {
		t.Fatalf("providers = %+v", network.Providers)
	}
	google := network.Providers[0].Config
	assertValues(t, "google config", map[string]cty.Value{
		"project": cty.StringVal("acme-dev"),
		"default_labels": cty.ObjectVal(map[string]cty.Value{
			"tf-env":      cty.StringVal("dev"),
			"tf-stack":    cty.StringVal("dev_network"),
			"tf-provider": cty.StringVal("google"),
		}),
	}, google.Attributes)
	if len(google.Blocks) != 1 || google.Blocks[0].Type != "batching" {
		t.Fatalf("google blocks = %+v", google.Blocks)
	}
	if len(network.Secrets) != 0 {
		t.Errorf("dev/network secrets = %+v", network.Secrets)
	}

	auth := instance(t, cfg, "dev/auth-config")
	keycloak := auth.Providers[1].Config.Attributes
	if got := keycloak["url"]; !got.RawEquals(cty.StringVal("https://auth.dev.example.com")) {
		t.Errorf("keycloak url = %#v", got)
	}
	password := keycloak["password"]
	if !password.HasMark(SecretRef{Name: "keycloak_password"}) {
		t.Errorf("keycloak password = %#v, want a value marked as a secret", password)
	}
	if got, _ := password.Unmark(); !got.RawEquals(cty.StringVal(SecretPlaceholder("keycloak_password"))) {
		t.Errorf("keycloak password = %#v, want the secret's placeholder", got)
	}
	wantSecrets := []*InstanceSecret{{Name: "keycloak_password", Source: "vault", Key: "KEYCLOAK_PASSWORD_DEV", Provider: true}}
	if diff := cmp.Diff(wantSecrets, auth.Secrets); diff != "" {
		t.Errorf("dev/auth-config secrets (-want +got):\n%s", diff)
	}

	inboxes := instance(t, cfg, "tools/inboxes")
	credentials := inboxes.Environment["GOOGLEWORKSPACE_CREDENTIALS"]
	if !credentials.HasMark(SecretRef{Name: "workspace_key"}) {
		t.Errorf("credentials = %#v, want a value marked as a secret", credentials)
	}
	wantSecrets = []*InstanceSecret{{Name: "workspace_key", Source: "vault", Key: "WORKSPACE_KEY"}}
	if diff := cmp.Diff(wantSecrets, inboxes.Secrets); diff != "" {
		t.Errorf("tools/inboxes secrets (-want +got):\n%s", diff)
	}
}

func TestInstanceSecretProvider(t *testing.T) {
	cfg, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `env "dev" {}
secret_source "vault" { command = ["vault"] }
secret "in_provider" {
  source = secret_source.vault
  key    = "P"
}
secret "in_environment" {
  source = secret_source.vault
  key    = "E"
}
secret "in_both" {
  source = secret_source.vault
  key    = "B"
}
secret "unused" {
  source = secret_source.vault
  key    = "U"
}
required_provider "p" {
  source  = "acme/p"
  version = "1.0"
}
provider "p" {
  a = secret.in_provider
  b = ["x", "${secret.in_both}"]
}
stack "app" {
  envs      = [envs.dev]
  providers = [provider.p]
  environment {
    E = secret.in_environment
    B = "Bearer ${secret.in_both}"
  }
}`})
	if diags.HasErrors() {
		t.Fatalf("unexpected errors:\n%s", formatDiags(loader, diags))
	}

	want := []*InstanceSecret{
		{Name: "in_both", Source: "vault", Key: "B", Provider: true},
		{Name: "in_environment", Source: "vault", Key: "E"},
		{Name: "in_provider", Source: "vault", Key: "P", Provider: true},
	}
	if diff := cmp.Diff(want, cfg.Instances[0].Secrets); diff != "" {
		t.Errorf("secrets (-want +got):\n%s", diff)
	}
}

func assertValues(t *testing.T, what string, want, got map[string]cty.Value) {
	t.Helper()

	for name, w := range want {
		g, ok := got[name]
		if !ok {
			t.Errorf("%s: missing %q", what, name)
			continue
		}
		if !g.RawEquals(w) {
			t.Errorf("%s: %q = %#v, want %#v", what, name, g, w)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("%s: unexpected %q", what, name)
		}
	}
}

func formatDiags(loader *Loader, diags hcl.Diagnostics) string {
	var out strings.Builder
	writer := hcl.NewDiagnosticTextWriter(&out, loader.Files(), 100, false)
	_ = writer.WriteDiagnostics(diags)

	return out.String()
}

func variableValues(vars map[string]*Variable) map[string]cty.Value {
	out := map[string]cty.Value{}
	for name, v := range vars {
		out[name] = v.Value
	}

	return out
}

// A provider object has an attribute for each alias, so aliases named like
// the attributes that identify stacks or envs must not change what a
// reference to the provider is.
func TestProviderAliasesNamedLikeOtherKinds(t *testing.T) {
	cfg, diags, _ := loadSource(t, map[string]string{"curdle.hcl": `
env "dev" {}

required_provider "aws" {
  source  = "hashicorp/aws"
  version = "~> 6.0"
}

provider "aws" {}

provider "aws" {
  alias = "env"
}
provider "aws" {
  alias = "id"
}
provider "aws" {
  alias = "command"
}
provider "aws" {
  alias = "description"
}
provider "aws" {
  alias = "source"
}
provider "aws" {
  alias = "version"
}

stack "app" {
  envs               = [envs.dev]
  providers = [provider.aws, provider.aws.env, provider.aws.source]
}
`})
	if diags.HasErrors() {
		t.Fatalf("loading failed: %s", diags.Error())
	}

	var got []string
	for _, ip := range cfg.Instances[0].Providers {
		got = append(got, ip.Address())
	}
	if want := []string{"aws", "aws.env", "aws.source"}; !slices.Equal(got, want) {
		t.Errorf("providers = %v, want %v", got, want)
	}
}

func TestSecretSourceCommandPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	src := `secret_source "script" {
  command = ["./scripts/get-secret.sh", "./not-a-command", "$KEY"]
}
secret_source "nested" {
  command = ["scripts/get-secret.sh"]
}
secret_source "parent" {
  command = ["../get-secret.sh"]
}
secret_source "path" {
  command = ["pass", "show", "$KEY"]
}
secret_source "absolute" {
  command = ["/usr/bin/pass"]
}
secret_source "home" {
  command = ["~/bin/get-secret", "~/not-expanded"]
}
env "dev" {}
`
	cfg, diags, loader := loadSource(t, map[string]string{"curdle.hcl": src})
	if diags.HasErrors() {
		t.Fatalf("loading failed:\n%s", formatDiags(loader, diags))
	}
	dir := filepath.Dir(cfg.SecretSources[0].DeclRange.Filename)

	got := map[string][]string{}
	for _, source := range cfg.SecretSources {
		got[source.Name] = source.Command
	}
	// Only the command itself is resolved, since how arguments are read is
	// up to the command.
	want := map[string][]string{
		"script":   {filepath.Join(dir, "scripts", "get-secret.sh"), "./not-a-command", "$KEY"},
		"nested":   {filepath.Join(dir, "scripts", "get-secret.sh")},
		"parent":   {filepath.Join(filepath.Dir(dir), "get-secret.sh")},
		"path":     {"pass", "show", "$KEY"},
		"absolute": {"/usr/bin/pass"},
		"home":     {filepath.Join(home, "bin", "get-secret"), "~/not-expanded"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("commands (-want +got):\n%s", diff)
	}
}

func TestSecretSourceCommandErrors(t *testing.T) {
	tests := map[string]string{
		`["", "$KEY"]`:          "The first element of the command, the program to run, must not be empty.",
		`["~someone/bin/pass"]`: `The command "~someone/bin/pass" starts with ~, which stands for your home folder only when it is followed by a slash or nothing else.`,
	}
	for command, detail := range tests {
		src := "secret_source \"vault\" {\n  command = " + command + "\n}\n"
		_, diags, loader := loadSource(t, map[string]string{"curdle.hcl": src})
		if len(diags) != 1 || diags[0].Summary != "Invalid value" || !strings.Contains(diags[0].Detail, detail) ||
			diags[0].Subject == nil || diags[0].Subject.Start.Line != 2 {
			t.Errorf("%s: want one error on line 2 with detail %q, got:\n%s", command, detail, formatDiags(loader, diags))
		}
	}
}

func TestLoadSkipsDotfiles(t *testing.T) {
	// A .tflint.hcl next to the configuration is TFLint's, and its blocks
	// would be errors in an OpenCurdle configuration.
	cfg, diags, loader := loadSource(t, map[string]string{
		"curdle.hcl":  "env \"dev\" {}\nstack \"app\" {\n  envs = [envs.dev]\n}\n",
		".tflint.hcl": "tflint {\n  required_version = \">= 0.50\"\n}\n",
	})
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	if len(cfg.Instances) != 1 {
		t.Errorf("instances = %d, want 1", len(cfg.Instances))
	}
	for name := range loader.Files() {
		if filepath.Base(name) == ".tflint.hcl" {
			t.Errorf("the loader parsed %s", name)
		}
	}

	// A folder whose only .hcl file is a dotfile has no configuration.
	_, diags, _ = loadSource(t, map[string]string{".tflint.hcl": "tflint {}\n"})
	if !diags.HasErrors() || diags[0].Summary != "No configuration files" {
		t.Errorf("diagnostics = %v", diags)
	}
}

func TestIsConfigFile(t *testing.T) {
	for name, want := range map[string]bool{
		"curdle.hcl":          true,
		"stacks.hcl":          true,
		".tflint.hcl":         false,
		".curdle.hcl":         false,
		"main.tf":             false,
		".terraform.lock.hcl": false,
	} {
		if got := IsConfigFile(name); got != want {
			t.Errorf("IsConfigFile(%q) = %v, want %v", name, got, want)
		}
	}
}

// TestPathsStayInsideTheRepository checks that stacks_dir and data source
// paths can reach other folders of the repository with "..", but cannot
// leave it. Outside a repository they are not bounded, so that a copy without
// the .git folder loads like the checkout it came from.
func TestPathsStayInsideTheRepository(t *testing.T) {
	const config = `stacks_dir = %q
data "json" "d" {
  path = %q
}
env "dev" {}
`
	tests := []struct {
		name      string
		repo      bool
		stacksDir string
		data      string

		// summary is the summary of the error, or empty for none.
		summary string
	}{
		{name: "inside the repository", repo: true, stacksDir: "../stacks", data: "../data/d.json"},
		{name: "stacks folder out of the repository", repo: true, stacksDir: "../../stacks", data: "../data/d.json", summary: "Path outside the repository"},
		{name: "data out of the repository", repo: true, stacksDir: "stacks", data: "../../d.json", summary: "Path outside the repository"},
		{name: "outside a repository", stacksDir: "../../stacks", data: "../../d.json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := map[string]string{
				"outside/repo/infra/curdle.hcl": fmt.Sprintf(config, tt.stacksDir, tt.data),
				"outside/repo/infra/d.json":     "{}",
				"outside/repo/data/d.json":      "{}",
				"outside/d.json":                "{}",
			}
			if tt.repo {
				files["outside/repo/.git/"] = ""
			}
			root := writeTree(t, files)

			_, diags := NewLoader().LoadDir(filepath.Join(root, "outside", "repo", "infra"))
			switch {
			case tt.summary == "" && diags.HasErrors():
				t.Errorf("unexpected errors: %s", diags.Error())
			case tt.summary != "" && (!diags.HasErrors() || diags[0].Summary != tt.summary):
				t.Errorf("got %s, want %q", diags.Error(), tt.summary)
			}
		})
	}
}

// TestAppSourceMayLeaveTheRepository pins that a local app source, unlike the
// stacks folder and data paths, may lead out of the repository, as to a
// sibling checkout of a modules repository. OpenCurdle only writes the path
// down, so the generated files do not depend on what the module holds.
func TestAppSourceMayLeaveTheRepository(t *testing.T) {
	root := writeTree(t, map[string]string{
		"outside/repo/.git/": "",
		"outside/repo/infra/curdle.hcl": `env "dev" {}
stack "app" {
  envs = [envs.dev]
  app {
    source = "../../sibling/mod"
  }
}
`,
		"outside/sibling/mod/main.tf": "",
	})

	cfg, diags := NewLoader().LoadDir(filepath.Join(root, "outside", "repo", "infra"))
	if diags.HasErrors() {
		t.Fatalf("unexpected errors: %s", diags.Error())
	}
	app := cfg.Instances[0].App
	want := string(filepath.Separator) + filepath.Join("outside", "sibling", "mod")
	if !app.Local || !strings.HasSuffix(app.Source, want) {
		t.Errorf("app source = %q (local %t), want a local path ending in %q", app.Source, app.Local, want)
	}
}
