package config

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

// namespaces lists every top-level name that exists somewhere in the
// language. A reference to one of them in a place where it is not available
// gets an explanation instead of HCL's generic "unknown variable" error.
var namespaces = map[string]string{
	"local":             "",
	"data":              "",
	"envs":              "",
	"env":               "",
	"stack":             "",
	"stacks":            "",
	"params":            " Params cannot refer to other params; use a local value or an env attribute instead.",
	"needs":             " Outputs of needed stacks can only be used in app arguments and provider configuration, where OpenTofu reads them from the other stack's state when it runs.",
	"provider":          "",
	"required_provider": "",
	"secret":            " Secrets can only be used in provider configuration and environment, so that their values are never written to generated files.",
	"secret_source":     "",
}

// opentofuNames explains the top-level names of OpenTofu that do not exist in
// OpenCurdle, which users write when they copy configuration from OpenTofu
// and which HCL would report as unknown, or even suggest data instead of.
var opentofuNames = map[string]string{
	"var":       "var only exists when OpenTofu runs, in hand-written .tf files that read the root variables of a variables block. Use params for values that differ between envs and stacks, or local values for shared ones.",
	"path":      "path.module and the other values of path only exist when OpenTofu runs. Paths in the configuration are relative to the file that sets them.",
	"terraform": "terraform.workspace and the other values of terraform only exist when OpenTofu runs. Stack instances take the place of workspaces, so use env or stack instead.",
	"each":      "each only exists in OpenTofu resources and modules with for_each. Use a for expression to compute a value for each element.",
	"count":     "count only exists in OpenTofu resources and modules with count. Use a for expression to compute a value for each element.",
	"self":      "self only exists in OpenTofu provisioners and connection blocks.",
	"module":    "Outputs of modules only exist when OpenTofu runs. To use an output of another stack, list the stack in needs and refer to needs.<stack>.<output>.",
}

// scope describes which namespaces an expression may reference.
type scope struct {
	// what names the place being evaluated, for diagnostics.
	what string

	allowed []string

	// noStackLabels forbids stack.labels, for the places that the labels are
	// computed from.
	noStackLabels bool

	// outputs resolves references to outputs of needed stack instances
	// through the needs name, which is only available where it is set.
	outputs *outputReader

	// literal forbids the template sequences "${" and "%{" in the strings
	// that evalBody evaluates, for the backend configuration: OpenTofu reads
	// it as templates but Terraform reads it literally, so no generated file
	// could give both tools the same value.
	literal bool
}

func (s scope) with(what string, names ...string) scope {
	return scope{
		what:          what,
		allowed:       append(slices.Clone(s.allowed), names...),
		noStackLabels: s.noStackLabels,
		outputs:       s.outputs,
	}
}

// readingOutputs returns the scope with the outputs of needed stack
// instances available through the needs name.
func (s scope) readingOutputs(r *outputReader) scope {
	s.outputs = r
	return s
}

var (
	noRefScope       = scope{what: "data source arguments"}
	localScope       = scope{what: "local values", allowed: []string{"local", "data"}}
	globalScope      = scope{what: "this argument", allowed: []string{"local", "data"}}
	envRefScope      = globalScope.with("this argument", "envs")
	paramsScope      = scope{what: "params", allowed: []string{"local", "data", "envs", "env", "stack", "stacks", "provider", "required_provider"}, noStackLabels: true}
	labelsScope      = paramsScope.with("labels", "params")
	layerScope       = scope{what: "stack configuration", allowed: slices.Clone(labelsScope.allowed)}
	providerScope    = layerScope.with("provider configuration", "secret")
	environmentScope = layerScope.with("environment variables", "secret")
	secretScope      = layerScope.with("secret arguments", "secret_source")
	stackHeaderScope = envRefScope.with("stack envs")
)

func (s scope) check(expr hcl.Expression) hcl.Diagnostics {
	var diags hcl.Diagnostics
	for _, traversal := range expr.Variables() {
		root := traversal.RootName()
		rng := traversal.SourceRange()

		allowed := slices.Contains(s.allowed, root) || (root == "needs" && s.outputs != nil)
		if hint, known := namespaces[root]; known && !allowed {
			diags = append(diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  "Reference not allowed here",
				Detail:   fmt.Sprintf("%s cannot be referenced in %s.%s", root, s.what, hint),
				Subject:  &rng,
			})
			continue
		}

		if hint, ok := opentofuNames[root]; ok && !allowed {
			diags = append(diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  "Unknown variable",
				Detail:   fmt.Sprintf("There is no variable named %q. %s", root, hint),
				Subject:  &rng,
			})
			continue
		}

		if s.noStackLabels && root == "stack" && len(traversal) > 1 {
			if attr, ok := traversal[1].(hcl.TraverseAttr); ok && attr.Name == "labels" {
				diags = append(diags, &hcl.Diagnostic{
					Severity: hcl.DiagError,
					Summary:  "Reference not allowed here",
					Detail:   fmt.Sprintf("stack.labels cannot be referenced in %s, because the labels are computed from them.", s.what),
					Subject:  &rng,
				})
			}
		}
	}

	return diags
}

// evalExpr checks an expression's references against the scope, evaluates it
// and converts the result to the wanted type. It also checks the placeholders
// in the result, so that every value that leaves it keeps the guarantees
// that checkValue describes.
func evalExpr(expr hcl.Expression, ctx *hcl.EvalContext, s scope, want cty.Type) (cty.Value, hcl.Diagnostics) {
	diags := s.check(expr)
	// A secret or an output that is not allowed here would be reported
	// twice at the same place.
	if !diags.HasErrors() {
		diags = append(diags, checkOpaqueUses(expr)...)
	}
	if diags.HasErrors() {
		return cty.DynamicVal, diags
	}
	if s.outputs != nil {
		var outputDiags hcl.Diagnostics
		ctx, outputDiags = s.outputs.inject(ctx, expr)
		diags = append(diags, outputDiags...)
		if outputDiags.HasErrors() {
			return cty.DynamicVal, diags
		}
	}

	val, valDiags := expr.Value(ctx)
	for _, diag := range valDiags {
		diag.Detail = readablePlaceholders(diag.Detail)
	}
	diags = append(diags, valDiags...)
	if valDiags.HasErrors() {
		return cty.DynamicVal, diags
	}

	if want != cty.DynamicPseudoType {
		var convDiags hcl.Diagnostics
		val, convDiags = convertValue(val, want, expr, ctx)
		diags = append(diags, convDiags...)
		if convDiags.HasErrors() {
			return cty.DynamicVal, diags
		}
	}

	if checkDiags := checkValue(val, expr); checkDiags.HasErrors() {
		return cty.DynamicVal, append(diags, checkDiags...)
	}

	return val, diags
}

// convertValue converts the value of expr to want, reporting a failure at
// expr.
func convertValue(val cty.Value, want cty.Type, expr hcl.Expression, ctx *hcl.EvalContext) (cty.Value, hcl.Diagnostics) {
	converted, err := convert.Convert(val, want)
	if err != nil {
		return cty.DynamicVal, hcl.Diagnostics{{
			Severity:    hcl.DiagError,
			Summary:     "Incorrect value type",
			Detail:      fmt.Sprintf("Invalid value: %s.", err),
			Subject:     expr.Range().Ptr(),
			Expression:  expr,
			EvalContext: ctx,
		}}
	}

	return converted, nil
}

// Placeholders appear in HCL's messages as quoted strings, with their NUL
// bytes escaped.
var (
	quotedSecretPlaceholder = regexp.MustCompile(`\\x00curdle-secret:(.*?)\\x00`)
	quotedOutputPlaceholder = regexp.MustCompile(`\\x00curdle-output:(.*?)\\x01(.*?)\\x00`)
)

// readablePlaceholders replaces the placeholders in a diagnostic's detail
// with the references they stand for, and explains why they cannot be used
// like other values.
func readablePlaceholders(detail string) string {
	replace := func(re *regexp.Regexp, part func(groups []string) StringPart) func(string) string {
		return func(match string) string {
			groups := re.FindStringSubmatch(match)
			// The groups are quoted like the rest of the message, and so is
			// the reference written in their place.
			for i := 1; i < len(groups); i++ {
				unquoted, err := strconv.Unquote(`"` + groups[i] + `"`)
				if err != nil {
					return match
				}
				groups[i] = unquoted
			}
			quoted := strconv.Quote("${" + part(groups).Expr() + "}")
			return quoted[1 : len(quoted)-1]
		}
	}

	replaced := quotedSecretPlaceholder.ReplaceAllStringFunc(detail, replace(quotedSecretPlaceholder, func(groups []string) StringPart {
		return StringPart{Secret: groups[1]}
	}))
	replaced = quotedOutputPlaceholder.ReplaceAllStringFunc(replaced, replace(quotedOutputPlaceholder, func(groups []string) StringPart {
		return StringPart{Output: &OutputRef{Instance: groups[1], Path: groups[2]}}
	}))
	if replaced == detail {
		return detail
	}

	return replaced + " Secrets and outputs of other stacks are only known when OpenTofu runs, so they can only be used as they are or inserted into strings."
}

// evalString evaluates an expression that must produce a known, non-null
// string.
func evalString(attr *hcl.Attribute, ctx *hcl.EvalContext, s scope) (string, hcl.Diagnostics) {
	val, diags := evalExpr(attr.Expr, ctx, s, cty.String)
	if diags.HasErrors() {
		return "", diags
	}

	if d := requireKnown(attr, val); d != nil {
		return "", append(diags, d)
	}

	return val.AsString(), diags
}

// evalBool evaluates an expression that must produce a known, non-null bool.
func evalBool(attr *hcl.Attribute, ctx *hcl.EvalContext, s scope) (bool, hcl.Diagnostics) {
	val, diags := evalExpr(attr.Expr, ctx, s, cty.Bool)
	if diags.HasErrors() {
		return false, diags
	}

	if d := requireKnown(attr, val); d != nil {
		return false, append(diags, d)
	}

	return val.True(), diags
}

// evalStrings evaluates an expression that must produce a list of known,
// non-null strings.
func evalStrings(attr *hcl.Attribute, ctx *hcl.EvalContext, s scope) ([]string, hcl.Diagnostics) {
	val, diags := evalExpr(attr.Expr, ctx, s, cty.List(cty.String))
	if diags.HasErrors() {
		return nil, diags
	}

	if d := requireKnown(attr, val); d != nil {
		return nil, append(diags, d)
	}

	var out []string
	for _, elem := range val.AsValueSlice() {
		if d := requireKnown(attr, elem); d != nil {
			return nil, append(diags, d)
		}
		out = append(out, elem.AsString())
	}

	return out, diags
}

// requireKnown reports a value that is unknown or null. The scopes it is
// used in allow no secrets and outputs, so values are never marked.
func requireKnown(attr *hcl.Attribute, val cty.Value) *hcl.Diagnostic {
	switch {
	case !val.IsKnown():
		return &hcl.Diagnostic{
			Severity: hcl.DiagError,
			Summary:  "Invalid value",
			Detail:   fmt.Sprintf("The value of %q must be known when generating stacks.", attr.Name),
			Subject:  attr.Expr.Range().Ptr(),
		}
	case val.IsNull():
		return &hcl.Diagnostic{
			Severity: hcl.DiagError,
			Summary:  "Invalid value",
			Detail:   fmt.Sprintf("The value of %q must not be null.", attr.Name),
			Subject:  attr.Expr.Range().Ptr(),
		}
	default:
		return nil
	}
}

// refKind is the kind of object a reference expression points to.
type refKind int

const (
	refEnv refKind = iota + 1
	refStack
	refProvider
	refRequiredProvider
	refSecretSource
)

func (k refKind) String() string {
	switch k {
	case refEnv:
		return "an env, such as envs.dev"
	case refStack:
		return "a stack, such as stacks.network"
	case refProvider:
		return "a provider, such as provider.google or provider.aws.us_east_1"
	case refRequiredProvider:
		return "a required provider, such as required_provider.google"
	case refSecretSource:
		return "a secret source, such as secret_source.vault"
	default:
		return "an unknown kind of object"
	}
}

// classifyRef returns the kind of reference that val is and the ID of the
// object it references. genuine reports whether val equals the object that
// OpenCurdle built for that ID, as found in ctx, rather than being an object
// built by hand with the attributes of one. Reference objects are plain
// objects, which keeps them readable for users who inspect them in
// expressions, so a copy cannot be told apart by its type, only by comparing
// it with the original. A copy that equals the original in every attribute
// is the same value and passes.
func classifyRef(val cty.Value, ctx *hcl.EvalContext) (kind refKind, id string, genuine bool) {
	kind, id = refShape(val)
	if kind == 0 || id == "" {
		return kind, id, false
	}
	genuine = slices.ContainsFunc(builtRefs(ctx, kind, id), func(built cty.Value) bool {
		return sameRef(val, built)
	})

	return kind, id, genuine
}

// builtRefs returns the reference objects that OpenCurdle built for the
// object of the given kind and ID, from the namespaces in ctx.
func builtRefs(ctx *hcl.EvalContext, kind refKind, id string) []cty.Value {
	var path []string
	switch kind {
	case refEnv:
		path = []string{"envs", id}
	case refStack:
		// Stack references are the same object wherever they come from, and
		// whether the instance exists is checked where they are used. The
		// stack namespace also has the instance's labels.
		env, name, ok := strings.Cut(id, "/")
		if !ok {
			return nil
		}
		refs := []cty.Value{stackRefValue(env, name)}
		if self, ok := lookupRef(ctx, "stack"); ok {
			refs = append(refs, self)
		}
		return refs
	case refProvider:
		path = append([]string{"provider"}, strings.SplitN(id, ".", 2)...)
	case refRequiredProvider:
		path = []string{"required_provider", id}
	case refSecretSource:
		path = []string{"secret_source", id}
	default:
		return nil
	}
	if ref, ok := lookupRef(ctx, path...); ok {
		return []cty.Value{ref}
	}

	return nil
}

// lookupRef follows path from the variables of ctx, the first step naming a
// variable and the others attributes.
func lookupRef(ctx *hcl.EvalContext, path ...string) (cty.Value, bool) {
	if ctx == nil {
		return cty.NilVal, false
	}
	val, ok := ctx.Variables[path[0]]
	if !ok {
		return cty.NilVal, false
	}
	for _, name := range path[1:] {
		if val.IsMarked() || !val.IsKnown() || val.IsNull() || !val.Type().IsObjectType() || !val.Type().HasAttribute(name) {
			return cty.NilVal, false
		}
		val = val.GetAttr(name)
	}

	return val, true
}

// sameRef reports whether val is the reference object built, possibly
// converted to another type. Conditionals and functions such as concat unify
// the types of the objects they combine, which turns the command tuple of a
// secret source into a list, for example. JSON does not tell a list from a
// tuple or a map from an object, but keeps every attribute, so a copy with
// fewer or more attributes does not pass.
func sameRef(val, built cty.Value) bool {
	if val.Type().Equals(built.Type()) {
		return val.RawEquals(built)
	}
	got, err := ctyjson.Marshal(val, val.Type())
	if err != nil {
		return false
	}
	want, err := ctyjson.Marshal(built, built.Type())

	return err == nil && bytes.Equal(got, want)
}

// refShape recognises a reference object by its attributes. Each kind has an
// attribute that the others lack.
func refShape(val cty.Value) (refKind, string) {
	if val.IsMarked() || !val.IsKnown() || val.IsNull() || !val.Type().IsObjectType() {
		return 0, ""
	}

	ty := val.Type()
	str := func(name string) string {
		attr := val.GetAttr(name)
		if attr.Type() != cty.String || !attr.IsKnown() || attr.IsNull() {
			return ""
		}
		return attr.AsString()
	}

	// Providers come first, because a provider object also has an attribute
	// for each of its aliases, which may be named like the attributes that
	// identify the other kinds.
	switch {
	case ty.HasAttribute("alias") && ty.HasAttribute("name"):
		// The ID of an alias is its address, such as "aws.us_east_1".
		if alias := str("alias"); alias != "" && str("name") != "" {
			return refProvider, str("name") + "." + alias
		}
		return refProvider, str("name")
	case ty.HasAttribute("source") && ty.HasAttribute("version") && ty.HasAttribute("id"):
		return refRequiredProvider, str("id")
	case ty.HasAttribute("env") && ty.HasAttribute("id"):
		return refStack, str("id")
	case ty.HasAttribute("command") && ty.HasAttribute("name"):
		return refSecretSource, str("name")
	case ty.HasAttribute("description") && ty.HasAttribute("id"):
		return refEnv, str("id")
	default:
		return 0, ""
	}
}

// evalRef evaluates an expression that must reference a single object of the
// given kind and returns the referenced object's ID or name.
func evalRef(attr *hcl.Attribute, ctx *hcl.EvalContext, s scope, want refKind) (string, hcl.Diagnostics) {
	val, diags := evalExpr(attr.Expr, ctx, s, cty.DynamicPseudoType)
	if diags.HasErrors() {
		return "", diags
	}

	kind, id, genuine := classifyRef(val, ctx)
	if kind != want || id == "" || !genuine {
		return "", append(diags, invalidRefDiag(attr.Expr.Range(), want, kind, id, genuine))
	}

	return id, diags
}

// evalRefs evaluates an expression that must produce a list of references to
// objects of the given kind and returns their IDs or names in order.
func evalRefs(attr *hcl.Attribute, ctx *hcl.EvalContext, s scope, want refKind) ([]string, hcl.Diagnostics) {
	val, diags := evalExpr(attr.Expr, ctx, s, cty.DynamicPseudoType)
	if diags.HasErrors() {
		return nil, diags
	}

	ty := val.Type()
	if val.IsMarked() || !val.IsKnown() || val.IsNull() || (!ty.IsListType() && !ty.IsTupleType() && !ty.IsSetType()) {
		return nil, append(diags, &hcl.Diagnostic{
			Severity: hcl.DiagError,
			Summary:  "Invalid value",
			Detail:   fmt.Sprintf("The value of %q must be a list in which each element references %s.", attr.Name, want),
			Subject:  attr.Expr.Range().Ptr(),
		})
	}

	var ids []string
	seen := map[string]bool{}
	for _, elem := range val.AsValueSlice() {
		kind, id, genuine := classifyRef(elem, ctx)
		if kind != want || id == "" || !genuine {
			return nil, append(diags, invalidRefDiag(attr.Expr.Range(), want, kind, id, genuine))
		}
		if seen[id] {
			return nil, append(diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  "Duplicate reference",
				Detail:   fmt.Sprintf("%q is listed more than once in %q.", id, attr.Name),
				Subject:  attr.Expr.Range().Ptr(),
			})
		}
		seen[id] = true
		ids = append(ids, id)
	}

	return ids, diags
}

// invalidRefDiag reports a value that is not a reference of the wanted kind:
// one of the kind got and with the ID id, which is genuine when it is a
// reference that OpenCurdle built rather than an object built by hand.
func invalidRefDiag(rng hcl.Range, want, got refKind, id string, genuine bool) *hcl.Diagnostic {
	detail := fmt.Sprintf("Expected a reference to %s.", want)
	switch {
	case got == want && id != "" && !genuine:
		detail = fmt.Sprintf("Expected a reference to %s, but got an object that only has the attributes of one, for %q. Only the objects that OpenCurdle provides are references; use one of them instead of an object built by hand.", want, id)
	case got != 0 && got != want:
		detail = fmt.Sprintf("Expected a reference to %s, but got a reference to %s.", want, got)
	}

	return &hcl.Diagnostic{
		Severity: hcl.DiagError,
		Summary:  "Invalid reference",
		Detail:   detail,
		Subject:  &rng,
	}
}
