package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"
)

// outputReader resolves references to outputs of the stack instances an
// instance needs, such as needs.database.connection_name, in the places where
// OpenTofu evaluates expressions: app arguments and provider configuration.
// The outputs are not known when generating, so each reference becomes a
// placeholder that the renderer turns into a terraform_remote_state lookup.
//
// The needs argument stays a plain list of stack instances; the needs name in
// expressions is derived from it. Each needed instance is available by its
// stack name, such as needs.dns for global/dns, and by its ID, such as
// needs["global/dns"], which is the only way to refer to it when two needed
// instances share a stack name.
type outputReader struct {
	// needs maps the keys of the needs name to instance IDs.
	needs map[string]string

	// ambiguous maps stack names that several needed instances share to
	// their IDs.
	ambiguous map[string][]string

	// unavailable is set when the needs list could not be evaluated, so that
	// references to it are not reported as errors of their own.
	unavailable bool

	// reads holds the range of the first reference to each instance whose
	// outputs are read.
	reads map[string]hcl.Range
}

func newOutputReader() *outputReader {
	return &outputReader{needs: map[string]string{}, ambiguous: map[string][]string{}, reads: map[string]hcl.Range{}}
}

// setNeeds makes the needed instances available.
func (r *outputReader) setNeeds(ids []string, failed bool) {
	r.unavailable = failed
	byName := map[string][]string{}
	for _, id := range ids {
		r.needs[id] = id
		_, name, _ := strings.Cut(id, "/")
		byName[name] = append(byName[name], id)
	}
	for name, ids := range byName {
		if len(ids) == 1 {
			r.needs[name] = ids[0]
		} else {
			slices.Sort(ids)
			r.ambiguous[name] = ids
		}
	}
}

// list returns the instances whose outputs were read, sorted by ID.
func (r *outputReader) list() []OutputRead {
	var reads []OutputRead
	for _, id := range sortedKeys(r.reads) {
		reads = append(reads, OutputRead{Instance: id, Range: r.reads[id]})
	}

	return reads
}

// inject returns ctx with a placeholder for every output that expr reads
// through needs. Only the outputs an expression names are added, because the
// names of another stack's outputs are not known: they may come from its app
// or from OpenTofu files in its folder.
func (r *outputReader) inject(ctx *hcl.EvalContext, expr hcl.Expression) (*hcl.EvalContext, hcl.Diagnostics) {
	type target struct {
		id   string
		tree *outputNode
	}
	targets := map[string]*target{}
	var diags hcl.Diagnostics
	errorf := func(rng hcl.Range, summary, format string, args ...any) {
		diags = append(diags, &hcl.Diagnostic{
			Severity: hcl.DiagError,
			Summary:  summary,
			Detail:   fmt.Sprintf(format, args...),
			Subject:  &rng,
		})
	}

	uses := false
	for _, t := range expr.Variables() {
		if t.RootName() != "needs" {
			continue
		}
		uses = true
		rng := t.SourceRange()
		if r.unavailable {
			continue
		}

		var key string
		if len(t) > 1 {
			key, _ = traversalStepName(t[1])
		}
		if key == "" {
			errorf(rng, "Invalid reference to needs",
				"Name a needed stack and one of its outputs, such as needs.database.connection_name.")
			continue
		}
		if ids, ok := r.ambiguous[key]; ok {
			errorf(rng, "Ambiguous stack name",
				"This stack instance needs several instances of the stack %s: %s. Refer to one by its ID, such as needs[%q].",
				key, joinList(ids), ids[0])
			continue
		}
		id, ok := r.needs[key]
		if !ok {
			errorf(rng, "Stack not in needs",
				"This stack instance does not need %s, so it cannot read its outputs. Add the stack to needs first.", key)
			continue
		}
		rest := t[2:]
		if len(rest) == 0 {
			errorf(rng, "Missing output name",
				"Outputs of %s are read one at a time; name the output, such as needs.%s.name.", id, key)
			continue
		}

		tg := targets[key]
		if tg == nil {
			tg = &target{id: id, tree: &outputNode{}}
			targets[key] = tg
		}
		if err := tg.tree.insert(outputSteps(rest)); err != nil {
			errorf(rng, "Conflicting uses of an output",
				"%s. Use the whole output or parts of it, or give %s a separate output for the part.", err, id)
			continue
		}
		if _, seen := r.reads[id]; !seen {
			r.reads[id] = rng
		}
	}
	if !uses || diags.HasErrors() {
		return ctx, diags
	}

	vars := maps.Clone(ctx.Variables)
	if r.unavailable {
		vars["needs"] = cty.DynamicVal
	} else {
		attrs := map[string]cty.Value{}
		for key, tg := range targets {
			attrs[key] = tg.tree.value(tg.id, "")
		}
		vars["needs"] = cty.ObjectVal(attrs)
	}

	return &hcl.EvalContext{Variables: vars, Functions: ctx.Functions}, diags
}

// outputStep is one step of the path into an output: its key in the object
// the placeholder value is built from, and how OpenTofu writes it.
type outputStep struct {
	key, text string
}

// outputSteps converts the literal attribute and index steps of a traversal.
func outputSteps(t hcl.Traversal) []outputStep {
	var steps []outputStep
	for _, step := range t {
		switch s := step.(type) {
		case hcl.TraverseAttr:
			steps = append(steps, outputStep{key: s.Name, text: "." + s.Name})
		case hcl.TraverseIndex:
			key := s.Key
			switch {
			case key.Type() == cty.String && key.IsKnown() && !key.IsNull():
				name := key.AsString()
				if hclIdentifier(name) && len(steps) == 0 {
					steps = append(steps, outputStep{key: name, text: "." + name})
				} else {
					steps = append(steps, outputStep{key: name, text: "[" + quoteHCL(name) + "]"})
				}
			case key.Type() == cty.Number && key.IsKnown() && !key.IsNull():
				n := key.AsBigFloat().Text('f', -1)
				steps = append(steps, outputStep{key: n, text: "[" + n + "]"})
			default:
				return steps
			}
		default:
			return steps
		}
	}

	return steps
}

// outputNode builds the object that stands in for a stack's outputs in one
// expression. Leaves are placeholders; inner nodes are objects, which HCL
// also indexes with numbers and strings.
type outputNode struct {
	text     string
	leaf     bool
	children map[string]*outputNode
}

func (n *outputNode) insert(steps []outputStep) error {
	node, path := n, ""
	for _, step := range steps {
		path += step.text
		if node.leaf {
			return fmt.Errorf("the output %s is used both as a whole and in parts", strings.TrimPrefix(strings.TrimSuffix(path, step.text), "."))
		}
		if node.children == nil {
			node.children = map[string]*outputNode{}
		}
		child := node.children[step.key]
		if child == nil {
			child = &outputNode{text: step.text}
			node.children[step.key] = child
		}
		node = child
	}
	if len(node.children) > 0 {
		return fmt.Errorf("the output %s is used both as a whole and in parts", strings.TrimPrefix(path, "."))
	}
	node.leaf = true

	return nil
}

func (n *outputNode) value(instance, path string) cty.Value {
	path += n.text
	if n.leaf {
		ref := OutputRef{Instance: instance, Path: path}
		return cty.StringVal(OutputPlaceholder(ref)).Mark(ref)
	}

	attrs := map[string]cty.Value{}
	for key, child := range n.children {
		attrs[key] = child.value(instance, path)
	}

	return cty.ObjectVal(attrs)
}

// quoteHCL writes s as an HCL string literal inside a template, escaping
// the sequences that would start an interpolation or a directive.
func quoteHCL(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	quoted := strings.TrimSuffix(b.String(), "\n")

	return EscapeTemplate(quoted)
}

// formatPath writes a path into a value as HCL index steps, such as
// ["tenants"][0]["name"], or "" for the value itself.
func formatPath(path cty.Path) string {
	var b strings.Builder
	for _, step := range path {
		switch s := step.(type) {
		case cty.GetAttrStep:
			b.WriteString("[" + quoteHCL(s.Name) + "]")
		case cty.IndexStep:
			switch {
			case s.Key.Type() == cty.String && s.Key.IsKnown() && !s.Key.IsNull():
				b.WriteString("[" + quoteHCL(s.Key.AsString()) + "]")
			case s.Key.Type() == cty.Number && s.Key.IsKnown() && !s.Key.IsNull():
				b.WriteString("[" + s.Key.AsBigFloat().Text('f', -1) + "]")
			default:
				b.WriteString("[?]")
			}
		}
	}

	return b.String()
}

func hclIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		letter := r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if !letter && (i == 0 || (r != '-' && (r < '0' || r > '9'))) {
			return false
		}
	}

	return true
}
