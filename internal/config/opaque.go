package config

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// Secrets and outputs of other stacks are not known while stacks are
// generated: expressions see placeholder strings that the renderer turns
// back into references. An expression may move such a value around or insert
// it into a string, but anything that looks at the value, such as a
// function, a comparison or a fallback, would act on the placeholder and
// give a result that is silently wrong in the generated files. So would
// anything that depends on whether the value is a list, such as a splat or
// concat, because a placeholder is always a string. Most such results still
// look like a valid reference, so they cannot be told apart after
// evaluation; checkOpaqueUses finds them in the syntax instead.

// opaqueRoots are the names whose values are placeholders, with how
// diagnostics describe them.
var opaqueRoots = map[string]string{
	"secret": "a secret",
	"needs":  "an output of another stack",
}

// opaqueArgs lists the functions that only move their arguments around, and
// which arguments may hold secrets and outputs: the placeholders reach the
// result intact, so the generated reference is still right. Most of these
// arguments are collections that the function looks into, so they may only
// hold secrets and outputs in lists and objects that the expression writes
// out; opaqueValues lists the arguments that may also be one themselves.
// Functions whose result depends on the type of an element, such as flatten,
// or that convert types, such as tolist, are not listed.
var opaqueArgs = map[string]argPositions{
	"chunklist":    {only: []int{0}},
	"coalescelist": {from: 0},
	"concat":       {from: 0},
	"element":      {only: []int{0}},
	"format":       {from: 1},
	"formatlist":   {from: 1},
	"join":         {from: 1},
	"keys":         {only: []int{0}},
	"lookup":       {only: []int{0, 2}},
	"merge":        {from: 0},
	"reverse":      {only: []int{0}},
	"slice":        {only: []int{0}},
	"values":       {only: []int{0}},
	"zipmap":       {only: []int{1}},
}

// opaqueValues lists the arguments of the functions in opaqueArgs that may
// be a secret or an output themselves, because the function does not look
// into them: format inserts them into a string, and lookup returns its
// default as it is.
var opaqueValues = map[string]argPositions{
	"format": {from: 1},
	"lookup": {only: []int{2}},
}

// passThrough lists the functions that may return a secret or an output they
// take as it is.
var passThrough = []string{"element", "lookup", "try"}

// structuralFuncs lists the functions that would look at the type or the
// structure of a secret or an output, for which the error explains that.
var structuralFuncs = []string{"flatten", "length", "tolist", "tomap", "toset", "tostring"}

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
	// variable that takes opaque values. It is empty for loops over known
	// values.
	iterators []map[string]iteratorVar

	// reported holds the expressions already reported, so that an error
	// inside one, such as the comparison in `secret.x != "" ? a : b`, is not
	// reported again.
	reported []hcl.Range
}

func (w *opaqueWalker) Enter(node hclsyntax.Node) hcl.Diagnostics {
	if n, ok := node.(*hclsyntax.ForExpr); ok {
		// The keys of a collection are known even when its values are not.
		vars := map[string]iteratorVar{}
		if what := w.opaque(n.CollExpr); what != "" {
			vars[n.ValVar] = iteratorVar{what: what, whole: w.elementWhole(n.CollExpr) != ""}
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
		if what := w.whole(n.CollExpr); what != "" {
			return structureDiag(n.CollExpr.Range(), "A for expression cannot iterate over", what)
		}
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
		// Literal steps after needs are part of the traversal, which the
		// generated reference keeps, so only computed ones get here.
		if what := w.whole(n.Collection); what != "" {
			return structureDiag(n.Collection.Range(), "An element cannot be taken from", what)
		}

	case *hclsyntax.ScopeTraversalExpr:
		// Steps after needs become part of the generated reference, but an
		// iterator that may stand for a placeholder has no steps of its own.
		if len(n.Traversal) > 1 {
			if v, ok := w.iterator(n.Traversal.RootName()); ok && v.whole {
				return structureDiag(n.Range(), "An element cannot be taken from", v.what)
			}
		}

	case *hclsyntax.RelativeTraversalExpr:
		if what := w.whole(n.Source); what != "" {
			return structureDiag(n.Source.Range(), "An element cannot be taken from", what)
		}

	case *hclsyntax.SplatExpr:
		// A splat over a value that is not a list wraps it in one.
		if what := w.whole(n.Source); what != "" {
			return structureDiag(n.Source.Range(), "A splat cannot be applied to", what)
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

		lead := fmt.Sprintf("The %s function cannot be applied to", call.Name)
		positions, ok := opaqueArgs[call.Name]
		expanded := i == last && call.ExpandFinal
		if !ok || expanded && !positions.allowsFrom(i) || !expanded && !positions.allows(i) {
			if slices.Contains(structuralFuncs, call.Name) {
				return structureDiag(arg.Range(), lead, what)
			}
			return opaqueDiag(arg.Range(), "%s %s: its value is not known until OpenTofu runs, so the function would act on a placeholder. Use it as it is, or insert it into a string.", lead, what)
		}

		values, hasValues := opaqueValues[call.Name]
		if !expanded {
			if what := w.whole(arg); what != "" && (!hasValues || !values.allows(i)) {
				return structureDiag(arg.Range(), lead, what)
			}
			continue
		}

		// An expanded argument spreads its elements over every position
		// from its own, so it must be a list, and its elements are the
		// arguments.
		if what := w.whole(arg); what != "" {
			return structureDiag(arg.Range(), `"..." cannot expand`, what)
		}
		if hasValues && values.allowsFrom(i) {
			continue
		}
		elems, known := w.elements(arg)
		if !known {
			return structureDiag(arg.Range(), lead, what)
		}
		for _, elem := range elems {
			if what := w.whole(elem); what != "" {
				return structureDiag(elem.Range(), lead, what)
			}
		}
	}

	if call.Name == "format" || call.Name == "formatlist" {
		return w.checkFormat(call)
	}

	return nil
}

// checkFormat checks the verbs that format a secret or an output in a call
// of format or formatlist. Only %s inserts the placeholder as it is: padding,
// precision and quoting would act on the placeholder's text, and %v writes a
// list or an object that holds one as JSON, which escapes the placeholder's
// NUL characters so that it reads as text. The result would still look like
// a valid string, so the mistake could not always be found afterwards.
func (w *opaqueWalker) checkFormat(call *hclsyntax.FunctionCallExpr) hcl.Diagnostics {
	last := len(call.Args) - 1
	what := ""
	for _, arg := range call.Args[1:] {
		if what = w.opaque(arg); what != "" {
			break
		}
	}
	if what == "" {
		return nil
	}

	format, ok := literalString(call.Args[0])
	if !ok {
		return opaqueDiag(call.Args[0].Range(), "The format string must be a literal when %s is formatted, so that OpenCurdle can check how it is inserted.", what)
	}

	verbs, ok := scanFormat(format)
	if !ok {
		// cty reports the invalid format string itself.
		return nil
	}
	for _, verb := range verbs {
		// An argument expanded with "..." spreads over every position from
		// its own.
		var arg hclsyntax.Expression
		switch {
		case call.ExpandFinal && verb.arg >= last:
			arg = call.Args[last]
		case verb.arg < len(call.Args):
			arg = call.Args[verb.arg]
		default:
			continue
		}
		if what := w.opaque(arg); what != "" && !verb.plain {
			return opaqueDiag(arg.Range(), "The format verb %q cannot be applied to %s: its value is not known until OpenTofu runs, so the verb would act on a placeholder. Use %%s.", verb.raw, what)
		}
	}

	return nil
}

// literalString returns the value of a string literal.
func literalString(expr hclsyntax.Expression) (string, bool) {
	switch e := expr.(type) {
	case *hclsyntax.TemplateExpr:
		if !e.IsStringLiteral() {
			return "", false
		}
		val, diags := e.Value(nil)
		if diags.HasErrors() || val.Type() != cty.String || val.IsNull() {
			return "", false
		}
		return val.AsString(), true
	case *hclsyntax.LiteralValueExpr:
		if e.Val.Type() != cty.String || e.Val.IsNull() {
			return "", false
		}
		return e.Val.AsString(), true
	default:
		return "", false
	}
}

func isLetter(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// formatVerb is a verb of a format string.
type formatVerb struct {
	raw string

	// arg is the index of the call argument the verb formats, where the
	// format string itself is argument 0.
	arg int

	// plain reports that the verb is %s without flags, width or precision,
	// which inserts a string as it is.
	plain bool
}

// scanFormat finds the verbs of a format string with the grammar of cty's
// format function: "%%" is a percent sign, and a verb is "%" followed by
// flags, a width, a precision, an argument index such as [2], and a letter.
// It reports false for a string that cty rejects.
func scanFormat(s string) ([]formatVerb, bool) {
	var verbs []formatVerb
	next := 1
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			continue
		}
		if i+1 < len(s) && s[i+1] == '%' {
			i++
			continue
		}

		start := i
		i++
		digits := func(from int) int {
			for from < len(s) && s[from] >= '0' && s[from] <= '9' {
				from++
			}
			return from
		}

		flagsEnd := i
		for flagsEnd < len(s) && strings.IndexByte("0#+- ", s[flagsEnd]) >= 0 {
			flagsEnd++
		}
		i = flagsEnd
		widthEnd := i
		if i < len(s) && s[i] >= '1' && s[i] <= '9' {
			widthEnd = digits(i)
		}
		i = widthEnd
		precisionEnd := i
		if i < len(s) && s[i] == '.' {
			precisionEnd = digits(i + 1)
		}
		i = precisionEnd

		arg := next
		if i < len(s) && s[i] == '[' {
			end := digits(i + 1)
			if end == i+1 || s[i+1] == '0' || end >= len(s) || s[end] != ']' {
				return nil, false
			}
			n, err := strconv.Atoi(s[i+1 : end])
			if err != nil {
				return nil, false
			}
			arg = n
			i = end + 1
		}

		if i >= len(s) || !isLetter(s[i]) {
			return nil, false
		}
		plain := flagsEnd == start+1 && precisionEnd == flagsEnd && s[i] == 's'
		verbs = append(verbs, formatVerb{raw: s[start : i+1], arg: arg, plain: plain})
		next = arg + 1
	}

	return verbs, true
}

// opaque describes the secret or output that expr refers to, or returns ""
// when it refers to none.
func (w *opaqueWalker) opaque(expr hclsyntax.Expression) string {
	for _, traversal := range expr.Variables() {
		root := traversal.RootName()
		if what, ok := opaqueRoots[root]; ok {
			return what
		}
		if v, ok := w.iterator(root); ok {
			return v.what
		}
	}

	return ""
}

// iteratorVar is an iterator variable whose values hold secrets or outputs.
type iteratorVar struct {
	// what describes the secrets or outputs, as opaque does.
	what string

	// whole reports that a value may be a secret or an output itself,
	// rather than a list or an object that the expression writes out.
	whole bool
}

// iterator returns the iterator variable name, when it is one whose values
// hold secrets or outputs.
func (w *opaqueWalker) iterator(name string) (iteratorVar, bool) {
	for _, vars := range slices.Backward(w.iterators) {
		if v, ok := vars[name]; ok {
			return v, true
		}
	}

	return iteratorVar{}, false
}

// whole describes the secret or output that the value of expr may be as a
// whole, rather than hold in a list or an object that expr writes out, or
// returns "" when it can be neither.
func (w *opaqueWalker) whole(expr hclsyntax.Expression) string {
	switch e := expr.(type) {
	case *hclsyntax.TupleConsExpr, *hclsyntax.ObjectConsExpr, *hclsyntax.ForExpr,
		*hclsyntax.SplatExpr, *hclsyntax.TemplateExpr, *hclsyntax.LiteralValueExpr,
		*hclsyntax.BinaryOpExpr, *hclsyntax.UnaryOpExpr:
		// These make a new value. A secret or an output in an operand is
		// reported where it is used.
		return ""
	case *hclsyntax.ParenthesesExpr:
		return w.whole(e.Expression)
	case *hclsyntax.TemplateWrapExpr:
		// A template that is a single interpolation, such as "${x}", is
		// the interpolated value itself.
		return w.whole(e.Wrapped)
	case *hclsyntax.ConditionalExpr:
		if what := w.whole(e.TrueResult); what != "" {
			return what
		}
		return w.whole(e.FalseResult)
	case *hclsyntax.ScopeTraversalExpr:
		// An iterator over lists or objects that the expression writes out
		// is one of them, but a step into it may reach a secret or an
		// output.
		if v, ok := w.iterator(e.Traversal.RootName()); ok && !v.whole && len(e.Traversal) == 1 {
			return ""
		}
	case *hclsyntax.FunctionCallExpr:
		// Other functions return a new value, or cannot be applied to a
		// secret or an output and are reported themselves.
		if !slices.Contains(passThrough, e.Name) {
			return ""
		}
	}

	return w.opaque(expr)
}

// elementWhole describes the secret or output that an element of the
// collection expr may be as a whole, or returns "" when every element is a
// list or an object that the expression writes out, or holds none.
func (w *opaqueWalker) elementWhole(expr hclsyntax.Expression) string {
	var elems []hclsyntax.Expression
	if obj, ok := expr.(*hclsyntax.ObjectConsExpr); ok {
		for _, item := range obj.Items {
			elems = append(elems, item.ValueExpr)
		}
	} else if list, known := w.elements(expr); known {
		elems = list
	} else {
		return w.opaque(expr)
	}

	for _, elem := range elems {
		if what := w.whole(elem); what != "" {
			return what
		}
	}

	return ""
}

// elements returns the expressions of the elements of a list that expr
// writes out, and false when it does not write them all out.
func (w *opaqueWalker) elements(expr hclsyntax.Expression) ([]hclsyntax.Expression, bool) {
	switch e := expr.(type) {
	case *hclsyntax.TupleConsExpr:
		return e.Exprs, true
	case *hclsyntax.ParenthesesExpr:
		return w.elements(e.Expression)
	case *hclsyntax.ConditionalExpr:
		t, tKnown := w.elements(e.TrueResult)
		f, fKnown := w.elements(e.FalseResult)
		return append(slices.Clip(t), f...), tKnown && fKnown
	case *hclsyntax.ForExpr:
		// The iterator of a loop over secrets and outputs would stand for
		// one, which whole cannot see from outside the loop.
		if e.KeyExpr == nil && w.opaque(e.CollExpr) == "" {
			return []hclsyntax.Expression{e.ValExpr}, true
		}
	}

	return nil, false
}

const opaqueSummary = "Invalid use of a secret or output"

func opaqueDiag(rng hcl.Range, format string, args ...any) hcl.Diagnostics {
	return hcl.Diagnostics{{
		Severity: hcl.DiagError,
		Summary:  opaqueSummary,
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

// structureDiag reports a secret or an output that would be used as a
// collection, or whose type or structure would be looked at. The lead says
// what would do so, such as "A splat cannot be applied to".
func structureDiag(rng hcl.Range, lead, what string) hcl.Diagnostics {
	// A secret's type is known, since a secret source prints a string, and
	// secrets cannot reach the app's module.
	if what == opaqueRoots["secret"] {
		return opaqueDiag(rng, "%s %s: a secret is a string whose value is not known until OpenTofu runs. Use it as it is, or insert it into a string.", lead, what)
	}

	return opaqueDiag(rng, "%s %s, because whether it is a string, a list or an object is only known when OpenTofu runs: it cannot be used as a collection or have its type or structure inspected when the files are generated. Do this in the app's module instead.", lead, what)
}

func capitalize(s string) string {
	if s == "" {
		return s
	}

	return strings.ToUpper(s[:1]) + s[1:]
}
