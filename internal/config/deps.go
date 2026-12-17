package config

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
)

// DependencyKind says why one instance depends on another.
type DependencyKind int

const (
	// EnvOrderDependency comes from the after argument of the dependent's
	// env.
	EnvOrderDependency DependencyKind = iota

	// NeedsDependency comes from the dependent's needs argument.
	NeedsDependency
)

// Dependency records that From depends on To, so To is applied first.
type Dependency struct {
	From, To string
	Kind     DependencyKind

	// Range is where the dependency was declared: the needs argument of
	// From, or the after argument of From's env.
	Range hcl.Range
}

// resolveDependencies sets the dependencies of every instance and reports a
// cycle among them. Doing this while loading, rather than when the run order
// is built, makes every command reject a configuration whose instances can
// never all be applied.
func (st *state) resolveDependencies(cfg *Config) {
	byEnv := map[string][]string{}
	for _, inst := range cfg.Instances {
		byEnv[inst.Env] = append(byEnv[inst.Env], inst.ID)
	}

	envs := map[string]*Env{}
	for _, env := range cfg.Envs {
		envs[env.ID] = env
	}

	// An env without instances would otherwise break the chain of env order
	// through it, so each env is ordered after the nearest envs that have
	// instances. Loading has already rejected cycles in env order, so this
	// terminates.
	after := map[string][]string{}
	var resolveAfter func(id string) []string
	resolveAfter = func(id string) []string {
		if resolved, ok := after[id]; ok {
			return resolved
		}
		var resolved []string
		if env := envs[id]; env != nil {
			for _, a := range env.After {
				if len(byEnv[a]) > 0 {
					resolved = append(resolved, a)
				} else {
					resolved = append(resolved, resolveAfter(a)...)
				}
			}
		}
		slices.Sort(resolved)
		resolved = slices.Compact(resolved)
		after[id] = resolved

		return resolved
	}

	byID := map[string]*Instance{}
	ids := make([]string, 0, len(cfg.Instances))
	edges := map[string][]string{}
	for _, inst := range cfg.Instances {
		byID[inst.ID] = inst
		ids = append(ids, inst.ID)

		var deps []Dependency
		for _, id := range inst.Needs {
			deps = append(deps, Dependency{From: inst.ID, To: id, Kind: NeedsDependency, Range: inst.NeedsRange})
		}
		if env := envs[inst.Env]; env != nil {
			for _, a := range resolveAfter(env.ID) {
				for _, id := range byEnv[a] {
					// An explicit needs dependency says more than the env
					// order, so it is the one kept for the same pair.
					if !slices.Contains(inst.Needs, id) {
						deps = append(deps, Dependency{From: inst.ID, To: id, Kind: EnvOrderDependency, Range: env.AfterRange})
					}
				}
			}
		}

		slices.SortFunc(deps, func(a, b Dependency) int { return cmp.Compare(a.To, b.To) })
		inst.Dependencies = deps
		for _, dep := range deps {
			edges[inst.ID] = append(edges[inst.ID], dep.To)
		}
	}

	// Sorting makes the reported cycle the same on every run.
	slices.Sort(ids)
	_, cycle := topoSort(ids, edges)
	if cycle == nil {
		return
	}

	// Each pair of instances has at most one dependency, so the cycle of
	// IDs maps back to the dependencies that form it.
	deps := make([]Dependency, 0, len(cycle)-1)
	for i := range len(cycle) - 1 {
		from := byID[cycle[i]]
		idx := slices.IndexFunc(from.Dependencies, func(d Dependency) bool { return d.To == cycle[i+1] })
		deps = append(deps, from.Dependencies[idx])
	}
	st.diags = append(st.diags, cycleDiag(deps))
}

func cycleDiag(cycle []Dependency) *hcl.Diagnostic {
	ids := []string{cycle[0].From}
	var reasons []string
	subject := cycle[0].Range
	foundNeeds := false
	for _, dep := range cycle {
		ids = append(ids, dep.To)
		switch dep.Kind {
		case NeedsDependency:
			reasons = append(reasons, fmt.Sprintf("%s needs %s (%s)", dep.From, dep.To, dep.Range))
			// The needs argument is usually what to change, so point there.
			if !foundNeeds {
				subject, foundNeeds = dep.Range, true
			}
		case EnvOrderDependency:
			reasons = append(reasons, fmt.Sprintf("%s comes after %s through env order (%s)", dep.From, dep.To, dep.Range))
		}
	}

	return &hcl.Diagnostic{
		Severity: hcl.DiagError,
		Summary:  "Cycle in stack dependencies",
		Detail: fmt.Sprintf("Stack instances cannot depend on themselves: %s. Here, %s.",
			strings.Join(ids, " → "), strings.Join(reasons, "; ")),
		Subject: subject.Ptr(),
	}
}
