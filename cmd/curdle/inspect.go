package main

import (
	"encoding/json"
	"math/big"
	"strconv"
	"strings"

	"github.com/zclconf/go-cty/cty"

	"github.com/xremming/opencurdle/internal/config"
	"github.com/xremming/opencurdle/internal/render"
)

// inspectConfig converts a configuration into plain values for printing.
// Values from secrets are shown as "${secret.<name>}" placeholders, because
// they are unknown at generation time.
//
// The result is a documented contract (see the CLI reference), so empty
// lists are always [] rather than null, and fields are only added.
func inspectConfig(cfg *config.Config) map[string]any {
	envs := []map[string]any{}
	for _, env := range cfg.Envs {
		envs = append(envs, map[string]any{
			"id":          env.ID,
			"name":        env.Name,
			"description": env.Description,
			"after":       orEmpty(env.After),
		})
	}

	instances := []map[string]any{}
	for _, inst := range cfg.Instances {
		out := map[string]any{
			"id":                      inst.ID,
			"env":                     inst.Env,
			"stack":                   inst.Name,
			"dir":                     inst.Dir,
			"needs":                   orEmpty(inst.Needs),
			"reads":                   reads(inst),
			"parallelism":             inst.Parallelism,
			"include_with_dependents": inst.IncludeWithDependents,
			"params":                  plainMap(inst.Params),
			"labels":                  inst.Labels,
			"variables":               plainVariables(inst.Variables),
		}

		providers := []map[string]any{}
		for _, p := range inst.Providers {
			providers = append(providers, map[string]any{
				"name":    p.Name,
				"alias":   p.Alias,
				"address": p.Address(),
				"config":  plainBody(p.Config),
			})
		}
		out["providers"] = providers

		required := []map[string]any{}
		for _, req := range inst.RequiredProviders {
			required = append(required, map[string]any{
				"id":      req.ID,
				"name":    req.Name,
				"source":  req.Source,
				"version": req.Version,
			})
		}
		out["required_providers"] = required
		out["environment"] = plainMap(inst.Environment)

		if inst.Backend != nil {
			out["backend"] = map[string]any{
				"type":   inst.Backend.Type,
				"config": plainBody(inst.Backend.Config),
			}
		}

		if inst.App != nil {
			out["app"] = map[string]any{
				"source":    inst.App.Source,
				"local":     inst.App.Local,
				"version":   inst.App.Version,
				"arguments": plainMap(inst.App.Arguments),
				"providers": inst.App.Providers,
				"outputs":   plainOutputs(inst.App.Outputs),
			}
		}

		secrets := []map[string]any{}
		for _, s := range inst.Secrets {
			secrets = append(secrets, map[string]any{"name": s.Name, "source": s.Source, "key": s.Key})
		}
		out["secrets"] = secrets

		instances = append(instances, out)
	}

	return map[string]any{
		"stacks_dir": cfg.StacksDir,
		"tool":       toolJSONOf(cfg.Tool),
		"envs":       envs,
		"instances":  instances,
	}
}

// toolJSON is the tool in every JSON output that names it, so that "tool"
// has one shape wherever a script reads it.
type toolJSON struct {
	Name           string   `json:"name"`
	Version        string   `json:"version"`
	PluginCacheDir string   `json:"plugin_cache_dir"`
	LockPlatforms  []string `json:"lock_platforms"`
}

func toolJSONOf(tool config.Tool) toolJSON {
	return toolJSON{
		Name:           tool.Name,
		Version:        tool.Version,
		PluginCacheDir: tool.PluginCacheDir,
		LockPlatforms:  orEmpty(tool.LockPlatforms),
	}
}

func plainBody(body *config.Body) map[string]any {
	if body == nil {
		return nil
	}

	out := plainMap(body.Attributes)
	for _, block := range body.Blocks {
		parts := []string{block.Type}
		for _, label := range block.Labels {
			parts = append(parts, strconv.Quote(label))
		}
		key := strings.Join(parts, " ")
		blocks, _ := out[key].([]any)
		out[key] = append(blocks, plainBody(block.Body))
	}

	return out
}

// plainOutputs writes app outputs in the shape of variables: the
// description and sensitive only when they are set.
func plainOutputs(outputs map[string]config.AppOutput) map[string]any {
	out := map[string]any{}
	for name, o := range outputs {
		entry := map[string]any{}
		if o.Description != "" {
			entry["description"] = o.Description
		}
		if o.Sensitive {
			entry["sensitive"] = true
		}
		out[name] = entry
	}

	return out
}

func plainVariables(vars map[string]*config.Variable) map[string]any {
	out := map[string]any{}
	for name, v := range vars {
		entry := map[string]any{"value": plainValue(v.Value)}
		if v.Type != cty.NilType {
			if typeString, err := render.TypeString(v.Type, v.Defaults); err == nil {
				entry["type"] = typeString
			}
		}
		if v.Description != "" {
			entry["description"] = v.Description
		}
		if v.Sensitive {
			entry["sensitive"] = true
		}
		if v.NotNullable {
			entry["nullable"] = false
		}
		out[name] = entry
	}

	return out
}

func plainMap(vals map[string]cty.Value) map[string]any {
	out := map[string]any{}
	for name, val := range vals {
		out[name] = plainValue(val)
	}

	return out
}

func plainValue(val cty.Value) any {
	val, _ = val.Unmark()

	switch {
	case !val.IsKnown():
		return "(unknown)"
	case val.IsNull():
		return nil
	}

	ty := val.Type()
	switch {
	case ty == cty.String:
		return plainString(val.AsString())
	case ty == cty.Bool:
		return val.True()
	case ty == cty.Number:
		bf := val.AsBigFloat()
		if bf.IsInt() {
			i, _ := bf.Int(new(big.Int))
			return i
		}
		return exactNumber(bf)
	case ty.IsListType() || ty.IsSetType() || ty.IsTupleType():
		out := []any{}
		for _, elem := range val.AsValueSlice() {
			out = append(out, plainValue(elem))
		}
		return out
	case ty.IsMapType() || ty.IsObjectType():
		out := map[string]any{}
		for key, elem := range val.AsValueMap() {
			out[key] = plainValue(elem)
		}
		return out
	default:
		return val.GoString()
	}
}

// exactNumber writes a number with a fraction as JSON without rounding it
// to a float64, which would show another value than the generated files,
// and 0 for one below the float64 range. Like encoding/json, it uses an
// exponent only for very small and very large numbers.
func exactNumber(bf *big.Float) json.Number {
	abs := new(big.Float).Abs(bf)
	if abs.Cmp(big.NewFloat(1e-6)) < 0 || abs.Cmp(big.NewFloat(1e21)) >= 0 {
		// big.Float pads the exponent to two digits, as in "1e-07", which
		// encoding/json writes as "1e-7".
		mantissa, exponent, _ := strings.Cut(bf.Text('e', -1), "e")
		return json.Number(mantissa + "e" + exponent[:1] + strings.TrimLeft(exponent[1:], "0"))
	}

	return json.Number(bf.Text('f', -1))
}

// plainString shows a string with references to secrets and outputs as the
// source of a template, such as "Bearer ${secret.token}", in which literal
// "${" and "%{" are escaped so that the references can be told apart. A
// string without references is shown as it is.
func plainString(s string) string {
	t, err := config.ParseTemplate(s)
	if err != nil {
		return strings.ReplaceAll(s, "\x00", `\u0000`)
	}
	if !t.HasRefs() {
		return s
	}

	return t.Format(config.StringPart.Expr, nil)
}

func orEmpty[T any](items []T) []T {
	if items == nil {
		return []T{}
	}

	return items
}

// reads lists the instances whose outputs an instance reads.
func reads(inst *config.Instance) []string {
	ids := []string{}
	for _, r := range inst.Reads {
		ids = append(ids, r.Instance)
	}

	return ids
}
