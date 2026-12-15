package main

import (
	"encoding/json"
	"io"

	"github.com/xremming/opencurdle/internal/config"
	"github.com/xremming/opencurdle/internal/graph"
)

// The JSON printed by list --json and graph --json is a documented contract
// (see the CLI reference): fields are only added, never renamed or removed
// without a note in the release notes.

type listEntryJSON struct {
	ID    string `json:"id"`
	Env   string `json:"env"`
	Stack string `json:"stack"`
	Dir   string `json:"dir"`
	// Selected is false for instances that only run as dependencies of
	// selected ones.
	Selected bool     `json:"selected"`
	Needs    []string `json:"needs"`
}

type graphJSON struct {
	Nodes []graphNodeJSON `json:"nodes"`
	Edges []graphEdgeJSON `json:"edges"`
}

type graphNodeJSON struct {
	ID       string `json:"id"`
	Env      string `json:"env"`
	Stack    string `json:"stack"`
	Dir      string `json:"dir"`
	Selected bool   `json:"selected"`
	// Included is true for the instances that list, init, plan and apply
	// would run with the same filters: the selected ones and the
	// dependencies they bring along.
	Included              bool `json:"included"`
	IncludeWithDependents bool `json:"include_with_dependents"`
}

type graphEdgeJSON struct {
	// From is the dependency, which runs first, and To the dependent, as in
	// the arrows of the DOT output.
	From   string `json:"from"`
	To     string `json:"to"`
	Reason string `json:"reason"`
}

// matchedIDs returns the instances that match a filter. Without filters,
// every instance counts as matched, as in Select.
func matchedIDs(g *graph.Graph, args []string) map[string]bool {
	matched := map[string]bool{}
	var filters []graph.Filter
	for _, arg := range args {
		// The filters were parsed once already, so they are valid here.
		if filter, err := graph.ParseFilter(arg); err == nil {
			filters = append(filters, filter)
		}
	}
	for _, id := range g.IDs() {
		inst := g.Instance(id)
		matched[id] = len(filters) == 0
		for _, filter := range filters {
			if filter.Matches(inst.Env, inst.Name) {
				matched[id] = true
			}
		}
	}

	return matched
}

func listJSON(cfg *config.Config, g *graph.Graph, selected []string, matched map[string]bool) []listEntryJSON {
	out := []listEntryJSON{}
	for _, id := range selected {
		inst := g.Instance(id)
		out = append(out, listEntryJSON{
			ID:       id,
			Env:      inst.Env,
			Stack:    inst.Name,
			Dir:      stackPath(cfg, inst.Dir),
			Selected: matched[id],
			Needs:    orEmpty(inst.Needs),
		})
	}

	return out
}

func graphToJSON(cfg *config.Config, g *graph.Graph, selected []string, matched map[string]bool) graphJSON {
	included := map[string]bool{}
	for _, id := range selected {
		included[id] = true
	}

	out := graphJSON{Nodes: []graphNodeJSON{}, Edges: []graphEdgeJSON{}}
	for _, id := range g.IDs() {
		inst := g.Instance(id)
		out.Nodes = append(out.Nodes, graphNodeJSON{
			ID:                    id,
			Env:                   inst.Env,
			Stack:                 inst.Name,
			Dir:                   stackPath(cfg, inst.Dir),
			Selected:              matched[id],
			Included:              included[id],
			IncludeWithDependents: inst.IncludeWithDependents,
		})
		// Unlike the DOT output, which draws env order once between
		// clusters, every edge is listed, so that a program can find all
		// dependents of an instance.
		for _, edge := range g.Dependencies(id) {
			reason := "needs"
			if edge.Kind == graph.EnvOrder {
				reason = "after"
			}
			out.Edges = append(out.Edges, graphEdgeJSON{From: edge.To, To: edge.From, Reason: reason})
		}
	}

	return out
}

func writeJSON(w io.Writer, v any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(v)
}
