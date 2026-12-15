// Package graph orders stack instances by their dependencies and selects the
// instances a command runs on.
package graph

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"

	"github.com/xremming/opencurdle/internal/config"
)

// EdgeKind says why one instance depends on another.
type EdgeKind int

const (
	// EnvOrder edges come from the after argument of the dependent's env.
	EnvOrder EdgeKind = iota

	// Needs edges come from the dependent's needs argument.
	Needs
)

// Edge records that From depends on To, so To is applied first.
type Edge struct {
	From, To string
	Kind     EdgeKind

	// Range is where the edge was declared: the needs argument of From, or
	// the after argument of From's env.
	Range hcl.Range
}

// Graph holds the dependencies between the instances of a configuration.
type Graph struct {
	instances map[string]*config.Instance

	// ids lists every instance ID in layer order, then by ID.
	ids []string

	deps       map[string][]Edge
	dependents map[string][]Edge
	layer      map[string]int
}

// Build builds the graph of cfg's instances. It reports cycles as errors.
func Build(cfg *config.Config) (*Graph, hcl.Diagnostics) {
	g := &Graph{
		instances:  map[string]*config.Instance{},
		deps:       map[string][]Edge{},
		dependents: map[string][]Edge{},
		layer:      map[string]int{},
	}

	byEnv := map[string][]string{}
	for _, inst := range cfg.Instances {
		g.instances[inst.ID] = inst
		g.ids = append(g.ids, inst.ID)
		byEnv[inst.Env] = append(byEnv[inst.Env], inst.ID)
	}

	envs := map[string]*config.Env{}
	for _, env := range cfg.Envs {
		envs[env.ID] = env
	}

	// An env without instances would otherwise break the chain of env order
	// through it, so each env is ordered after the nearest envs that have
	// instances.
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

	for _, inst := range cfg.Instances {
		var edges []Edge
		for _, id := range inst.Needs {
			edges = append(edges, Edge{From: inst.ID, To: id, Kind: Needs, Range: inst.NeedsRange})
		}
		if env := envs[inst.Env]; env != nil {
			for _, a := range resolveAfter(env.ID) {
				for _, id := range byEnv[a] {
					// An explicit needs edge says more than the env order, so
					// it is the one kept for the same pair.
					if !slices.Contains(inst.Needs, id) {
						edges = append(edges, Edge{From: inst.ID, To: id, Kind: EnvOrder, Range: env.AfterRange})
					}
				}
			}
		}

		slices.SortFunc(edges, func(a, b Edge) int { return cmp.Compare(a.To, b.To) })
		g.deps[inst.ID] = edges
		for _, edge := range edges {
			g.dependents[edge.To] = append(g.dependents[edge.To], edge)
		}
	}

	if cycle := g.findCycle(); cycle != nil {
		return nil, hcl.Diagnostics{cycleDiag(cycle)}
	}

	for _, id := range g.ids {
		g.computeLayer(id)
	}
	slices.SortFunc(g.ids, func(a, b string) int {
		return cmp.Or(cmp.Compare(g.layer[a], g.layer[b]), cmp.Compare(a, b))
	})

	return g, nil
}

// computeLayer places an instance one layer after its latest dependency, so
// that every layer only depends on earlier ones.
func (g *Graph) computeLayer(id string) int {
	if layer, ok := g.layer[id]; ok {
		return layer
	}

	layer := 0
	for _, edge := range g.deps[id] {
		layer = max(layer, g.computeLayer(edge.To)+1)
	}
	g.layer[id] = layer

	return layer
}

// findCycle returns the edges of a dependency cycle, or nil when there is
// none.
func (g *Graph) findCycle() []Edge {
	const (
		unvisited = iota
		visiting
		done
	)

	marks := map[string]int{}
	var path, cycle []Edge

	var visit func(id string) bool
	visit = func(id string) bool {
		marks[id] = visiting
		for _, edge := range g.deps[id] {
			switch marks[edge.To] {
			case done:
				continue
			case visiting:
				start := slices.IndexFunc(path, func(e Edge) bool { return e.From == edge.To })
				if start < 0 {
					start = len(path)
				}
				cycle = append(slices.Clone(path[start:]), edge)
				return false
			}

			path = append(path, edge)
			if !visit(edge.To) {
				return false
			}
			path = path[:len(path)-1]
		}
		marks[id] = done

		return true
	}

	ids := slices.Sorted(func(yield func(string) bool) {
		for id := range g.instances {
			if !yield(id) {
				return
			}
		}
	})
	for _, id := range ids {
		if marks[id] == unvisited && !visit(id) {
			return cycle
		}
	}

	return nil
}

func cycleDiag(cycle []Edge) *hcl.Diagnostic {
	ids := []string{cycle[0].From}
	var reasons []string
	subject := cycle[0].Range
	foundNeeds := false
	for _, edge := range cycle {
		ids = append(ids, edge.To)
		switch edge.Kind {
		case Needs:
			reasons = append(reasons, fmt.Sprintf("%s needs %s (%s)", edge.From, edge.To, edge.Range))
			// The needs argument is usually what to change, so point there.
			if !foundNeeds {
				subject, foundNeeds = edge.Range, true
			}
		case EnvOrder:
			reasons = append(reasons, fmt.Sprintf("%s comes after %s through env order (%s)", edge.From, edge.To, edge.Range))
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

// IDs returns every instance ID in run order: by layer, then by ID.
func (g *Graph) IDs() []string {
	return slices.Clone(g.ids)
}

// Instance returns the instance with the given ID, or nil.
func (g *Graph) Instance(id string) *config.Instance {
	return g.instances[id]
}

// Layer returns the layer of an instance. Instances in layer 0 have no
// dependencies, and every other instance depends only on earlier layers.
func (g *Graph) Layer(id string) int {
	return g.layer[id]
}

// Dependencies returns the edges from an instance to the instances it
// depends on, sorted by ID.
func (g *Graph) Dependencies(id string) []Edge {
	return slices.Clone(g.deps[id])
}
