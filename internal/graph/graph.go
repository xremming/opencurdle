// Package graph orders stack instances by their dependencies and selects the
// instances a command runs on.
package graph

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/xremming/opencurdle/internal/config"
)

// Graph holds the dependencies between the instances of a configuration.
type Graph struct {
	instances map[string]*config.Instance

	// ids lists every instance ID in layer order, then by ID.
	ids []string

	deps  map[string][]config.Dependency
	layer map[string]int
}

// Build builds the graph of cfg's instances from the dependencies that
// loading resolved. Loading rejects cycles, so a cycle here means that cfg
// was not made by the loader, and Build returns an error.
func Build(cfg *config.Config) (*Graph, error) {
	g := &Graph{
		instances: map[string]*config.Instance{},
		deps:      map[string][]config.Dependency{},
		layer:     map[string]int{},
	}

	for _, inst := range cfg.Instances {
		g.instances[inst.ID] = inst
		g.ids = append(g.ids, inst.ID)
		g.deps[inst.ID] = inst.Dependencies
	}

	visiting := map[string]bool{}
	for _, id := range g.ids {
		if err := g.computeLayer(id, visiting); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(g.ids, func(a, b string) int {
		return cmp.Or(cmp.Compare(g.layer[a], g.layer[b]), cmp.Compare(a, b))
	})

	return g, nil
}

// computeLayer places an instance one layer after its latest dependency, so
// that every layer only depends on earlier ones.
func (g *Graph) computeLayer(id string, visiting map[string]bool) error {
	if _, ok := g.layer[id]; ok {
		return nil
	}
	if visiting[id] {
		return fmt.Errorf("dependency cycle through %s", id)
	}
	visiting[id] = true

	layer := 0
	for _, dep := range g.deps[id] {
		if err := g.computeLayer(dep.To, visiting); err != nil {
			return err
		}
		layer = max(layer, g.layer[dep.To]+1)
	}
	g.layer[id] = layer

	return nil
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

// Dependencies returns the dependencies of an instance, sorted by ID.
func (g *Graph) Dependencies(id string) []config.Dependency {
	return slices.Clone(g.deps[id])
}
