package config

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestDependencyCycles(t *testing.T) {
	tests := []struct {
		name   string
		src    string
		ids    string
		line   int
		reason string
	}{
		{
			name: "needs within an env",
			src: `env "dev" {}
stack "a" {
  envs  = [envs.dev]
  needs = [stacks.b]
}
stack "b" {
  envs  = [envs.dev]
  needs = [stacks.a]
}`,
			ids:    "dev/a → dev/b → dev/a",
			line:   4,
			reason: "Here, dev/a needs dev/b",
		},
		{
			name: "needs against env order",
			src: `env "global" {}
env "dev" {
  after = [envs.global]
}
stack "zone" {
  envs  = [envs.global]
  needs = [envs.dev.stacks.app]
}
stack "app" {
  envs = [envs.dev]
}`,
			ids:    "dev/app → global/zone → dev/app",
			line:   7,
			reason: "dev/app comes after global/zone through env order",
		},
		{
			name: "env order through an env without instances",
			src: `env "global" {}
env "shared" {
  after = [envs.global]
}
env "dev" {
  after = [envs.shared]
}
stack "zone" {
  envs  = [envs.global]
  needs = [envs.dev.stacks.app]
}
stack "app" {
  envs = [envs.dev]
}`,
			ids:    "dev/app → global/zone → dev/app",
			line:   10,
			reason: "dev/app comes after global/zone through env order",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, diags, loader := loadSource(t, map[string]string{"curdle.hcl": tt.src})
			if cfg != nil {
				t.Errorf("expected no config when there are errors")
			}
			if len(diags) != 1 {
				t.Fatalf("got %d diagnostics, want 1:\n%s", len(diags), formatDiags(loader, diags))
			}
			diag := diags[0]
			if diag.Summary != "Cycle in stack dependencies" ||
				!strings.Contains(diag.Detail, tt.ids) ||
				!strings.Contains(diag.Detail, tt.reason) {
				t.Errorf("diagnostic = %s: %s", diag.Summary, diag.Detail)
			}
			if diag.Subject == nil || diag.Subject.Start.Line != tt.line {
				t.Errorf("subject = %v, want line %d", diag.Subject, tt.line)
			}
		})
	}
}

func TestDependencies(t *testing.T) {
	cfg, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `env "global" {}
env "dev" {
  after = [envs.global]
}
stack "dns" {
  envs = [envs.global]
}
stack "projects" {
  envs = [envs.global]
}
stack "app" {
  envs  = [envs.dev]
  needs = [envs.global.stacks.dns]
}`})
	if diags.HasErrors() {
		t.Fatalf("loading failed:\n%s", formatDiags(loader, diags))
	}

	var got []string
	for _, inst := range cfg.Instances {
		for _, dep := range inst.Dependencies {
			kind := map[DependencyKind]string{NeedsDependency: "needs", EnvOrderDependency: "env order"}[dep.Kind]
			got = append(got, dep.From+" on "+dep.To+" by "+kind)
		}
	}
	// The needs dependency on global/dns replaces the env order one.
	want := []string{"dev/app on global/dns by needs", "dev/app on global/projects by env order"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("dependencies (-want +got):\n%s", diff)
	}
}
