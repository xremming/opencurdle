package config

import (
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/typeexpr"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

// evaluate expands every stack into one instance per env and evaluates each
// instance with its own merged layers and evaluation context.
func (st *state) evaluate() *Config {
	stacksByEnv := map[string]map[string]cty.Value{}
	for _, id := range st.envOrder {
		stacksByEnv[id] = map[string]cty.Value{}
	}
	for _, name := range st.stackOrder {
		stack := st.stacks[name]
		for _, env := range stack.envs {
			stacksByEnv[env][name] = stackRefValue(env, name)
			st.instances = append(st.instances, &instanceDecl{id: env + "/" + name, stack: stack, env: env})
		}
	}

	base := map[string]cty.Value{
		"envs":              st.envsValue(stacksByEnv),
		"provider":          st.providersValue(),
		"required_provider": st.requiredProvidersValue(),
	}

	cfg := &Config{StacksDir: st.stacksDir, Tool: st.tool}
	secrets, secretSources := st.secretsValue(), st.secretSourcesValue()
	cfg.console = consoleContext{
		funcs: st.funcs,
		global: st.globalContext(map[string]cty.Value{
			"envs":              base["envs"],
			"provider":          base["provider"],
			"required_provider": base["required_provider"],
			"secret_source":     secretSources,
		}).Variables,
		instances: map[string]map[string]cty.Value{},
	}
	// The cache lives in the stacks folder by default, where the .gitignore
	// entry for OpenTofu's .terraform folders already covers it.
	cfg.Tool.PluginCacheDir = filepath.Join(st.stacksDir, ".terraform", "plugin-cache")
	if st.pluginCacheDir != nil {
		cfg.Tool.PluginCacheDir = *st.pluginCacheDir
	}
	for _, id := range st.envOrder {
		cfg.Envs = append(cfg.Envs, st.envs[id].env)
	}
	for _, id := range st.requirementOrder {
		cfg.RequiredProviders = append(cfg.RequiredProviders, st.requirements[id])
	}
	for _, name := range st.providerOrder {
		cfg.Providers = append(cfg.Providers, st.providers[name].provider)
	}
	for _, name := range st.secretSourceOrder {
		cfg.SecretSources = append(cfg.SecretSources, st.secretSources[name].source)
	}

	instanceIDs := map[string]bool{}
	for _, decl := range st.instances {
		instanceIDs[decl.id] = true
	}

	var collected instanceDiags
	type folder struct {
		instances []string
		// names holds each spelling of the folder, which differ only in
		// case.
		names   []string
		subject hcl.Range
	}
	var dirOrder []string
	dirs := map[string]*folder{}
	for _, decl := range st.instances {
		ev := &instanceEval{
			st:          st,
			decl:        decl,
			instanceIDs: instanceIDs,
			outputs:     newOutputReader(),
			namespaces: map[string]cty.Value{
				"env":    base["envs"].GetAttr(decl.env),
				"stacks": cty.ObjectVal(stacksByEnv[decl.env]),
				"stack":  stackRefValue(decl.env, decl.stack.name),
			},
		}
		maps.Copy(ev.namespaces, base)

		inst := ev.run()
		collected.add(decl.id, ev.diags)
		if inst == nil {
			continue
		}
		inst.Reads = ev.outputs.list()
		collected.add(decl.id, checkRemoteStateNames(inst.Reads))

		// Folders that differ only in case are the same folder on the
		// default file systems of macOS and Windows. They are rejected on
		// every platform, so that a configuration never depends on the
		// file system it is generated on.
		key := strings.ToLower(inst.Dir)
		f, ok := dirs[key]
		if !ok {
			// The error points at the dir argument when one is set, because
			// that is where the folder name has to be fixed.
			subject := decl.stack.declRange
			if ev.dirRange != nil {
				subject = *ev.dirRange
			}
			f = &folder{subject: subject}
			dirs[key] = f
			dirOrder = append(dirOrder, key)
		}
		f.instances = append(f.instances, inst.ID)
		if !slices.Contains(f.names, inst.Dir) {
			f.names = append(f.names, inst.Dir)
		}

		cfg.Instances = append(cfg.Instances, inst)
		cfg.console.instances[inst.ID] = ev.ctx(map[string]cty.Value{
			"secret":        secrets,
			"secret_source": secretSources,
		}).Variables
	}
	st.diags = append(st.diags, collected.result()...)

	for _, dir := range dirOrder {
		f := dirs[dir]
		if len(f.instances) <= 1 {
			continue
		}
		if len(f.names) == 1 {
			st.errorf(&f.subject, "Duplicate stack folder",
				"The stack instances %s would all be generated in the folder %q. Set dir so that every instance gets its own folder.",
				joinList(f.instances), f.names[0])
			continue
		}
		quoted := make([]string, len(f.names))
		for i, name := range f.names {
			quoted[i] = fmt.Sprintf("%q", name)
		}
		st.errorf(&f.subject, "Duplicate stack folder",
			"The stack instances %s would be generated in the folders %s, which differ only in case and are one folder on case-insensitive file systems such as the defaults on macOS and Windows. Set dir so that every instance gets its own folder.",
			joinList(f.instances), joinList(quoted))
	}

	// A stack folder belongs to its stack, with the stack's hand-written
	// files, OpenTofu's data and possibly its local state, so it cannot
	// also hold the folder of another stack.
	for _, dir := range dirOrder {
		f := dirs[dir]
		for parent := path.Dir(dir); parent != "."; parent = path.Dir(parent) {
			if outer, ok := dirs[parent]; ok {
				st.errorf(&f.subject, "Nested stack folder",
					"The stack instance %s would be generated in the folder %q, inside the folder %q of %s. A stack folder belongs to its stack, with its hand-written files and OpenTofu's data, so it cannot hold another one. Set dir so that no stack folder is inside another.",
					joinList(f.instances), f.names[0], outer.names[0], joinList(outer.instances))
				break
			}
		}
	}

	// A failed instance is missing from the configuration, so its
	// dependencies and the outputs it reads are unknown, and these checks
	// would miss a cycle through it.
	if !st.diags.HasErrors() {
		st.resolveDependencies(cfg)
		st.checkReads(cfg)
	}

	return cfg
}

// instanceEval evaluates one stack instance.
type instanceEval struct {
	st          *state
	decl        *instanceDecl
	instanceIDs map[string]bool

	// namespaces holds the instance-specific names of the evaluation
	// context. It grows as the instance's params and labels are computed.
	namespaces map[string]cty.Value
	diags      hcl.Diagnostics

	// dirRange is the range of the dir argument, when one is set.
	dirRange *hcl.Range

	// variableRanges holds the range of each root variable's name.
	variableRanges map[string]hcl.Range

	// outputs makes the outputs of the instances in needs available, and
	// records which of them the instance reads.
	outputs *outputReader

	// needsFailed reports that the needs list could not be evaluated, so
	// that references to needed stacks are not reported as errors of their
	// own.
	needsFailed bool

	// providersFailed reports that the providers list could not be
	// evaluated, so that checks of what the stack uses are skipped instead of
	// reporting follow-up errors.
	providersFailed bool
}

func (ev *instanceEval) ctx(extra map[string]cty.Value) *hcl.EvalContext {
	vars := map[string]cty.Value{
		"local": cty.ObjectVal(ev.st.locals),
		"data":  ev.st.dataValue(),
	}
	maps.Copy(vars, ev.namespaces)
	maps.Copy(vars, extra)

	return &hcl.EvalContext{Variables: vars, Functions: ev.st.funcs}
}

func (ev *instanceEval) append(diags hcl.Diagnostics) bool {
	ev.diags = append(ev.diags, diags...)
	return !diags.HasErrors()
}

func (ev *instanceEval) errorf(subject *hcl.Range, summary, format string, args ...any) {
	ev.diags = append(ev.diags, &hcl.Diagnostic{
		Severity: hcl.DiagError,
		Summary:  summary,
		Detail:   fmt.Sprintf(format, args...),
		Subject:  subject,
	})
}

func (ev *instanceEval) run() *Instance {
	decl := ev.decl
	stack := decl.stack

	// The layers, from the lowest to the highest precedence.
	merged := mergeBodies(
		ev.st.defaults,
		ev.st.envs[decl.env].body,
		stack.body,
		stack.overrides[decl.env],
	)
	content, diags := merged.Content(layerSchema)
	if !ev.append(diags) {
		return nil
	}

	// Variable blocks are the only repeatable blocks of a layer; each name
	// appears once after merging.
	blocks := map[string]*hcl.Block{}
	var variableBlocks []*hcl.Block
	for _, block := range content.Blocks {
		if block.Type == "variable" {
			variableBlocks = append(variableBlocks, block)
			continue
		}
		blocks[block.Type] = block
	}

	inst := &Instance{
		ID:          decl.id,
		Env:         decl.env,
		Name:        stack.name,
		Dir:         decl.env + "/" + stack.name,
		Parallelism: true,
		Labels:      map[string]string{},
		DeclRange:   stack.declRange,
	}

	// Params come first because everything else may use them, and labels
	// come next because provider configurations commonly use stack.labels.
	params, _, ok := ev.attributeMap(blocks["params"], paramsScope)
	if !ok {
		return nil
	}
	inst.Params = params
	ev.namespaces["params"] = cty.ObjectVal(params)

	labels, labelAttrs, ok := ev.attributeMap(blocks["labels"], labelsScope)
	if !ok {
		return nil
	}
	labelValues := map[string]cty.Value{}
	for _, name := range sortedKeys(labels) {
		val := labels[name]
		if val.IsMarked() || !val.IsKnown() || val.IsNull() || val.Type() != cty.String {
			ev.errorf(labelAttrs[name].Expr.Range().Ptr(), "Invalid label value",
				"The label %q must be a known string, but it is %s.", name, describeValue(val))
			continue
		}
		inst.Labels[name] = val.AsString()
		labelValues[name] = val
	}
	if ev.diags.HasErrors() {
		return nil
	}
	ev.namespaces["stack"] = cty.ObjectVal(map[string]cty.Value{
		"id":     cty.StringVal(inst.ID),
		"name":   cty.StringVal(inst.Name),
		"env":    cty.StringVal(inst.Env),
		"labels": mapOrEmpty(labelValues),
	})

	ev.evalSettings(inst, content.Attributes)
	ev.outputs.setNeeds(inst.Needs, ev.needsFailed)

	inst.Variables = ev.evalVariables(blocks["variables"], variableBlocks)

	if block := blocks["backend"]; block != nil {
		config, diags := evalBody(block.Body, ev.ctx(nil), layerScope.with("backend configuration"))
		if ev.append(diags) {
			inst.Backend = &Backend{Type: block.Labels[0], Config: config}
		}
	}

	if block := blocks["app"]; block != nil {
		inst.App = ev.evalApp(block, inst)
	}

	providerSecrets := ev.evalProviders(inst, blocks["environment"])
	for _, name := range sortedKeys(providerSecrets) {
		if rng, ok := ev.variableRanges[name]; ok {
			ev.errorf(&rng, "Secret named like a variable",
				"The secret %q is used in provider configuration, where it becomes a root variable of the same name, so no variable can be named %q. Rename the secret or the variable.", name, name)
		}
	}

	if ev.diags.HasErrors() {
		return nil
	}
	inst.Settings = ev.settings(inst)

	return inst
}

func (ev *instanceEval) evalSettings(inst *Instance, attrs hcl.Attributes) {
	ctx := ev.ctx(nil)

	// The default folder is checked too, because env and stack names can
	// be reserved on Windows, such as con or nul.
	subject := &inst.DeclRange
	dirOK := true
	if attr := attrs["dir"]; attr != nil {
		ev.dirRange = attr.Expr.Range().Ptr()
		subject = ev.dirRange
		dir, diags := evalString(attr, ctx, layerScope)
		// Folder names are compared and joined with forward slashes, so that
		// a configuration generates the same layout on every platform.
		inst.Dir = path.Clean(dir)
		dirOK = ev.append(diags)
	}
	if problem := stackDirProblem(inst.Dir); dirOK && problem != "" {
		ev.errorf(subject, "Invalid stack folder", "%s", problem)
	}

	if attr := attrs["needs"]; attr != nil {
		needs, diags := evalRefs(attr, ctx, layerScope, refStack)
		ev.needsFailed = diags.HasErrors()
		if ev.append(diags) {
			for _, id := range needs {
				switch {
				case id == inst.ID:
					ev.errorf(attr.Expr.Range().Ptr(), "Stack depends on itself",
						"The stack instance %s cannot list itself in needs.", inst.ID)
				case !ev.instanceIDs[id]:
					ev.errorf(attr.Expr.Range().Ptr(), "Reference to undeclared stack instance",
						"No stack instance %s exists.", id)
				}
			}
			inst.Needs = needs
			inst.NeedsRange = attr.Range
		}
	}

	errorsBefore := len(ev.diags.Errs())
	if attr := attrs["providers"]; attr != nil {
		addresses, diags := evalRefs(attr, ctx, layerScope, refProvider)
		if ev.append(diags) {
			for _, address := range addresses {
				name, alias, _ := strings.Cut(address, ".")
				decl := ev.st.providers[name]
				switch {
				case decl == nil || (alias != "" && decl.aliases[alias] == nil):
					ev.errorf(attr.Expr.Range().Ptr(), "Reference to undeclared provider",
						"No provider %s has been declared.", address)
					continue
				case alias == "" && decl.body == nil:
					ev.errorf(attr.Expr.Range().Ptr(), "Provider without default configuration",
						"Provider %q has only aliased configurations. Declare a provider %q block without an alias, or list one of its aliases, such as provider.%s.%s.", name, name, name, decl.provider.Aliases[0])
					continue
				}
				inst.Providers = append(inst.Providers, &InstanceProvider{Name: name, Alias: alias})
			}
		}
	}

	ev.providersFailed = len(ev.diags.Errs()) > errorsBefore

	ev.evalRequiredProviders(inst, attrs["required_providers"], attrs["providers"])

	if attr := attrs["parallelism"]; attr != nil {
		parallelism, diags := evalBool(attr, ctx, layerScope)
		if ev.append(diags) {
			inst.Parallelism = parallelism
		}
	}

	if attr := attrs["include_with_dependents"]; attr != nil {
		include, diags := evalBool(attr, ctx, layerScope)
		if ev.append(diags) {
			inst.IncludeWithDependents = include
		}
	}
}

// windowsReservedNames are the file names that Windows reserves for
// devices, with or without an extension.
var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true, "CONIN$": true, "CONOUT$": true,
	"COM0": true, "COM1": true, "COM2": true, "COM3": true, "COM4": true,
	"COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT0": true, "LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true,
	"LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// stackDirProblem explains why dir, a cleaned path with forward slashes,
// cannot be the folder of a stack instance, or returns "" when it can. The
// rules are the same on every platform, so that a configuration never
// generates a layout that another platform cannot check out.
func stackDirProblem(dir string) string {
	switch {
	case dir == ".":
		return "The folder of a stack instance cannot be the stacks folder itself, which holds the other stack folders and OpenTofu's plugin cache."
	case path.IsAbs(dir) || dir == ".." || strings.HasPrefix(dir, "../"):
		return fmt.Sprintf("The folder %q must be a relative path inside the stacks folder.", dir)
	case strings.Contains(dir, `\`):
		return fmt.Sprintf("The folder %q contains a backslash, which separates folders only on Windows. Use forward slashes, which work on every platform.", dir)
	}

	for part := range strings.SplitSeq(dir, "/") {
		base, _, _ := strings.Cut(part, ".")
		switch {
		case strings.HasPrefix(part, "."):
			return fmt.Sprintf("The folder %q has a part that starts with a dot, %q. Such folders hold the data of other tools, such as OpenTofu's .terraform, and OpenCurdle skips them when it looks for stack folders that are no longer in the configuration.", dir, part)
		case strings.ContainsFunc(part, func(r rune) bool { return r < 0x20 || strings.ContainsRune(`<>:"|?*`, r) }):
			return fmt.Sprintf("The folder %q has a part with a character that Windows does not allow in file names, %q. Leave out control characters and <>:\"|?*.", dir, part)
		case strings.HasSuffix(part, ".") || strings.HasSuffix(part, " "):
			return fmt.Sprintf("The folder %q has a part that ends with a dot or a space, %q, which Windows drops from file names.", dir, part)
		case windowsReservedNames[strings.ToUpper(base)]:
			return fmt.Sprintf("The folder %q has a part that Windows reserves for a device, %q. Set dir to another folder, or rename the env or the stack.", dir, part)
		}
	}

	return ""
}

// evalVariables combines the variables block, whose types are inferred, with
// the variable blocks, which can declare a type and other settings.
func (ev *instanceEval) evalVariables(block *hcl.Block, variableBlocks []*hcl.Block) map[string]*Variable {
	out := map[string]*Variable{}
	ev.variableRanges = map[string]hcl.Range{}

	values, attrs, ok := ev.attributeMap(block, layerScope)
	if ok {
		// Attributes are visited in source order so that diagnostics come
		// out in the same order on every run.
		for _, attr := range sortedAttributes(attrs) {
			name, val := attr.Name, values[attr.Name]
			if reservedVariableNames[name] {
				ev.errorf(attrs[name].NameRange.Ptr(), "Reserved variable name",
					"OpenTofu does not allow a variable named %q, because it is a meta-argument of module blocks.", name)
				continue
			}
			out[name] = &Variable{Value: val, Type: cty.NilType}
			ev.variableRanges[name] = attrs[name].NameRange
		}
	}

	ctx := ev.ctx(nil)
	for _, block := range variableBlocks {
		name := block.Labels[0]
		if attr := attrs[name]; attr != nil {
			ev.errorf(block.LabelRanges[0].Ptr(), "Duplicate variable",
				"The variable %q is also set in a variables block at %s. Set it in one place only.", name, attr.NameRange)
			continue
		}

		content, diags := block.Body.Content(variableSchema)
		if !ev.append(diags) {
			continue
		}

		variable := &Variable{Type: cty.NilType}
		if attr := content.Attributes["type"]; attr != nil {
			ty, defaults, diags := typeexpr.TypeConstraintWithDefaults(attr.Expr)
			if !ev.append(diags) {
				continue
			}
			variable.Type, variable.Defaults = ty, defaults
		}

		valueExpr := content.Attributes["value"].Expr
		val, diags := evalExpr(valueExpr, ctx, layerScope, cty.DynamicPseudoType)
		if !ev.append(diags) {
			continue
		}
		// Defaults are applied before the conversion, as OpenTofu does, so
		// that a missing optional attribute gets its default instead of null.
		if variable.Type != cty.NilType {
			if variable.Defaults != nil {
				val = variable.Defaults.Apply(val)
			}
			val, diags = convertValue(val, variable.Type, valueExpr, ctx)
			if !ev.append(diags) {
				continue
			}
		}
		if !ev.append(checkWritable(val, valueExpr, name)) {
			continue
		}
		variable.Value = val

		if attr := content.Attributes["description"]; attr != nil {
			description, diags := evalString(attr, ctx, layerScope)
			if ev.append(diags) {
				variable.Description = description
			}
		}
		if attr := content.Attributes["sensitive"]; attr != nil {
			sensitive, diags := evalBool(attr, ctx, layerScope)
			if ev.append(diags) {
				variable.Sensitive = sensitive
			}
		}
		if attr := content.Attributes["nullable"]; attr != nil {
			nullable, diags := evalBool(attr, ctx, layerScope)
			if !ev.append(diags) {
				continue
			}
			variable.NotNullable = !nullable
			// The generated declaration has no default, so OpenTofu and
			// Terraform reject a null value as not set. Saying so here
			// points at the value instead of the generated files.
			if v, _ := val.Unmark(); !nullable && v.IsKnown() && v.IsNull() {
				ev.errorf(valueExpr.Range().Ptr(), "Null value for a non-nullable variable",
					"The variable %q sets nullable = false, so its value cannot be null. OpenTofu would reject it as not set, since the generated declaration has no default.", name)
				continue
			}
		}

		out[name] = variable
		ev.variableRanges[name] = block.LabelRanges[0]
	}

	return out
}

func (ev *instanceEval) evalApp(block *hcl.Block, inst *Instance) *App {
	// The rest of the body holds the module arguments, which appAttributes
	// reads below.
	content, _, diags := block.Body.PartialContent(appSchema)
	if !ev.append(diags) {
		return nil
	}

	ctx := ev.ctx(nil)
	app := &App{Arguments: map[string]cty.Value{}, Outputs: map[string]AppOutput{}}

	sourceAttr := content.Attributes["source"]
	source, diags := evalString(sourceAttr, ctx, layerScope)
	if !ev.append(diags) {
		return nil
	}

	// Local sources are resolved against the file that declares them, which
	// is what makes defaults and overrides in different files work, and
	// what lets the renderer later point at them from any stack folder.
	written := source
	if strings.HasPrefix(source, "./") || strings.HasPrefix(source, "../") {
		app.Local = true
		source = filepath.Join(filepath.Dir(sourceAttr.Range.Filename), filepath.FromSlash(source))
		if abs, err := filepath.Abs(source); err == nil {
			source = abs
		}
		// The generated module source is relative to the stack folder, which
		// is impossible for a source on another volume on Windows.
		if _, err := filepath.Rel(ev.st.stacksDir, source); err != nil {
			ev.errorf(sourceAttr.Expr.Range().Ptr(), "Invalid app source",
				"The app source %s cannot be reached with a relative path from the stacks folder %s.", source, ev.st.stacksDir)
			return nil
		}
	}
	app.Source = source

	// A null version lets a higher layer drop the version of a lower one,
	// as when a stack replaces a registry source with a local path.
	if attr := content.Attributes["version"]; attr != nil {
		val, diags := evalExpr(attr.Expr, ctx, layerScope, cty.String)
		if ev.append(diags) {
			switch {
			case !val.IsKnown():
				ev.append(hcl.Diagnostics{requireKnown(attr, val)})
			case !val.IsNull():
				app.Version = val.AsString()
			}
		}
	}
	if app.Local && app.Version != "" {
		attr := content.Attributes["version"]
		ev.errorf(attr.Expr.Range().Ptr(), "Version for a local app",
			"The app source %q is a local path, set at %s, and OpenTofu accepts no version for a local module. Remove the version, or set it to null in the layer that sets the local source.",
			written, sourceAttr.Range)
	}

	args, outputs := ev.appAttributes(block.Body, ctx)
	for _, attr := range sortedAttributes(args) {
		if reservedVariableNames[attr.Name] {
			ev.errorf(attr.NameRange.Ptr(), "Reserved argument name",
				"An app cannot take an argument named %q, because it is a meta-argument of module blocks.", attr.Name)
			continue
		}
		s := layerScope.readingOutputs(ev.outputs)
		val, diags := evalExpr(attr.Expr, ctx, s, cty.DynamicPseudoType)
		if ev.append(diags) && ev.append(writable(val, attr.Expr, attr.Name, s)) {
			app.Arguments[attr.Name] = val
		}
	}

	app.Providers = ev.evalAppProviders(content.Attributes["providers"], inst)

	for _, attr := range sortedAttributes(outputs) {
		output, diags := evalAppOutput(attr, ctx)
		if ev.append(diags) {
			app.Outputs[attr.Name] = output
		}
	}

	return app
}

// appAttributes returns the module arguments and the outputs of an app block
// whose layers are merged. It walks the layers from the lowest up, because
// each layer's unset list removes the arguments and outputs that the layers
// below it set, which the merged body no longer tells apart.
func (ev *instanceEval) appAttributes(body hcl.Body, ctx *hcl.EvalContext) (hcl.Attributes, hcl.Attributes) {
	args, outputs := hcl.Attributes{}, hcl.Attributes{}

	for _, layer := range layerBodies(body) {
		layerArgs, diags := appArguments(layer)
		ev.append(diags)
		content, _, diags := layer.PartialContent(relaxSchema(appSchema))
		ev.append(diags)
		layerOutputs := hcl.Attributes{}
		if content != nil {
			for _, nested := range content.Blocks {
				attrs, diags := nested.Body.JustAttributes()
				ev.append(diags)
				maps.Copy(layerOutputs, attrs)
			}
		}

		if content != nil && content.Attributes["unset"] != nil {
			ev.unset(content.Attributes["unset"], ctx, args, outputs, layerArgs, layerOutputs)
		}

		maps.Copy(args, layerArgs)
		maps.Copy(outputs, layerOutputs)
	}

	return args, outputs
}

// appSettings lists the names in an app block that are OpenCurdle's own
// settings rather than module arguments or outputs.
var appSettings = map[string]bool{
	"source":    true,
	"version":   true,
	"providers": true,
	"unset":     true,
	"outputs":   true,
}

// unset removes the names that an app block's unset attribute lists from the
// arguments and outputs of the layers below it. A name that nothing below
// sets is an error rather than ignored, because it is most likely a typo,
// which would otherwise leave in place the argument it was meant to remove.
func (ev *instanceEval) unset(attr *hcl.Attribute, ctx *hcl.EvalContext, args, outputs, layerArgs, layerOutputs hcl.Attributes) {
	names, diags := evalStrings(attr, ctx, layerScope.with("unset"))
	if !ev.append(diags) {
		return
	}

	// The elements' own ranges let an error point at the name it is about.
	var elems []hclsyntax.Expression
	if tuple, ok := attr.Expr.(*hclsyntax.TupleConsExpr); ok && len(tuple.Exprs) == len(names) {
		elems = tuple.Exprs
	}
	subject := func(i int) *hcl.Range {
		if elems != nil {
			return elems[i].Range().Ptr()
		}
		return attr.Expr.Range().Ptr()
	}

	seen := map[string]bool{}
	for i, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true

		_, isArg := args[name]
		_, isOutput := outputs[name]
		switch {
		case appSettings[name]:
			ev.errorf(subject(i), "Invalid unset",
				"%q is a setting of the app itself, not a module argument or an output, so it cannot be unset.", name)
		case layerArgs[name] != nil || layerOutputs[name] != nil:
			ev.errorf(subject(i), "Invalid unset",
				"This app block both sets and unsets %q. unset only removes what lower layers set, and setting %q already replaces it.", name, name)
		case !isArg && !isOutput:
			ev.errorf(subject(i), "Nothing to unset",
				"No lower layer sets an app argument or output named %q, so there is nothing to unset.", name)
		default:
			delete(args, name)
			delete(outputs, name)
		}
	}
}

// evalAppOutput evaluates an entry of an app's outputs block, which is either
// the output's description or an object with the optional attributes
// description and sensitive.
func evalAppOutput(attr *hcl.Attribute, ctx *hcl.EvalContext) (AppOutput, hcl.Diagnostics) {
	val, diags := evalExpr(attr.Expr, ctx, layerScope.with("outputs"), cty.DynamicPseudoType)
	if diags.HasErrors() {
		return AppOutput{}, diags
	}
	if d := requireKnown(attr, val); d != nil {
		return AppOutput{}, append(diags, d)
	}

	ty := val.Type()
	if ty.IsPrimitiveType() {
		description, convDiags := convertValue(val, cty.String, attr.Expr, ctx)
		diags = append(diags, convDiags...)
		if convDiags.HasErrors() {
			return AppOutput{}, diags
		}
		return AppOutput{Description: description.AsString()}, diags
	}
	if !ty.IsObjectType() && !ty.IsMapType() {
		return AppOutput{}, append(diags, &hcl.Diagnostic{
			Severity: hcl.DiagError,
			Summary:  "Invalid output",
			Detail: fmt.Sprintf("The output %q must be a description, or an object with the optional attributes "+
				"description and sensitive.", attr.Name),
			Subject: attr.Expr.Range().Ptr(),
		})
	}

	var output AppOutput
	elems := val.AsValueMap()
	for _, key := range sortedKeys(elems) {
		elem := elems[key]
		subject := objectKeyRange(attr.Expr, key)
		want := cty.String
		switch key {
		case "description":
		case "sensitive":
			want = cty.Bool
		default:
			diags = append(diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  "Unsupported attribute",
				Detail: fmt.Sprintf("The output %q has an attribute %q, but only description and sensitive are "+
					"expected.", attr.Name, key),
				Subject: subject,
			})
			continue
		}

		converted, err := convert.Convert(elem, want)
		if err == nil && (converted.IsNull() || !converted.IsWhollyKnown()) {
			err = fmt.Errorf("the value must be known and not null")
		}
		if err != nil {
			diags = append(diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  "Invalid output",
				Detail:   fmt.Sprintf("The attribute %q of the output %q is invalid: %s.", key, attr.Name, err),
				Subject:  subject,
			})
			continue
		}
		if key == "description" {
			output.Description = converted.AsString()
		} else {
			output.Sensitive = converted.True()
		}
	}

	return output, diags
}

// objectKeyRange returns the range of an object constructor's item with the
// given key, so that a diagnostic about one attribute points at it, or the
// range of the whole expression when the key cannot be found.
func objectKeyRange(expr hcl.Expression, key string) *hcl.Range {
	if obj, ok := expr.(*hclsyntax.ObjectConsExpr); ok {
		for _, item := range obj.Items {
			k, diags := item.KeyExpr.Value(nil)
			if !diags.HasErrors() && k.Type() == cty.String && k.IsKnown() && !k.IsNull() && k.AsString() == key {
				rng := hcl.RangeBetween(item.KeyExpr.Range(), item.ValueExpr.Range())
				return &rng
			}
		}
	}

	return expr.Range().Ptr()
}

// evalAppProviders returns the providers map of the app module. OpenTofu
// never passes aliased provider configurations to a module by itself, so when
// the stack uses aliases and the app does not say what to pass, the aliases
// are passed under their own addresses. Default configurations are left out
// of that map: OpenTofu still lets the module inherit them, and passing one
// explicitly fails for a module that does not declare that provider itself.
func (ev *instanceEval) evalAppProviders(attr *hcl.Attribute, inst *Instance) map[string]string {
	// When the stack's providers list failed to evaluate, every provider the
	// app is given would be reported as unused.
	if ev.providersFailed {
		return nil
	}

	listed := map[string]bool{}
	var aliases []string
	for _, ip := range inst.Providers {
		listed[ip.Address()] = true
		if ip.Alias != "" {
			aliases = append(aliases, ip.Address())
		}
	}

	val := cty.NullVal(cty.DynamicPseudoType)
	if attr != nil {
		var diags hcl.Diagnostics
		val, diags = evalExpr(attr.Expr, ev.ctx(nil), layerScope, cty.DynamicPseudoType)
		if !ev.append(diags) {
			return nil
		}
	}

	// A null map lets a higher layer return to the automatic behaviour after
	// a lower layer set the map.
	if !val.IsMarked() && val.IsKnown() && val.IsNull() {
		if len(aliases) == 0 {
			return nil
		}
		out := map[string]string{}
		for _, address := range aliases {
			out[address] = address
		}
		return out
	}

	// An explicit map is never nil, even when it is empty, because an empty
	// map passes no providers at all, while nil inherits the defaults.
	out := map[string]string{}
	ty := val.Type()
	if val.IsMarked() || !val.IsKnown() || val.IsNull() || (!ty.IsObjectType() && !ty.IsMapType()) {
		ev.errorf(attr.Expr.Range().Ptr(), "Invalid value",
			"The app's providers must be a map from provider addresses in the app module, such as \"aws.src\", to providers of the stack, such as provider.aws.us_east_1.")
		return out
	}

	elems := val.AsValueMap()
	for _, key := range sortedKeys(elems) {
		elem := elems[key]
		name, alias, hasDot := strings.Cut(key, ".")
		if !hclsyntax.ValidIdentifier(name) || (hasDot && !hclsyntax.ValidIdentifier(alias)) {
			ev.errorf(attr.Expr.Range().Ptr(), "Invalid provider address",
				"%q is not a provider address. Write the provider's name, such as \"aws\", or its name and alias, such as \"aws.src\".", key)
			continue
		}
		kind, address := classifyRef(elem)
		if kind != refProvider || address == "" {
			ev.errorf(attr.Expr.Range().Ptr(), "Invalid reference",
				"The provider passed as %q must be a reference to %s.", key, refProvider)
			continue
		}
		if !listed[address] {
			ev.errorf(attr.Expr.Range().Ptr(), "Provider not used by the stack",
				"The app is given provider.%s as %q, but the stack does not list provider.%s in providers.", address, key, address)
			continue
		}
		out[key] = address
	}

	return out
}

// evalRequiredProviders resolves the required providers of an instance: those
// it lists, and for every other provider configuration it uses, the required
// provider of the same name.
func (ev *instanceEval) evalRequiredProviders(inst *Instance, attr, providersAttr *hcl.Attribute) {
	byName := map[string]*RequiredProvider{}
	if attr != nil {
		ids, diags := evalRefs(attr, ev.ctx(nil), layerScope, refRequiredProvider)
		if !ev.append(diags) {
			return
		}
		for _, id := range ids {
			req := ev.st.requirements[id]
			if req == nil {
				ev.errorf(attr.Expr.Range().Ptr(), "Reference to undeclared required provider",
					"No required_provider %q has been declared.", id)
				continue
			}
			// OpenTofu installs one version of each provider for a whole
			// configuration, so a stack cannot require two of them.
			if prev := byName[req.Name]; prev != nil {
				ev.errorf(attr.Expr.Range().Ptr(), "Conflicting required providers",
					"required_provider.%s and required_provider.%s are both named %q. A stack can require only one version of a provider.", prev.ID, req.ID, req.Name)
				continue
			}
			byName[req.Name] = req
		}
	}

	// A provider configuration brings the required provider of the same name
	// with it, unless the stack lists another one with that local name.
	failed := false
	for _, ip := range inst.Providers {
		if byName[ip.Name] != nil {
			continue
		}
		req := ev.st.requirements[ip.Name]
		if req != nil && req.Name == ip.Name {
			byName[ip.Name] = req
			continue
		}

		failed = true
		byName[ip.Name] = &RequiredProvider{}
		subject := providersAttr
		if attr != nil {
			subject = attr
		}
		if req != nil {
			ev.errorf(subject.Expr.Range().Ptr(), "Missing required provider",
				"The stack uses provider.%s, but required_provider.%s has the local name %q. List a required provider named %q in required_providers.", ip.Address(), req.ID, req.Name, ip.Name)
		} else {
			ev.errorf(subject.Expr.Range().Ptr(), "Missing required provider",
				"The stack uses provider.%s, but no required_provider %q has been declared. Declare one with the provider's source and version, or list a required provider named %q in required_providers.", ip.Address(), ip.Name, ip.Name)
		}
	}
	if failed {
		return
	}

	for _, name := range sortedKeys(byName) {
		inst.RequiredProviders = append(inst.RequiredProviders, byName[name])
	}
}

// evalProviders evaluates the instance's provider configurations and
// environment, and returns the secrets that provider configuration uses.
func (ev *instanceEval) evalProviders(inst *Instance, environment *hcl.Block) map[string]bool {
	ctx := ev.ctx(map[string]cty.Value{"secret": ev.st.secretsValue()})
	providerSecrets, envSecrets := map[string]bool{}, map[string]bool{}

	for _, ip := range inst.Providers {
		decl := ev.st.providers[ip.Name]
		body := decl.body
		if ip.Alias != "" {
			body = decl.aliases[ip.Alias]
		}
		config, diags := evalBody(body, ctx, providerScope.readingOutputs(ev.outputs))
		if !ev.append(diags) {
			continue
		}
		ip.Config = config
		ip.Config.collectSecrets(providerSecrets)
	}

	if environment != nil {
		attrs, diags := environment.Body.JustAttributes()
		if ev.append(diags) {
			inst.Environment = map[string]cty.Value{}
			for _, attr := range sortedAttributes(attrs) {
				// The runner passes these secrets as TF_VAR_<name>, which an
				// environment variable of that name would replace.
				if name, ok := strings.CutPrefix(attr.Name, "TF_VAR_"); ok && providerSecrets[name] {
					ev.errorf(attr.NameRange.Ptr(), "Conflicting environment variable",
						"The environment variable %s would replace the secret %q, which OpenCurdle passes to provider configuration as %s. Rename the variable or the secret.", attr.Name, name, attr.Name)
					continue
				}
				val, diags := evalExpr(attr.Expr, ctx, environmentScope, cty.String)
				if !ev.append(diags) {
					continue
				}
				if unmarked, _ := val.Unmark(); !unmarked.IsKnown() || unmarked.IsNull() {
					ev.errorf(attr.Expr.Range().Ptr(), "Invalid value",
						"The environment variable %s must be a known string.", attr.Name)
					continue
				}
				inst.Environment[attr.Name] = val
				collectSecrets(val, envSecrets)
			}
		}
	}

	ev.evalSecrets(inst, providerSecrets, envSecrets)

	return providerSecrets
}

// evalSecrets resolves the secrets that provider configuration and the
// environment use.
func (ev *instanceEval) evalSecrets(inst *Instance, providerSecrets, envSecrets map[string]bool) {
	used := maps.Clone(providerSecrets)
	maps.Copy(used, envSecrets)

	ctx := ev.ctx(map[string]cty.Value{"secret_source": ev.st.secretSourcesValue()})
	for _, name := range sortedKeys(used) {
		decl := ev.st.secrets[name]

		source, diags := evalRef(decl.source, ctx, secretScope, refSecretSource)
		if !ev.append(diags) {
			continue
		}
		if ev.st.secretSources[source] == nil {
			ev.errorf(decl.source.Expr.Range().Ptr(), "Reference to undeclared secret source",
				"No secret source named %q has been declared.", source)
			continue
		}
		key, diags := evalString(decl.key, ctx, secretScope)
		if !ev.append(diags) {
			continue
		}

		inst.Secrets = append(inst.Secrets, &InstanceSecret{Name: name, Source: source, Key: key, Provider: providerSecrets[name]})
	}
}

// attributeMap evaluates the attributes of an attributes-only block such as
// params, labels or variables. A missing block yields an empty map. The
// attributes are returned too, so that later checks can point at the
// attribute in whichever layer defined it.
func (ev *instanceEval) attributeMap(block *hcl.Block, s scope) (map[string]cty.Value, hcl.Attributes, bool) {
	out := map[string]cty.Value{}
	if block == nil {
		return out, nil, true
	}

	attrs, diags := block.Body.JustAttributes()
	if !ev.append(diags) {
		return nil, nil, false
	}

	ctx := ev.ctx(nil)
	ok := true
	for _, attr := range sortedAttributes(attrs) {
		val, diags := evalExpr(attr.Expr, ctx, s, cty.DynamicPseudoType)
		if !diags.HasErrors() {
			diags = append(diags, writable(val, attr.Expr, attr.Name, s)...)
		}
		if !ev.append(diags) {
			ok = false
			continue
		}
		out[attr.Name] = val
	}

	return out, attrs, ok
}

// writable checks a value that is written to the generated files (see
// checkWritable). When the needs list could not be evaluated, outputs of
// needed stacks are unknown, and the error about needs already says why.
func writable(val cty.Value, expr hcl.Expression, name string, s scope) hcl.Diagnostics {
	if s.outputs != nil && s.outputs.unavailable {
		return nil
	}

	return checkWritable(val, expr, name)
}

// evalBody evaluates a body whose structure is not known in advance, such as
// a provider configuration or backend settings. Merged bodies are combined
// before evaluation (see bodyPartsOf), so that an attribute a higher layer
// replaces is never evaluated.
func evalBody(body hcl.Body, ctx *hcl.EvalContext, s scope) (*Body, hcl.Diagnostics) {
	parts, diags := bodyPartsOf(body)
	out := &Body{Attributes: map[string]cty.Value{}}

	for _, attr := range sortedAttributes(parts.attrs) {
		val, valDiags := evalExpr(attr.Expr, ctx, s, cty.DynamicPseudoType)
		if !valDiags.HasErrors() {
			valDiags = append(valDiags, writable(val, attr.Expr, attr.Name, s)...)
		}
		diags = append(diags, valDiags...)
		out.Attributes[attr.Name] = val
	}

	// In OpenTofu's JSON syntax, arguments and blocks look alike, and so do
	// the labels of a block and the block types nested in it, so the
	// generated file would merge them into something neither meant.
	labelCounts := map[string]int{}
	for _, block := range parts.blocks {
		rng := block.defRange
		// Without this, the content of a dynamic block would be evaluated as
		// an ordinary block, and its iterator reported as an unknown name.
		if block.typ == "dynamic" {
			name := "<type>"
			if len(block.labels) == 1 && hclsyntax.ValidIdentifier(block.labels[0]) {
				name = block.labels[0]
			}
			diags = append(diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  "Unsupported dynamic block",
				Detail: fmt.Sprintf("OpenCurdle does not expand dynamic blocks. Write the blocks out, or set %s as an argument to a list of objects, one for each block, "+
					"as in %s = [for v in local.values : { ... }]; OpenTofu reads such a list in the generated file as blocks.", name, name),
				Subject: &rng,
			})
			continue
		}
		if _, isArgument := parts.attrs[block.typ]; isArgument {
			diags = append(diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  "Argument and block with the same name",
				Detail:   fmt.Sprintf("%q is used both as an argument and as a block. They look alike in OpenTofu's JSON syntax, so the generated file would merge them.", block.typ),
				Subject:  &rng,
			})
			continue
		}
		if count, seen := labelCounts[block.typ]; seen && count != len(block.labels) {
			diags = append(diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  "Inconsistent block labels",
				Detail:   fmt.Sprintf("Blocks of type %q are used with %d and with %d labels, which collide in OpenTofu's JSON syntax.", block.typ, count, len(block.labels)),
				Subject:  &rng,
			})
			continue
		}
		labelCounts[block.typ] = len(block.labels)

		nested, nestedDiags := evalBody(block.body, ctx, s)
		diags = append(diags, nestedDiags...)
		out.Blocks = append(out.Blocks, &Block{Type: block.typ, Labels: block.labels, Body: nested, DeclRange: block.defRange})
	}

	return out, diags
}

// bodyParts holds the unevaluated attributes and nested blocks of a body.
type bodyParts struct {
	attrs  hcl.Attributes
	blocks []bodyPart
}

type bodyPart struct {
	typ      string
	labels   []string
	body     hcl.Body
	defRange hcl.Range
}

func (p bodyPart) key() string {
	return p.typ + "\x00" + strings.Join(p.labels, "\x00")
}

// appArguments returns the attributes of an app body that appSchema does not
// describe: the arguments of the app module. HCL cannot read the rest of a
// body as attributes while that body holds blocks, so the attributes are
// collected from bodyPartsOf, which also applies the layering rules.
func appArguments(body hcl.Body) (hcl.Attributes, hcl.Diagnostics) {
	parts, diags := bodyPartsOf(body)
	if parts == nil {
		return hcl.Attributes{}, diags
	}

	known := map[string]bool{}
	for _, attr := range appSchema.Attributes {
		known[attr.Name] = true
	}
	allowedBlocks := map[string]bool{}
	for _, block := range appSchema.Blocks {
		allowedBlocks[block.Type] = true
	}

	attrs := hcl.Attributes{}
	for name, attr := range parts.attrs {
		if !known[name] {
			attrs[name] = attr
		}
	}
	for _, block := range parts.blocks {
		if !allowedBlocks[block.typ] {
			rng := block.body.MissingItemRange()
			diags = append(diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  "Unsupported block type",
				Detail:   fmt.Sprintf("Blocks of type %q are not expected in an app block. Module arguments are written as attributes.", block.typ),
				Subject:  &rng,
			})
		}
	}

	return attrs, diags
}

// bodyPartsOf splits a body into attributes and nested blocks without a
// schema. Native syntax bodies keep their nested blocks; merged bodies have
// their layers combined with mergeBodyParts.
func bodyPartsOf(body hcl.Body) (*bodyParts, hcl.Diagnostics) {
	switch b := body.(type) {
	case *mergedBody:
		var diags hcl.Diagnostics
		var out *bodyParts
		for _, layer := range b.layers {
			parts, layerDiags := bodyPartsOf(layer)
			diags = append(diags, layerDiags...)
			out = mergeBodyParts(out, parts)
		}
		return out, diags

	case *hclsyntax.Body:
		out := &bodyParts{attrs: hcl.Attributes{}}
		for name, attr := range b.Attributes {
			out.attrs[name] = attr.AsHCLAttribute()
		}
		for _, block := range b.Blocks {
			out.blocks = append(out.blocks, bodyPart{typ: block.Type, labels: block.Labels, body: block.Body, defRange: block.DefRange()})
		}
		return out, nil

	default:
		attrs, diags := body.JustAttributes()
		return &bodyParts{attrs: attrs}, diags
	}
}

// mergeBodyParts applies the layering rules to bodies without a schema.
// Attributes of the higher body replace those of the lower one. A block type
// and label combination that appears exactly once in both bodies merges
// recursively. When either body repeats it, as with list-like blocks such as
// rules, the higher body's blocks replace the lower body's ones, because there
// is no way to tell which blocks correspond to each other.
func mergeBodyParts(lower, higher *bodyParts) *bodyParts {
	if lower == nil {
		return higher
	}

	out := &bodyParts{attrs: hcl.Attributes{}}
	maps.Copy(out.attrs, lower.attrs)
	maps.Copy(out.attrs, higher.attrs)

	count := func(blocks []bodyPart) map[string]int {
		counts := map[string]int{}
		for _, block := range blocks {
			counts[block.key()]++
		}
		return counts
	}
	lowerCount, higherCount := count(lower.blocks), count(higher.blocks)
	mergesWith := func(key string) bool {
		return lowerCount[key] == 1 && higherCount[key] == 1
	}

	higherByKey := map[string]bodyPart{}
	for _, block := range higher.blocks {
		higherByKey[block.key()] = block
	}

	for _, block := range lower.blocks {
		key := block.key()
		switch {
		case higherCount[key] == 0:
			out.blocks = append(out.blocks, block)
		case mergesWith(key):
			block.body = mergeBodies(block.body, higherByKey[key].body)
			out.blocks = append(out.blocks, block)
		}
	}
	for _, block := range higher.blocks {
		if !mergesWith(block.key()) {
			out.blocks = append(out.blocks, block)
		}
	}

	return out
}

func (b *Body) collectSecrets(used map[string]bool) {
	if b == nil {
		return
	}
	for _, val := range b.Attributes {
		collectSecrets(val, used)
	}
	for _, block := range b.Blocks {
		block.Body.collectSecrets(used)
	}
}

// collectSecrets records the secrets that the placeholders in val stand
// for. Values that leave evalExpr have been checked, so every string parses
// and every placeholder is backed by a mark.
func collectSecrets(val cty.Value, used map[string]bool) {
	_ = cty.Walk(val, func(_ cty.Path, v cty.Value) (bool, error) {
		v, _ = v.Unmark()
		if v.Type() != cty.String || !v.IsKnown() || v.IsNull() {
			return true, nil
		}
		t, _ := ParseTemplate(v.AsString())
		for _, p := range t {
			if p.Secret != "" {
				used[p.Secret] = true
			}
		}
		return true, nil
	})
}

func mapOrEmpty(vals map[string]cty.Value) cty.Value {
	if len(vals) == 0 {
		return cty.MapValEmpty(cty.String)
	}

	return cty.MapVal(vals)
}

func describeValue(val cty.Value) string {
	switch {
	case val.IsMarked():
		return "a secret"
	case !val.IsKnown():
		return "unknown"
	case val.IsNull():
		return "null"
	default:
		return val.Type().FriendlyName()
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	return keys
}

// checkRemoteStateNames reports reads of instances whose
// terraform_remote_state data sources would have the same name, such as
// a_b/c and a/b_c, which are both read through a_b_c.
func checkRemoteStateNames(reads []OutputRead) hcl.Diagnostics {
	var diags hcl.Diagnostics
	first := map[string]string{}
	for _, read := range reads {
		name := RemoteStateName(read.Instance)
		prev, ok := first[name]
		if !ok {
			first[name] = read.Instance
			continue
		}
		rng := read.Range
		diags = append(diags, &hcl.Diagnostic{
			Severity: hcl.DiagError,
			Summary:  "Conflicting remote state names",
			Detail:   fmt.Sprintf("The outputs of %s and %s would both be read through data.terraform_remote_state.%s. Rename an env or a stack.", prev, read.Instance, name),
			Subject:  &rng,
		})
	}

	return diags
}

// instanceDiags collects the diagnostics of every instance and combines those
// that are identical, which happens when a shared layer such as defaults
// contains a mistake. Each combined diagnostic names the instances it affects.
type instanceDiags struct {
	order []string
	byKey map[string]*instanceDiag
}

type instanceDiag struct {
	diag      *hcl.Diagnostic
	instances []string
}

func (c *instanceDiags) add(instance string, diags hcl.Diagnostics) {
	if c.byKey == nil {
		c.byKey = map[string]*instanceDiag{}
	}

	for _, diag := range diags {
		subject := ""
		if diag.Subject != nil {
			subject = diag.Subject.String()
		}
		key := strings.Join([]string{fmt.Sprint(diag.Severity), diag.Summary, diag.Detail, subject}, "\x00")

		if existing, ok := c.byKey[key]; ok {
			if !slices.Contains(existing.instances, instance) {
				existing.instances = append(existing.instances, instance)
			}
			continue
		}

		c.byKey[key] = &instanceDiag{diag: diag, instances: []string{instance}}
		c.order = append(c.order, key)
	}
}

func (c *instanceDiags) result() hcl.Diagnostics {
	var out hcl.Diagnostics
	for _, key := range c.order {
		entry := c.byKey[key]
		diag := *entry.diag

		note := fmt.Sprintf("This happened while evaluating the stack instance %s.", entry.instances[0])
		if len(entry.instances) > 1 {
			note = fmt.Sprintf("This happened while evaluating the stack instances %s.", joinList(entry.instances))
		}

		if diag.Detail == "" {
			diag.Detail = note
		} else {
			diag.Detail += "\n\n" + note
		}
		out = append(out, &diag)
	}

	return out
}

// joinList joins items as an English list: "a", "a and b", "a, b and c".
func joinList(items []string) string {
	if len(items) <= 1 {
		return strings.Join(items, "")
	}

	last := len(items) - 1
	return strings.Join(items[:last], ", ") + " and " + items[last]
}
