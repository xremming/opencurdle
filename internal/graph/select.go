package graph

import (
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2/hclsyntax"
)

// Filter matches instances by env and stack name. An empty field matches
// anything.
type Filter struct {
	Env, Stack string
}

// ParseFilter parses "env/stack", "env/" (every stack in an env) or "/stack"
// (a stack in every env).
func ParseFilter(s string) (Filter, error) {
	env, stack, ok := strings.Cut(s, "/")
	switch {
	case !ok:
		return Filter{}, fmt.Errorf("invalid filter %q: write %q for an env, %q for a stack in every env, or \"env/stack\" for one instance", s, s+"/", "/"+s)
	case env == "" && stack == "":
		return Filter{}, fmt.Errorf("invalid filter %q: name an env, a stack or both", s)
	case env != "" && !hclsyntax.ValidIdentifier(env), stack != "" && !hclsyntax.ValidIdentifier(stack):
		return Filter{}, fmt.Errorf("invalid filter %q: env and stack names contain only letters, digits, underscores and dashes", s)
	}

	return Filter{Env: env, Stack: stack}, nil
}

func (f Filter) String() string {
	return f.Env + "/" + f.Stack
}

// Matches reports whether the filter matches an instance of stack in env.
func (f Filter) Matches(env, stack string) bool {
	return (f.Env == "" || f.Env == env) && (f.Stack == "" || f.Stack == stack)
}

// Select returns the IDs of the instances to run, in run order.
//
// Without filters every instance is selected. Otherwise the instances that
// match a filter are selected, along with their dependencies: all of them
// when withDeps is true, and otherwise only those whose stack sets
// include_with_dependents. Dependencies are followed transitively through
// every kind of edge, including dependencies that are not selected
// themselves.
func (g *Graph) Select(filters []Filter, withDeps bool) ([]string, error) {
	if len(filters) == 0 {
		return g.IDs(), nil
	}

	selected := map[string]bool{}
	for _, filter := range filters {
		matched := false
		for _, id := range g.ids {
			inst := g.instances[id]
			if filter.Matches(inst.Env, inst.Name) {
				selected[id] = true
				matched = true
			}
		}
		if !matched {
			return nil, fmt.Errorf("the filter %q matches no stack instance", filter)
		}
	}

	visited := map[string]bool{}
	var walk func(id string)
	walk = func(id string) {
		for _, edge := range g.deps[id] {
			if visited[edge.To] {
				continue
			}
			visited[edge.To] = true
			if withDeps || g.instances[edge.To].IncludeWithDependents {
				selected[edge.To] = true
			}
			walk(edge.To)
		}
	}
	for _, id := range g.ids {
		if selected[id] && !visited[id] {
			visited[id] = true
			walk(id)
		}
	}

	return slices.DeleteFunc(g.IDs(), func(id string) bool { return !selected[id] }), nil
}
