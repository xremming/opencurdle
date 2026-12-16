package graph

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/hashicorp/hcl/v2"

	"github.com/xremming/opencurdle/internal/config"
)

func loadDir(t *testing.T, dir string) *config.Config {
	t.Helper()

	loader := config.NewLoader()
	cfg, diags := loader.LoadDir(dir)
	if diags.HasErrors() {
		var out strings.Builder
		_ = hcl.NewDiagnosticTextWriter(&out, loader.Files(), 100, false).WriteDiagnostics(diags)
		t.Fatalf("loading %s failed:\n%s", dir, out.String())
	}

	return cfg
}

func loadSource(t *testing.T, src string) *config.Config {
	t.Helper()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "curdle.hcl"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	return loadDir(t, dir)
}

func build(t *testing.T, cfg *config.Config) *Graph {
	t.Helper()

	g, diags := Build(cfg)
	if diags.HasErrors() {
		t.Fatalf("Build failed: %s", diags.Error())
	}

	return g
}

func fixture(t *testing.T) *Graph {
	t.Helper()

	return build(t, loadDir(t, filepath.Join("..", "config", "testdata", "acme")))
}

func TestLayers(t *testing.T) {
	g := fixture(t)

	got := map[string]int{}
	for _, id := range g.IDs() {
		got[id] = g.Layer(id)
	}
	want := map[string]int{
		"global/dns":        0,
		"global/projects":   0,
		"tools/inboxes":     0,
		"local/auth-config": 1,
		"dev/auth-config":   1,
		"dev/network":       1,
		"dev/database":      2,
		"staging/network":   3,
		"staging/database":  4,
		"prod/auth-config":  5,
		"prod/network":      5,
		"prod/database":     6,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("layers (-want +got):\n%s", diff)
	}

	// Every dependency is in an earlier layer.
	for _, id := range g.IDs() {
		for _, edge := range g.Dependencies(id) {
			if g.Layer(edge.To) >= g.Layer(id) {
				t.Errorf("%s (layer %d) depends on %s (layer %d)", id, g.Layer(id), edge.To, g.Layer(edge.To))
			}
		}
	}
}

func TestEdges(t *testing.T) {
	g := fixture(t)

	var got []string
	for _, edge := range g.Dependencies("dev/auth-config") {
		kind := map[EdgeKind]string{Needs: "needs", EnvOrder: "env order"}[edge.Kind]
		got = append(got, edge.To+" by "+kind)
	}
	// The needs edge to global/dns replaces the env order edge to it.
	want := []string{"global/dns by needs", "global/projects by env order"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("dependencies (-want +got):\n%s", diff)
	}
}

func TestCycles(t *testing.T) {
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
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, diags := Build(loadSource(t, tt.src))
			if len(diags) != 1 {
				t.Fatalf("got %d diagnostics, want 1: %s", len(diags), diags.Error())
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

func TestEnvOrderSkipsEnvsWithoutInstances(t *testing.T) {
	g := build(t, loadSource(t, `env "global" {}
env "dev" {
  after = [envs.global]
}
env "staging" {
  after = [envs.dev]
}
env "prod" {
  after = [envs.staging]
}
stack "projects" {
  envs                    = [envs.global]
  include_with_dependents = true
}
stack "api" {
  envs = [envs.dev, envs.prod]
}`))

	if diff := cmp.Diff([]string{"global/projects", "dev/api", "prod/api"}, g.IDs()); diff != "" {
		t.Errorf("order (-want +got):\n%s", diff)
	}

	got, err := g.Select([]Filter{{Env: "prod", Stack: "api"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{"global/projects", "prod/api"}, got); diff != "" {
		t.Errorf("Select (-want +got):\n%s", diff)
	}
}

func TestParseFilter(t *testing.T) {
	tests := []struct {
		in      string
		want    Filter
		wantErr string
	}{
		{in: "prod/api", want: Filter{Env: "prod", Stack: "api"}},
		{in: "prod/", want: Filter{Env: "prod"}},
		{in: "/api", want: Filter{Stack: "api"}},
		{in: "prod", wantErr: `write "prod/" for an env`},
		{in: "/", wantErr: "name an env, a stack or both"},
		{in: "prod/a/b", wantErr: "contain only letters"},
		{in: "pr od/", wantErr: "contain only letters"},
		{in: "!prod/api", want: Filter{Env: "prod", Stack: "api", Exclude: true}},
		{in: "!/api", want: Filter{Stack: "api", Exclude: true}},
		{in: "!prod", wantErr: `write "!prod/" for an env, "!/prod" for a stack in every env, or "!env/stack"`},
		{in: "!/", wantErr: "name an env, a stack or both"},
		{in: "!!prod/", wantErr: "contain only letters"},
		{in: "prod/!api", wantErr: "contain only letters"},
	}

	for _, tt := range tests {
		got, err := ParseFilter(tt.in)
		switch {
		case tt.wantErr != "":
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("ParseFilter(%q) error = %v, want %q", tt.in, err, tt.wantErr)
			}
		case err != nil:
			t.Errorf("ParseFilter(%q) failed: %s", tt.in, err)
		case got != tt.want:
			t.Errorf("ParseFilter(%q) = %#v, want %#v", tt.in, got, tt.want)
		}
	}
}

func TestSelect(t *testing.T) {
	g := fixture(t)

	tests := []struct {
		name     string
		filters  []string
		withDeps bool
		want     []string
	}{
		{
			name: "everything",
			want: g.IDs(),
		},
		{
			name:    "one instance pulls in marked stacks through env order",
			filters: []string{"prod/database"},
			want:    []string{"global/projects", "prod/database"},
		},
		{
			name:    "an instance without dependencies",
			filters: []string{"tools/inboxes"},
			want:    []string{"tools/inboxes"},
		},
		{
			name:    "a marked stack is not added without a dependent",
			filters: []string{"global/dns"},
			want:    []string{"global/dns"},
		},
		{
			name:    "a stack in every env",
			filters: []string{"/network"},
			want:    []string{"global/projects", "dev/network", "staging/network", "prod/network"},
		},
		{
			name:    "an env",
			filters: []string{"staging/"},
			want:    []string{"global/projects", "staging/network", "staging/database"},
		},
		{
			name:     "with dependencies",
			filters:  []string{"dev/database"},
			withDeps: true,
			want:     []string{"global/dns", "global/projects", "dev/network", "dev/database"},
		},
		{
			name:    "several filters",
			filters: []string{"tools/", "dev/network"},
			want:    []string{"global/projects", "tools/inboxes", "dev/network"},
		},
		{
			name:    "an exclusion removes part of a selection",
			filters: []string{"staging/", "!staging/database"},
			want:    []string{"global/projects", "staging/network"},
		},
		{
			name:    "exclusions alone start from every instance",
			filters: []string{"!global/", "!dev/", "!local/", "!staging/"},
			want:    []string{"tools/inboxes", "prod/auth-config", "prod/network", "prod/database"},
		},
		{
			name:    "an exclusion removes marked dependencies",
			filters: []string{"/network", "!global/projects"},
			want:    []string{"dev/network", "staging/network", "prod/network"},
		},
		{
			name:     "an exclusion removes dependencies of --with-deps",
			filters:  []string{"dev/database", "!global/"},
			withDeps: true,
			want:     []string{"dev/network", "dev/database"},
		},
		{
			name:    "an exclusion wins regardless of order",
			filters: []string{"!tools/", "tools/inboxes", "dev/network"},
			want:    []string{"global/projects", "dev/network"},
		},
		{
			name:    "an exclusion outside the selection changes nothing",
			filters: []string{"tools/", "!prod/"},
			want:    []string{"tools/inboxes"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var filters []Filter
			for _, s := range tt.filters {
				filter, err := ParseFilter(s)
				if err != nil {
					t.Fatal(err)
				}
				filters = append(filters, filter)
			}

			got, err := g.Select(filters, tt.withDeps)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("Select (-want +got):\n%s", diff)
			}
		})
	}
}

func TestSelectTransitiveThroughUnmarked(t *testing.T) {
	g := build(t, loadSource(t, `env "dev" {}
stack "base" {
  envs                    = [envs.dev]
  include_with_dependents = true
}
stack "middle" {
  envs  = [envs.dev]
  needs = [stacks.base]
}
stack "top" {
  envs  = [envs.dev]
  needs = [stacks.middle]
}`))

	got, err := g.Select([]Filter{{Env: "dev", Stack: "top"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{"dev/base", "dev/top"}, got); diff != "" {
		t.Errorf("Select (-want +got):\n%s", diff)
	}
}

func TestSelectUnmatchedFilter(t *testing.T) {
	g := fixture(t)

	_, err := g.Select([]Filter{{Env: "prod", Stack: "nope"}}, false)
	if err == nil || !strings.Contains(err.Error(), `"prod/nope" matches no stack instance`) {
		t.Errorf("error = %v", err)
	}
}

func TestSelectUnmatchedExclusion(t *testing.T) {
	g := fixture(t)

	_, err := g.Select([]Filter{{Env: "tools"}, {Env: "prod", Stack: "nope", Exclude: true}}, false)
	if err == nil || !strings.Contains(err.Error(), `"!prod/nope" matches no stack instance`) {
		t.Errorf("error = %v", err)
	}
}

func TestSelectEverythingExcluded(t *testing.T) {
	g := fixture(t)

	_, err := g.Select([]Filter{{Env: "tools"}, {Stack: "inboxes", Exclude: true}}, false)
	if err == nil || !strings.Contains(err.Error(), `["tools/" "!/inboxes"] exclude every stack instance they select`) {
		t.Errorf("error = %v", err)
	}
}

func TestMatched(t *testing.T) {
	tests := []struct {
		filters    []Filter
		env, stack string
		want       bool
	}{
		{nil, "prod", "api", true},
		{[]Filter{{Env: "prod"}}, "prod", "api", true},
		{[]Filter{{Env: "prod"}}, "dev", "api", false},
		{[]Filter{{Stack: "api", Exclude: true}}, "prod", "api", false},
		{[]Filter{{Stack: "api", Exclude: true}}, "prod", "db", true},
		{[]Filter{{Env: "prod"}, {Stack: "api", Exclude: true}}, "prod", "api", false},
		{[]Filter{{Env: "prod"}, {Stack: "api", Exclude: true}}, "dev", "db", false},
	}
	for _, tt := range tests {
		if got := Matched(tt.filters, tt.env, tt.stack); got != tt.want {
			t.Errorf("Matched(%v, %q, %q) = %t, want %t", tt.filters, tt.env, tt.stack, got, tt.want)
		}
	}
}

func TestWriteDOT(t *testing.T) {
	g := fixture(t)

	var first strings.Builder
	if err := g.WriteDOT(&first, []string{"prod/database"}); err != nil {
		t.Fatal(err)
	}
	out := first.String()
	for _, want := range []string{
		"digraph curdle {",
		`subgraph "cluster_prod" {`,
		`"prod/network" -> "prod/database";`,
		`[ltail="cluster_staging", lhead="cluster_prod", style=dashed]`,
		`"prod/database" [style=filled`,
		`"global/projects" [peripheries=2, color=grey`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("DOT output does not contain %q:\n%s", want, out)
		}
	}

	for range 5 {
		var again strings.Builder
		if err := g.WriteDOT(&again, []string{"prod/database"}); err != nil {
			t.Fatal(err)
		}
		if again.String() != out {
			t.Fatal("DOT output is not stable")
		}
	}
}
