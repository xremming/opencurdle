package graph

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/xremming/opencurdle/internal/config"
)

// WriteDOT writes the graph in Graphviz's DOT language. Edges point from a
// dependency to its dependents, in the order instances are applied. Each env
// is a cluster, and env order is drawn as one dashed edge between clusters
// instead of an edge for every pair of instances.
//
// When selected is not nil, it holds the instances a run would include, as
// Select returns them. Those that matched holds, which the filters select by
// themselves, are filled, the dependencies that only run along with them
// have a lighter fill and a dashed border, and the others are grey. Stacks
// that set include_with_dependents have a double border.
func (g *Graph) WriteDOT(w io.Writer, selected []string, matched map[string]bool) error {
	var b strings.Builder
	b.WriteString("digraph curdle {\n")
	b.WriteString("  compound=true;\n")
	b.WriteString("  rankdir=LR;\n")
	b.WriteString("  node [shape=box];\n")

	var envs []string
	byEnv := map[string][]string{}
	for _, id := range g.ids {
		env := g.instances[id].Env
		if _, ok := byEnv[env]; !ok {
			envs = append(envs, env)
		}
		byEnv[env] = append(byEnv[env], id)
	}
	slices.Sort(envs)

	for _, env := range envs {
		fmt.Fprintf(&b, "\n  subgraph %q {\n", "cluster_"+env)
		fmt.Fprintf(&b, "    label=%q;\n", env)
		for _, id := range byEnv[env] {
			var attrs []string
			if g.instances[id].IncludeWithDependents {
				attrs = append(attrs, "peripheries=2")
			}
			switch {
			case selected == nil:
			case !slices.Contains(selected, id):
				attrs = append(attrs, "color=grey", "fontcolor=grey")
			case matched[id]:
				attrs = append(attrs, "style=filled", `fillcolor="#dbe8f5"`)
			default:
				attrs = append(attrs, `style="filled,dashed"`, `fillcolor="#eef4fa"`)
			}
			fmt.Fprintf(&b, "    %q%s;\n", id, attrList(attrs))
		}
		b.WriteString("  }\n")
	}

	b.WriteString("\n")
	envEdges := map[[2]string]bool{}
	for _, id := range g.ids {
		for _, edge := range g.deps[id] {
			switch edge.Kind {
			case config.NeedsDependency:
				fmt.Fprintf(&b, "  %q -> %q;\n", edge.To, edge.From)
			case config.EnvOrderDependency:
				from, to := g.instances[edge.To].Env, g.instances[edge.From].Env
				envEdges[[2]string{from, to}] = true
			}
		}
	}

	pairs := make([][2]string, 0, len(envEdges))
	for pair := range envEdges {
		pairs = append(pairs, pair)
	}
	slices.SortFunc(pairs, func(a, b [2]string) int {
		return strings.Compare(a[0]+"\x00"+a[1], b[0]+"\x00"+b[1])
	})
	for _, pair := range pairs {
		// Graphviz clips an edge between two nodes at the clusters named by
		// ltail and lhead, which draws it between the clusters.
		fmt.Fprintf(&b, "  %q -> %q [ltail=%q, lhead=%q, style=dashed];\n",
			byEnv[pair[0]][0], byEnv[pair[1]][0], "cluster_"+pair[0], "cluster_"+pair[1])
	}

	b.WriteString("}\n")
	_, err := io.WriteString(w, b.String())

	return err
}

func attrList(attrs []string) string {
	if len(attrs) == 0 {
		return ""
	}

	return " [" + strings.Join(attrs, ", ") + "]"
}
