package config

import (
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
)

// Secrets and outputs of other stacks are not known while stacks are
// generated: expressions see placeholder strings that the renderer turns
// back into references. An expression may move such a value around or insert
// it into a string, but anything that looks at the value, such as a
// function, a comparison or a fallback, would act on the placeholder and
// give a result that is silently wrong in the generated files. Most such
// results still look like a valid reference, so they cannot be told apart
// after evaluation; checkOpaqueUses finds them in the syntax instead.

// opaqueRoots are the names whose values are placeholders, with how
// diagnostics describe them.
var opaqueRoots = map[string]string{
	"secret": "a secret",
	"needs":  "an output of another stack",
}

// opaqueArgs lists the functions that only move their arguments around, and
// which arguments may hold secrets and outputs: the placeholders reach the
// result intact, so the generated reference is still right.
var opaqueArgs = map[string]argPositions{
	"chunklist":    {only: []int{0}},
	"coalescelist": {from: 0},
	"concat":       {from: 0},
	"element":      {only: []int{0}},
	"flatten":      {only: []int{0}},
	"format":       {from: 1},
	"formatlist":   {from: 1},
	"join":         {from: 1},
	"keys":         {only: []int{0}},
	"lookup":       {only: []int{0, 2}},
	"merge":        {from: 0},
	"reverse":      {only: []int{0}},
	"slice":        {only: []int{0}},
	"tolist":       {only: []int{0}},
	"tomap":        {only: []int{0}},
	"tostring":     {only: []int{0}},
	"values":       {only: []int{0}},
	"zipmap":       {only: []int{1}},
}

// argPositions selects function arguments: those listed in only, and every
// argument from index from onwards when from is set.
type argPositions struct {
	from int

	// only is used when set, and from is ignored then.
	only []int
}

func (p argPositions) allows(i int) bool {
	if p.only != nil {
		return slices.Contains(p.only, i)
	}

	return i >= p.from
}

// allowsFrom reports whether every argument from index i onwards is allowed,
// for an argument list expanded with "...".
func (p argPositions) allowsFrom(i int) bool {
	return p.only == nil && i >= p.from
}

// checkOpaqueUses reports the places in expr that would look at the value of
// a secret or of an output of another stack.
func checkOpaqueUses(expr hcl.Expression) hcl.Diagnostics {
	node, ok := expr.(hclsyntax.Node)
	if !ok {
		return nil
	}

	w := &opaqueWalker{}
	return hclsyntax.Walk(node, w)
}

type opaqueWalker struct {
	// iterators holds, for each enclosing for expression, the iterator
	// variable that takes opaque values, with its description. It is empty
	// for loops over known values.
	iterators []map[string]string

	// reported holds the expressions already reported, so that an error
	// inside one, such as the comparison in `secret.x != "" ? a : b`, is not
	// reported again.
	reported []hcl.Range
}

func (w *opaqueWalker) Enter(node hclsyntax.Node) hcl.Diagnostics {
	if n, ok := node.(*hclsyntax.ForExpr); ok {
		// The keys of a collection are known even when its values are not.
		vars := map[string]string{}
		if what := w.opaque(n.CollExpr); what != "" {
			vars[n.ValVar] = what
		}
		w.iterators = append(w.iterators, vars)
	}

	rng := node.Range()
	for _, r := range w.reported {
		if r.ContainsOffset(rng.Start.Byte) {
			return nil
		}
	}

	diags := w.check(node)
	if diags.HasErrors() {
		w.reported = append(w.reported, rng)
	}

	return diags
}

func (w *opaqueWalker) check(node hclsyntax.Node) hcl.Diagnostics {
	switch n := node.(type) {
	case *hclsyntax.ForExpr:
		if n.KeyExpr != nil {
			if what := w.opaque(n.KeyExpr); what != "" {
				return keyDiag(n.KeyExpr.Range(), what)
			}
		}
		if n.CondExpr != nil {
			if what := w.opaque(n.CondExpr); what != "" {
				return opaqueDiag(n.CondExpr.Range(), "A for expression's condition cannot depend on %s, because its value is not known until OpenTofu runs.", what)
			}
		}

	case *hclsyntax.ObjectConsExpr:
		// A key written as a bare name, such as secret in { secret = 1 }, is
		// literal text, and its expression has no variables.
		for _, item := range n.Items {
			if what := w.opaque(item.KeyExpr); what != "" {
				return keyDiag(item.KeyExpr.Range(), what)
			}
		}

	case *hclsyntax.ConditionalExpr:
		if what := w.opaque(n.Condition); what != "" {
			return opaqueDiag(n.Condition.Range(), "A condition cannot depend on %s, because its value is not known until OpenTofu runs.", what)
		}

	case *hclsyntax.BinaryOpExpr:
		for _, operand := range []hclsyntax.Expression{n.LHS, n.RHS} {
			if what := w.opaque(operand); what != "" {
				return opaqueDiag(operand.Range(), "An operator cannot be applied to %s, because its value is not known until OpenTofu runs.", what)
			}
		}

	case *hclsyntax.UnaryOpExpr:
		if what := w.opaque(n.Val); what != "" {
			return opaqueDiag(n.Val.Range(), "An operator cannot be applied to %s, because its value is not known until OpenTofu runs.", what)
		}

	case *hclsyntax.IndexExpr:
		if what := w.opaque(n.Key); what != "" {
			return opaqueDiag(n.Key.Range(), "%s cannot be used as an index, because its value is not known until OpenTofu runs.", capitalize(what))
		}

	case *hclsyntax.FunctionCallExpr:
		return w.checkCall(n)
	}

	return nil
}

func (w *opaqueWalker) Exit(node hclsyntax.Node) hcl.Diagnostics {
	if _, ok := node.(*hclsyntax.ForExpr); ok {
		w.iterators = w.iterators[:len(w.iterators)-1]
	}

	return nil
}

func (w *opaqueWalker) checkCall(call *hclsyntax.FunctionCallExpr) hcl.Diagnostics {
	last := len(call.Args) - 1
	for i, arg := range call.Args {
		what := w.opaque(arg)
		if what == "" {
			continue
		}

		switch call.Name {
		case "try":
			// The last argument has no fallback after it, so trying it
			// changes nothing.
			if i == last && !call.ExpandFinal {
				continue
			}
			return opaqueDiag(arg.Range(), "try cannot fall back from %s: whether it has a value is only known when OpenTofu runs, so the fallback would never be used.", what)

		case "can":
			return opaqueDiag(arg.Range(), "can cannot test %s, because whether it has a value is only known when OpenTofu runs.", what)
		}

		// An expanded argument spreads over every position from its own.
		positions, ok := opaqueArgs[call.Name]
		if expanded := i == last && call.ExpandFinal; ok && (expanded && positions.allowsFrom(i) || !expanded && positions.allows(i)) {
			continue
		}

		return opaqueDiag(arg.Range(), "The %s function cannot be applied to %s: its value is not known until OpenTofu runs, so the function would act on a placeholder. Use it as it is, or insert it into a string.", call.Name, what)
	}

	return nil
}

// opaque describes the secret or output that expr refers to, or returns ""
// when it refers to none.
func (w *opaqueWalker) opaque(expr hclsyntax.Expression) string {
	for _, traversal := range expr.Variables() {
		root := traversal.RootName()
		if what, ok := opaqueRoots[root]; ok {
			return what
		}
		for _, vars := range slices.Backward(w.iterators) {
			if what, ok := vars[root]; ok {
				return what
			}
		}
	}

	return ""
}

func opaqueDiag(rng hcl.Range, format string, args ...any) hcl.Diagnostics {
	return hcl.Diagnostics{{
		Severity: hcl.DiagError,
		Summary:  "Invalid use of a secret or output",
		Detail:   fmt.Sprintf(format, args...),
		Subject:  &rng,
	}}
}

// keyDiag reports a secret or an output used as an object key. HCL moves the
// key's marks onto the whole object, so the key could not be told apart from
// the values afterwards.
func keyDiag(rng hcl.Range, what string) hcl.Diagnostics {
	return opaqueDiag(rng, "%s cannot be used as an object key, because its value is not known until OpenTofu runs.", capitalize(what))
}

func capitalize(s string) string {
	if s == "" {
		return s
	}

	return strings.ToUpper(s[:1]) + s[1:]
}
