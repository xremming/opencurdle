package main

import (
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
			"name":                    inst.Name,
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
		"tool": map[string]any{
			"name":             cfg.Tool.Name,
			"version":          cfg.Tool.Version,
			"plugin_cache_dir": cfg.Tool.PluginCacheDir,
			"lock_platforms":   append([]string{}, cfg.Tool.LockPlatforms...),
		},
		"envs":      envs,
		"instances": instances,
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
		f, _ := bf.Float64()
		return f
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

// plainString shows placeholders as the references they stand for.
func plainString(s string) string {
	parts, malformed := config.SplitPlaceholders(s)
	if malformed {
		return s
	}

	var out strings.Builder
	for _, part := range parts {
		switch {
		case part.Secret != "":
			out.WriteString("${secret." + part.Secret + "}")
		case part.Output != nil:
			out.WriteString(`${needs["` + part.Output.Instance + `"]` + part.Output.Path + "}")
		default:
			out.WriteString(part.Text)
		}
	}

	return out.String()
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
