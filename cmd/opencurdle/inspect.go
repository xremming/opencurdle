package main

import (
	"fmt"
	"math/big"

	"github.com/xremming/opencurdle/internal/config"
	"github.com/zclconf/go-cty/cty"
)

// inspectConfig converts a configuration into plain values for printing.
// Values from secrets are shown as "${secret.<name>}" placeholders, because
// they are unknown at generation time.
func inspectConfig(cfg *config.Config) map[string]any {
	var envs []map[string]any
	for _, env := range cfg.Envs {
		envs = append(envs, map[string]any{
			"id":          env.ID,
			"name":        env.Name,
			"description": env.Description,
			"after":       env.After,
		})
	}

	var instances []map[string]any
	for _, inst := range cfg.Instances {
		out := map[string]any{
			"id":                      inst.ID,
			"env":                     inst.Env,
			"name":                    inst.Name,
			"dir":                     inst.Dir,
			"needs":                   inst.Needs,
			"parallelism":             inst.Parallelism,
			"include_with_dependents": inst.IncludeWithDependents,
			"vars":                    plainMap(inst.Vars),
			"labels":                  inst.Labels,
			"variables":               plainMap(inst.Variables),
		}

		var providers []map[string]any
		for _, p := range inst.Providers {
			providers = append(providers, map[string]any{
				"name":        p.Name,
				"config":      plainBody(p.Config),
				"environment": plainMap(p.Environment),
			})
		}
		out["providers"] = providers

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
				"variables": plainMap(inst.App.Variables),
				"outputs":   inst.App.Outputs,
			}
		}

		var secrets []map[string]any
		for _, s := range inst.Secrets {
			secrets = append(secrets, map[string]any{"name": s.Name, "source": s.Source, "key": s.Key})
		}
		out["secrets"] = secrets

		instances = append(instances, out)
	}

	return map[string]any{
		"opentofu_version": cfg.OpenTofu.Version,
		"envs":             envs,
		"instances":        instances,
	}
}

func plainBody(body *config.Body) map[string]any {
	if body == nil {
		return nil
	}

	out := plainMap(body.Attributes)
	for _, block := range body.Blocks {
		key := block.Type
		for _, label := range block.Labels {
			key += fmt.Sprintf(" %q", label)
		}
		blocks, _ := out[key].([]any)
		out[key] = append(blocks, plainBody(block.Body))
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
	val, marks := val.Unmark()
	for mark := range marks {
		if ref, ok := mark.(config.SecretRef); ok {
			return fmt.Sprintf("${secret.%s}", ref.Name)
		}
	}

	switch {
	case !val.IsKnown():
		return "(unknown)"
	case val.IsNull():
		return nil
	}

	ty := val.Type()
	switch {
	case ty == cty.String:
		return val.AsString()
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
