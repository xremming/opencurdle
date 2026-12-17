package graph

import (
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2/hclsyntax"
)

// Filter matches instances by env and stack name. An empty field matches
// anything. An excluding filter removes what it matches from the selection.
type Filter struct {
	Env, Stack string
	Exclude    bool
}

// ParseFilter parses "env/stack", "env/" (every stack in an env) or "/stack"
// (a stack in every env), each optionally preceded by "!" to exclude what
// it matches.
func ParseFilter(s string) (Filter, error) {
	pattern, exclude := strings.CutPrefix(s, "!")
	prefix := ""
	if exclude {
		prefix = "!"
	}
	env, stack, ok := strings.Cut(pattern, "/")
	switch {
	// An empty filter, such as from a shell variable that is not set, has
	// no name to build the suggestions of the next case from.
	case pattern == "" || pattern == "/":
		return Filter{}, fmt.Errorf("invalid filter %q: name an env, a stack or both, as in \"%sprod/\", \"%s/api\" or \"%sprod/api\"", s, prefix, prefix, prefix)
	case !ok:
		return Filter{}, fmt.Errorf("invalid filter %q: write %q for an env, %q for a stack in every env, or \"%senv/stack\" for one instance", s, s+"/", prefix+"/"+pattern, prefix)
	case env != "" && !hclsyntax.ValidIdentifier(env), stack != "" && !hclsyntax.ValidIdentifier(stack):
		return Filter{}, fmt.Errorf("invalid filter %q: env and stack names contain only letters, digits, underscores and dashes", s)
	}

	return Filter{Env: env, Stack: stack, Exclude: exclude}, nil
}

func (f Filter) String() string {
	if f.Exclude {
		return "!" + f.Env + "/" + f.Stack
	}

	return f.Env + "/" + f.Stack
}

// Matches reports whether the filter's pattern matches an instance of stack
// in env, whether or not the filter excludes it.
func (f Filter) Matches(env, stack string) bool {
	return (f.Env == "" || f.Env == env) && (f.Stack == "" || f.Stack == stack)
}

// Matched reports whether filters select an instance of stack in env by
// themselves, without dependencies: it must match an including filter, or
// there must be none, and it must match no excluding filter.
func Matched(filters []Filter, env, stack string) bool {
	included := !slices.ContainsFunc(filters, func(f Filter) bool { return !f.Exclude })
	for _, f := range filters {
		if f.Matches(env, stack) {
			if f.Exclude {
				return false
			}
			included = true
		}
	}

	return included
}

// Select returns the IDs of the instances to run, in run order.
//
// Without filters every instance is selected. Otherwise the instances that
// Matched selects are, along with their dependencies: all of them when
// withDeps is true, and otherwise only those whose stack sets
// include_with_dependents. Dependencies are followed transitively through
// every kind of edge, including dependencies that are not selected
// themselves. Excluding filters apply last, so an excluded instance is never
// selected, not even as a dependency.
func (g *Graph) Select(filters []Filter, withDeps bool) ([]string, error) {
	if len(filters) == 0 {
		return g.IDs(), nil
	}

	// A filter that matches nothing is most likely a typo, and for an
	// excluding filter, one that would run what it was meant to keep out.
	for _, filter := range filters {
		if !slices.ContainsFunc(g.ids, func(id string) bool {
			return filter.Matches(g.instances[id].Env, g.instances[id].Name)
		}) {
			return nil, fmt.Errorf("the filter %q matches no stack instance", filter)
		}
	}

	selected := map[string]bool{}
	for _, id := range g.ids {
		inst := g.instances[id]
		if Matched(filters, inst.Env, inst.Name) {
			selected[id] = true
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

	ids := slices.DeleteFunc(g.IDs(), func(id string) bool {
		inst := g.instances[id]
		return !selected[id] || slices.ContainsFunc(filters, func(f Filter) bool {
			return f.Exclude && f.Matches(inst.Env, inst.Name)
		})
	})
	if len(ids) == 0 {
		return nil, fmt.Errorf("the filters %q exclude every stack instance they select", filters)
	}

	return ids, nil
}
