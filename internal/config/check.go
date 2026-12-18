package config

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/typeexpr"
	"github.com/zclconf/go-cty/cty"
)

// The static check in opaque.go rejects the expressions that would act on a
// secret or an output, but values can carry placeholders in other ways: as
// text that a user wrote with \u0000 escapes, or through functions that move
// marks around. checkValue checks every evaluated value once, and
// checkDefaults the defaults in type constraints, so that the renderer, the
// runner and the console can rely on what the placeholders in a loaded
// configuration say:
//
//   - Every string parses with ParseTemplate.
//   - Every placeholder is backed by a SecretRef or OutputRef mark on the
//     value or on one of the collections that contain it.
//   - No map or object key contains a NUL character.
//   - A value marked as a secret or an output on itself still contains a
//     reference.
//
// cty functions that do not handle marks themselves, such as tolist or
// coalescelist, remove the marks of their arguments and put them back on the
// whole result. The elements of such a result carry no marks of their own,
// so only marks on a value itself require a reference, while the marks of
// enclosing collections can back the placeholders inside them.

// checkValue reports the first problem with the placeholders in a value
// evaluated from expr.
func checkValue(val cty.Value, expr hcl.Expression) hcl.Diagnostics {
	p := checkNode(val, nil, nil)
	if p == nil {
		return nil
	}

	return hcl.Diagnostics{{
		Severity: hcl.DiagError,
		Summary:  p.summary,
		Detail:   inElement(p.path, p.detail),
		Subject:  expr.Range().Ptr(),
	}}
}

// checkDefaults reports the first problem with the defaults of optional
// object attributes in the type constraint expr. They fill in the values of
// variables and are written into the generated declarations, so they are held
// to the same rules as every evaluated value.
func checkDefaults(defaults *typeexpr.Defaults, expr hcl.Expression) hcl.Diagnostics {
	if defaults == nil {
		return nil
	}

	for _, name := range slices.Sorted(maps.Keys(defaults.DefaultValues)) {
		p := checkNode(defaults.DefaultValues[name], nil, nil)
		if p == nil {
			p = writableProblem(defaults.DefaultValues[name], name)
		}
		if p == nil {
			continue
		}
		detail := fmt.Sprintf("In the default of the optional attribute %q: %s", name, p.detail)
		if len(p.path) > 0 {
			detail = fmt.Sprintf("In the element %s of the default of the optional attribute %q: %s", formatPath(p.path), name, p.detail)
		}
		return hcl.Diagnostics{{
			Severity: hcl.DiagError,
			Summary:  p.summary,
			Detail:   detail,
			Subject:  expr.Range().Ptr(),
		}}
	}
	for _, key := range slices.Sorted(maps.Keys(defaults.Children)) {
		if diags := checkDefaults(defaults.Children[key], expr); diags.HasErrors() {
			return diags
		}
	}

	return nil
}

// checkLabels reports a NUL character in the labels of a block whose
// definition is at rng. Labels become object keys in the generated files,
// where a NUL would look like a placeholder for a secret or an output.
func checkLabels(labels []string, rng hcl.Range) hcl.Diagnostics {
	for _, label := range labels {
		if strings.Contains(label, "\x00") {
			return hcl.Diagnostics{{
				Severity: hcl.DiagError,
				Summary:  nulSummary,
				Detail:   fmt.Sprintf("The block label %q contains a NUL character. Block labels cannot contain NUL characters, which OpenCurdle uses to stand for secrets and outputs of other stacks.", label),
				Subject:  rng.Ptr(),
			}}
		}
	}

	return nil
}

// valueProblem is a problem with an element of a value.
type valueProblem struct {
	path            cty.Path
	summary, detail string
}

const (
	nulSummary = "Invalid character in string"
	nulDetail  = "Strings cannot contain NUL characters, which OpenCurdle uses to stand for secrets and outputs of other stacks."

	changedDetail = "A function changed %s: its value is not known until OpenTofu runs, so the function acted on a placeholder. Use it as it is, or insert it into a string."
)

func checkNode(v cty.Value, path cty.Path, inherited []any) *valueProblem {
	v, marks := v.Unmark()
	var own []any
	for mark := range marks {
		switch mark.(type) {
		case SecretRef, OutputRef:
			own = append(own, mark)
		}
	}
	// The slice may be shared with the value's siblings.
	all := append(slices.Clip(inherited), own...)

	if !v.IsKnown() || v.IsNull() {
		return nil
	}

	ty := v.Type()
	switch {
	case ty == cty.String:
		return checkString(v.AsString(), path, own, all)

	case ty == cty.Number || ty == cty.Bool:
		if len(own) > 0 {
			return &valueProblem{
				path:    path,
				summary: opaqueSummary,
				detail:  fmt.Sprintf("%s was turned into a number or a bool: its value is not known until OpenTofu runs, so it can only be used as a string.", capitalize(describeRefs(own))),
			}
		}

	case ty.IsListType() || ty.IsSetType() || ty.IsTupleType():
		i := 0
		for it := v.ElementIterator(); it.Next(); i++ {
			_, elem := it.Element()
			if p := checkNode(elem, path.Copy().IndexInt(i), all); p != nil {
				return p
			}
		}

	case ty.IsMapType() || ty.IsObjectType():
		for it := v.ElementIterator(); it.Next(); {
			key, elem := it.Element()
			name := key.AsString()
			if p := checkKey(name, path); p != nil {
				return p
			}
			elemPath := path.Copy().GetAttr(name)
			if ty.IsMapType() {
				elemPath = path.Copy().IndexString(name)
			}
			if p := checkNode(elem, elemPath, all); p != nil {
				return p
			}
		}
	}

	return nil
}

func checkString(s string, path cty.Path, own, all []any) *valueProblem {
	t, err := ParseTemplate(s)
	if err != nil {
		if len(all) > 0 {
			return &valueProblem{path: path, summary: opaqueSummary, detail: fmt.Sprintf(changedDetail, describeRefs(all))}
		}
		return &valueProblem{path: path, summary: nulSummary, detail: nulDetail}
	}

	for _, p := range t {
		var ref any
		switch {
		case p.Secret != "":
			ref = SecretRef{Name: p.Secret}
		case p.Output != nil:
			ref = *p.Output
		default:
			continue
		}
		// A placeholder that no mark backs was written by hand or read
		// from data, or made by changing the text of another one.
		if !slices.Contains(all, ref) {
			return &valueProblem{path: path, summary: nulSummary, detail: nulDetail}
		}
	}

	if len(own) > 0 && !t.HasRefs() {
		return &valueProblem{path: path, summary: opaqueSummary, detail: fmt.Sprintf(changedDetail, describeRefs(own))}
	}

	return nil
}

// checkKey checks a key of the map or object at path. HCL moves the marks of
// a key onto the whole object, so a key cannot be checked against them.
func checkKey(key string, path cty.Path) *valueProblem {
	if !strings.Contains(key, "\x00") {
		return nil
	}

	t, err := ParseTemplate(key)
	if err == nil && t.HasRefs() {
		var refs []any
		for _, p := range t {
			if p.Secret != "" {
				refs = append(refs, SecretRef{Name: p.Secret})
			} else if p.Output != nil {
				refs = append(refs, *p.Output)
			}
		}
		return &valueProblem{
			path:    path,
			summary: opaqueSummary,
			detail:  fmt.Sprintf("%s cannot be used as an object key, because its value is not known until OpenTofu runs.", capitalize(describeRefs(refs))),
		}
	}

	return &valueProblem{path: path, summary: nulSummary, detail: nulDetail}
}

// describeRefs describes the secrets and outputs that marks name, as
// opaqueRoots does.
func describeRefs(refs []any) string {
	for _, ref := range refs {
		if _, ok := ref.(SecretRef); ok {
			return opaqueRoots["secret"]
		}
	}

	return opaqueRoots["needs"]
}

// inElement prefixes a diagnostic's detail with the element it is about,
// unless that is the whole value.
func inElement(path cty.Path, detail string) string {
	if len(path) == 0 {
		return detail
	}

	return fmt.Sprintf("In the element %s: %s", formatPath(path), detail)
}

// checkWritable reports an unknown or infinite value that is written to the
// generated files as the value of the argument name. Other values, such as
// those of locals, may be infinite while they are only used to compute
// others.
func checkWritable(val cty.Value, expr hcl.Expression, name string) hcl.Diagnostics {
	problem := writableProblem(val, name)
	if problem == nil {
		return nil
	}

	return hcl.Diagnostics{{
		Severity: hcl.DiagError,
		Summary:  problem.summary,
		Detail:   inElement(problem.path, problem.detail),
		Subject:  expr.Range().Ptr(),
	}}
}

// writableProblem returns the first unknown or infinite element of val, the
// value of name, or nil when there is none.
func writableProblem(val cty.Value, name string) *valueProblem {
	var problem *valueProblem
	_ = cty.Walk(val, func(path cty.Path, v cty.Value) (bool, error) {
		if problem != nil {
			return false, nil
		}
		v, _ = v.Unmark()
		switch {
		case !v.IsKnown():
			problem = &valueProblem{path: path.Copy(), summary: "Invalid value", detail: fmt.Sprintf("The value of %q must be known when generating stacks.", name)}
		case v.IsNull():
		case v.Type() == cty.Number && v.AsBigFloat().IsInf():
			problem = &valueProblem{path: path.Copy(), summary: "Invalid value", detail: fmt.Sprintf("The value of %q is infinite, which cannot be written to the generated files or to JSON.", name)}
		}
		return problem == nil, nil
	})

	return problem
}

// checkLiteral reports a template sequence in a string or an object key of
// a backend setting, the value of the argument name. OpenTofu reads backend
// settings as templates and Terraform reads them literally, so an escaped
// sequence would reach one of them with its escape, and an unescaped one would
// start an interpolation in the other.
func checkLiteral(val cty.Value, expr hcl.Expression, name string) hcl.Diagnostics {
	var problem *valueProblem
	report := func(path cty.Path, s string) {
		for _, seq := range []string{"${", "%{"} {
			if problem == nil && strings.Contains(s, seq) {
				problem = &valueProblem{path: path.Copy(), detail: fmt.Sprintf(
					"The value of %q contains %q. OpenTofu reads backend settings as templates and Terraform reads them literally, so the generated files could not give both tools the same value. Backend settings cannot contain \"${\" or \"%%{\".",
					name, seq)}
			}
		}
	}
	_ = cty.Walk(val, func(path cty.Path, v cty.Value) (bool, error) {
		v, _ = v.Unmark()
		switch {
		case !v.IsKnown() || v.IsNull():
		case v.Type() == cty.String:
			report(path, v.AsString())
		case v.Type().IsMapType() || v.Type().IsObjectType():
			for _, key := range slices.Sorted(maps.Keys(v.AsValueMap())) {
				report(path, key)
			}
		}
		return problem == nil, nil
	})
	if problem == nil {
		return nil
	}

	return hcl.Diagnostics{{
		Severity: hcl.DiagError,
		Summary:  "Template sequence in backend configuration",
		Detail:   inElement(problem.path, problem.detail),
		Subject:  expr.Range().Ptr(),
	}}
}
