package config

import (
	"fmt"
	"maps"
	"slices"

	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
)

// ConsoleFilename is the file name that diagnostics give expressions typed
// into the console.
const ConsoleFilename = "<console-input>"

// consoleContext holds the names that the configuration's expressions see,
// kept after loading so that the console can evaluate more expressions in
// the same contexts.
type consoleContext struct {
	funcs map[string]function.Function

	// global holds the names that do not depend on a stack instance.
	global map[string]cty.Value

	// instances holds the names that each stack instance's layers see,
	// keyed by instance ID, with secret and secret_source added.
	instances map[string]map[string]cty.Value
}

// Console evaluates expressions that are not part of the configuration, in
// the context of one stack instance or in the global context.
type Console struct {
	vars  map[string]cty.Value
	funcs map[string]function.Function

	// instance is the stack instance whose context expressions see, or nil
	// for the global context.
	instance *Instance

	// example is an instance ID that diagnostics suggest, or empty when the
	// configuration has no instances.
	example string
}

// Console returns a Console for the stack instance with the given ID, or for
// the global context when id is empty. It reports false when no instance has
// the ID.
func (c *Config) Console(id string) (*Console, bool) {
	console := &Console{vars: c.console.global, funcs: c.console.funcs}
	if len(c.Instances) > 0 {
		console.example = c.Instances[0].ID
	}
	if id == "" {
		return console, true
	}

	idx := slices.IndexFunc(c.Instances, func(inst *Instance) bool { return inst.ID == id })
	if idx < 0 {
		return nil, false
	}
	console.instance = c.Instances[idx]
	console.vars = c.console.instances[id]

	return console, true
}

// Eval evaluates expr. As in the configuration, secrets and outputs of needed
// stack instances evaluate to placeholder strings marked with SecretRef and
// OutputRef: no secret source runs and no state is read.
func (c *Console) Eval(expr hcl.Expression) (cty.Value, hcl.Diagnostics) {
	if c.instance == nil {
		if diags := c.checkGlobal(expr); diags.HasErrors() {
			return cty.DynamicVal, diags
		}
	}

	allowed := slices.Sorted(maps.Keys(c.vars))
	s := scope{what: "the console", allowed: allowed}
	if c.instance != nil {
		// Each expression gets its own reader, so that one expression's
		// reads do not affect the next.
		outputs := newOutputReader()
		outputs.setNeeds(c.instance.Needs, false)
		s = s.readingOutputs(outputs)
	}

	return evalExpr(expr, &hcl.EvalContext{Variables: c.vars, Functions: c.funcs}, s, cty.DynamicPseudoType)
}

// checkGlobal explains references to names that only exist in the context of
// a stack instance, which HCL would report as unknown variables.
func (c *Console) checkGlobal(expr hcl.Expression) hcl.Diagnostics {
	example := "<env>/<stack>"
	if c.example != "" {
		example = c.example
	}

	var diags hcl.Diagnostics
	for _, traversal := range expr.Variables() {
		root := traversal.RootName()
		if _, ok := c.vars[root]; ok {
			continue
		}
		if _, known := namespaces[root]; !known {
			continue
		}
		rng := traversal.SourceRange()
		diags = append(diags, &hcl.Diagnostic{
			Severity: hcl.DiagError,
			Summary:  "Reference needs a stack instance",
			Detail: fmt.Sprintf("%s is only available in the context of a stack instance. Name the instance to evaluate expressions in its context, as in \"curdle console %s\".",
				root, example),
			Subject: &rng,
		})
	}

	return diags
}
