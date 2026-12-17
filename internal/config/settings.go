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

// Setting is one argument of a stack instance, with the layer that set it
// and the layers whose values it replaced.
type Setting struct {
	// Path names the argument. A top-level argument has one element, such as
	// "dir". An argument in a block comes after the headers of its blocks,
	// written as in HCL, such as `labels`, `variable "region"` or
	// `backend "gcs"`. A block that a layer repeats, which replaces lower
	// layers' blocks instead of merging with them, gets its index, such as
	// `rule[1]`.
	Path []string

	// Value is the argument's value in the instance, or cty.NilVal when the
	// instance keeps no value of its own for it, such as a variable's type or
	// the arguments of nested blocks. The expression is the only source then.
	Value cty.Value

	// Definition is where the argument is set. Its Layer is empty for a
	// built-in default.
	Definition Definition

	// Replaced lists the definitions of lower layers that Definition
	// replaced, from the highest layer down.
	Replaced []Definition

	// Block reports that the setting stands for a whole block that replaced
	// the lower layers' blocks of the same type instead of merging with
	// them, such as a backend with another type.
	Block bool
}

// Definition is where one layer sets an argument or a block.
type Definition struct {
	// Layer names the layer: defaults, env "<id>", stack "<name>" or
	// override "<env>".
	Layer string

	// Range covers the whole argument, or the block header.
	Range hcl.Range

	// Expr covers the argument's expression. It is empty for blocks and
	// built-in defaults.
	Expr hcl.Range

	// Header is the header of a block definition, such as `backend "gcs"`,
	// which can differ from the block that replaced it. It is empty for
	// arguments.
	Header string
}

// layerBody is one layer's body of a block or of the layer itself.
type layerBody struct {
	layer string
	body  hcl.Body
}

// valueLookup returns the instance's value of an argument by name, or
// cty.NilVal when the instance keeps none.
type valueLookup func(name string) cty.Value

// settings records where each argument of the instance comes from. It walks
// the layers with the same rules that mergeBodies and mergeBodyParts apply,
// without evaluating anything again, and takes the values from the
// evaluated instance.
func (ev *instanceEval) settings(inst *Instance) []*Setting {
	decl := ev.decl
	var layers []layerBody
	add := func(layer string, body hcl.Body) {
		if body != nil {
			layers = append(layers, layerBody{layer: layer, body: body})
		}
	}
	add("defaults", ev.st.defaults)
	add(fmt.Sprintf("env %q", decl.env), ev.st.envs[decl.env].body)
	add(fmt.Sprintf("stack %q", decl.stack.name), decl.stack.body)
	add(fmt.Sprintf("override %q", decl.env), decl.stack.overrides[decl.env])

	type layerBlock struct {
		layer string
		block *hcl.Block
	}
	attrs := map[string][]Definition{}
	blocks := map[string][]layerBlock{}
	for _, l := range layers {
		// Every layer was validated before evaluation, so the content is
		// complete.
		content, _ := l.body.Content(relaxSchema(layerSchema))
		if content == nil {
			continue
		}
		for name, attr := range content.Attributes {
			attrs[name] = append(attrs[name], attributeDefinition(l.layer, attr))
		}
		for _, block := range content.Blocks {
			blocks[block.Type] = append(blocks[block.Type], layerBlock{layer: l.layer, block: block})
		}
	}

	var out []*Setting
	for _, schema := range layerSchema.Attributes {
		name := schema.Name
		defs := attrs[name]
		value := topLevelValue(inst, name)
		if len(defs) == 0 {
			// Settings with a built-in default are listed too, so that the
			// output shows every setting that applies to the instance.
			if name == "dir" || name == "parallelism" || name == "include_with_dependents" {
				out = append(out, &Setting{Path: []string{name}, Value: value})
			}
			continue
		}
		out = append(out, newSetting([]string{name}, value, defs))
	}

	for _, schema := range layerSchema.Blocks {
		typ := schema.Type
		found := blocks[typ]
		if len(found) == 0 {
			continue
		}

		switch typ {
		case "variable":
			byName := map[string][]layerBody{}
			for _, lb := range found {
				name := lb.block.Labels[0]
				byName[name] = append(byName[name], layerBody{layer: lb.layer, body: lb.block.Body})
			}
			for _, name := range sortedKeys(byName) {
				header := blockHeader(typ, []string{name})
				out = append(out, walkSettings([]string{header}, byName[name], variableLookup(inst.Variables[name]), nil)...)
			}

		case "backend":
			// A backend with another type replaces the lower layers'
			// backends (see singletonBlocks), so only the highest layers
			// with the final type contribute.
			final := found[len(found)-1].block.Labels[0]
			start := len(found) - 1
			for start > 0 && found[start-1].block.Labels[0] == final {
				start--
			}
			header := blockHeader(typ, []string{final})
			if start > 0 {
				var replaced []Definition
				for i := start - 1; i >= 0; i-- {
					replaced = append(replaced, blockDefinition(found[i].layer, found[i].block))
				}
				out = append(out, &Setting{
					Path:       []string{header},
					Definition: blockDefinition(found[start].layer, found[start].block),
					Replaced:   replaced,
					Block:      true,
				})
			}
			var bodies []layerBody
			for _, lb := range found[start:] {
				bodies = append(bodies, layerBody{layer: lb.layer, body: lb.block.Body})
			}
			var lookup valueLookup
			if inst.Backend != nil && inst.Backend.Type == final {
				lookup = mapLookup(inst.Backend.Config.Attributes)
			}
			out = append(out, walkSettings([]string{header}, bodies, lookup, nil)...)

		default:
			var bodies []layerBody
			for _, lb := range found {
				bodies = append(bodies, layerBody{layer: lb.layer, body: lb.block.Body})
			}
			lookup, nested := blockLookups(inst, typ)
			settings := walkSettings([]string{typ}, bodies, lookup, nested)
			if typ == "app" {
				settings = slices.DeleteFunc(settings, func(s *Setting) bool { return isUnsetAppSetting(inst.App, s) })
			}
			out = append(out, settings...)
		}
	}

	return out
}

// isUnsetAppSetting reports whether a setting of the app block is a module
// argument or an output that a higher layer's unset list removed, which the
// layers' bodies alone do not show.
func isUnsetAppSetting(app *App, s *Setting) bool {
	if app == nil {
		return false
	}
	switch {
	case len(s.Path) == 2 && !appSettings[s.Path[1]]:
		_, ok := app.Arguments[s.Path[1]]
		return !ok
	case len(s.Path) == 3 && s.Path[1] == "outputs":
		_, ok := app.Outputs[s.Path[2]]
		return !ok
	}

	return false
}

// walkSettings lists the settings of a block body that several layers set,
// ordered from the lowest layer to the highest. Arguments replace each
// other, and nested blocks follow mergeBodyParts: a block that appears once
// in both the merged lower layers and a higher layer merges with it, and
// otherwise the higher layer's blocks replace the lower ones.
func walkSettings(prefix []string, bodies []layerBody, lookup valueLookup, nested map[string]valueLookup) []*Setting {
	type nestedBlock struct {
		def  Definition
		body hcl.Body
	}
	type group struct {
		header   string
		blocks   []nestedBlock
		repeated bool
		replaced []Definition
	}

	attrs := map[string][]Definition{}
	var groups []*group
	byKey := map[string]*group{}

	for _, lb := range bodies {
		body, ok := lb.body.(*hclsyntax.Body)
		if !ok {
			// Only native syntax bodies have nested blocks; others can only
			// hold arguments.
			plain, _ := lb.body.JustAttributes()
			for name, attr := range plain {
				attrs[name] = append(attrs[name], attributeDefinition(lb.layer, attr))
			}
			continue
		}
		for name, attr := range body.Attributes {
			attrs[name] = append(attrs[name], attributeDefinition(lb.layer, attr.AsHCLAttribute()))
		}

		layerBlocks := map[string][]nestedBlock{}
		var keys []string
		for _, block := range body.Blocks {
			key := blockHeader(block.Type, block.Labels)
			if _, ok := layerBlocks[key]; !ok {
				keys = append(keys, key)
			}
			layerBlocks[key] = append(layerBlocks[key], nestedBlock{
				def:  Definition{Layer: lb.layer, Range: block.DefRange(), Header: key},
				body: block.Body,
			})
		}

		for _, key := range keys {
			here := layerBlocks[key]
			g := byKey[key]
			switch {
			case g == nil:
				g = &group{header: key, blocks: here, repeated: len(here) > 1}
				byKey[key] = g
				groups = append(groups, g)
			case len(here) == 1 && !g.repeated:
				g.blocks = append(g.blocks, here...)
			default:
				var replaced []Definition
				for _, block := range slices.Backward(g.blocks) {
					replaced = append(replaced, block.def)
				}
				g.replaced = append(replaced, g.replaced...)
				g.blocks = here
				g.repeated = len(here) > 1
			}
		}
	}

	var out []*Setting
	for _, name := range sortedKeys(attrs) {
		value := cty.NilVal
		if lookup != nil {
			value = lookup(name)
		}
		out = append(out, newSetting(append(slices.Clone(prefix), name), value, attrs[name]))
	}

	for _, g := range groups {
		path := append(slices.Clone(prefix), g.header)
		if len(g.replaced) > 0 {
			out = append(out, &Setting{Path: path, Definition: g.blocks[0].def, Replaced: g.replaced, Block: true})
		}
		if g.repeated {
			for i, block := range g.blocks {
				indexed := append(slices.Clone(prefix), fmt.Sprintf("%s[%d]", g.header, i))
				out = append(out, walkSettings(indexed, []layerBody{{layer: block.def.Layer, body: block.body}}, nil, nil)...)
			}
			continue
		}
		var merged []layerBody
		for _, block := range g.blocks {
			merged = append(merged, layerBody{layer: block.def.Layer, body: block.body})
		}
		out = append(out, walkSettings(path, merged, nested[g.header], nil)...)
	}

	return out
}

// newSetting makes the setting of an argument from its definitions, ordered
// from the lowest layer to the highest.
func newSetting(path []string, value cty.Value, defs []Definition) *Setting {
	s := &Setting{Path: path, Value: value, Definition: defs[len(defs)-1]}
	for i := len(defs) - 2; i >= 0; i-- {
		s.Replaced = append(s.Replaced, defs[i])
	}

	return s
}

func attributeDefinition(layer string, attr *hcl.Attribute) Definition {
	return Definition{Layer: layer, Range: attr.Range, Expr: attr.Expr.Range()}
}

func blockDefinition(layer string, block *hcl.Block) Definition {
	return Definition{Layer: layer, Range: block.DefRange, Header: blockHeader(block.Type, block.Labels)}
}

// blockHeader writes a block's type and labels as in HCL.
func blockHeader(typ string, labels []string) string {
	parts := []string{typ}
	for _, label := range labels {
		parts = append(parts, strconv.Quote(label))
	}

	return strings.Join(parts, " ")
}

// topLevelValue returns the instance's value of a top-level argument.
func topLevelValue(inst *Instance, name string) cty.Value {
	switch name {
	case "dir":
		return cty.StringVal(inst.Dir)
	case "needs":
		return stringList(inst.Needs)
	case "providers":
		var addresses []string
		for _, p := range inst.Providers {
			addresses = append(addresses, p.Address())
		}
		return stringList(addresses)
	case "parallelism":
		return cty.BoolVal(inst.Parallelism)
	case "include_with_dependents":
		return cty.BoolVal(inst.IncludeWithDependents)
	}

	return cty.NilVal
}

// blockLookups returns the value lookups for the arguments of a block type
// that every layer may set once, and for its nested blocks.
func blockLookups(inst *Instance, typ string) (valueLookup, map[string]valueLookup) {
	switch typ {
	case "params":
		return mapLookup(inst.Params), nil
	case "labels":
		return func(name string) cty.Value {
			if label, ok := inst.Labels[name]; ok {
				return cty.StringVal(label)
			}
			return cty.NilVal
		}, nil
	case "environment":
		return mapLookup(inst.Environment), nil
	case "variables":
		return func(name string) cty.Value {
			if v := inst.Variables[name]; v != nil {
				return v.Value
			}
			return cty.NilVal
		}, nil
	case "app":
		return appLookups(inst.App)
	}

	return nil, nil
}

func appLookups(app *App) (valueLookup, map[string]valueLookup) {
	if app == nil {
		return nil, nil
	}

	lookup := func(name string) cty.Value {
		switch name {
		case "version":
			if app.Version != "" {
				return cty.StringVal(app.Version)
			}
			return cty.NilVal
		// The source is shown as written, since the instance keeps an
		// absolute path for local sources, and the providers map as written,
		// since the instance keeps resolved addresses.
		case "source", "providers":
			return cty.NilVal
		}
		if val, ok := app.Arguments[name]; ok {
			return val
		}
		return cty.NilVal
	}
	outputs := func(name string) cty.Value {
		output, ok := app.Outputs[name]
		switch {
		case !ok:
			return cty.NilVal
		// An output that is not sensitive is shown in the short form, which
		// is how most are written.
		case !output.Sensitive:
			return cty.StringVal(output.Description)
		// The description is left out when it is empty, as an object written
		// without one would be.
		case output.Description == "":
			return cty.ObjectVal(map[string]cty.Value{"sensitive": cty.True})
		default:
			return cty.ObjectVal(map[string]cty.Value{
				"description": cty.StringVal(output.Description),
				"sensitive":   cty.True,
			})
		}
	}

	return lookup, map[string]valueLookup{"outputs": outputs}
}

func variableLookup(v *Variable) valueLookup {
	return func(name string) cty.Value {
		if v == nil {
			return cty.NilVal
		}
		switch name {
		case "value":
			return v.Value
		case "description":
			return cty.StringVal(v.Description)
		case "sensitive":
			return cty.BoolVal(v.Sensitive)
		case "nullable":
			return cty.BoolVal(!v.NotNullable)
		}
		// The type is shown as written.
		return cty.NilVal
	}
}

func mapLookup(vals map[string]cty.Value) valueLookup {
	return func(name string) cty.Value {
		if val, ok := vals[name]; ok {
			return val
		}
		return cty.NilVal
	}
}

func stringList(items []string) cty.Value {
	if len(items) == 0 {
		return cty.ListValEmpty(cty.String)
	}
	vals := make([]cty.Value, len(items))
	for i, item := range items {
		vals[i] = cty.StringVal(item)
	}

	return cty.ListVal(vals)
}
