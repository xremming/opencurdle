package config

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/typeexpr"
	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

// Loader reads and evaluates configuration files. It keeps the parsed files so
// that diagnostics can be printed with source snippets.
type Loader struct {
	parser *hclparse.Parser
}

// NewLoader returns a Loader with no files loaded.
func NewLoader() *Loader {
	return &Loader{parser: hclparse.NewParser()}
}

// Files returns every file the loader has parsed, keyed by filename.
func (l *Loader) Files() map[string]*hcl.File {
	return l.parser.Files()
}

// IsConfigFile reports whether a file directly in a configuration folder is
// part of the configuration: a .hcl file whose name does not start with a
// dot. Dotfiles such as .tflint.hcl are other tools' configuration, which
// commonly sits in the same folder.
func IsConfigFile(name string) bool {
	return strings.HasSuffix(name, ".hcl") && !strings.HasPrefix(name, ".")
}

// LoadDir loads the configuration files in dir, as IsConfigFile selects them.
// Subdirectories are not read. It returns a nil Config when the diagnostics
// contain errors.
func (l *Loader) LoadDir(dir string) (*Config, hcl.Diagnostics) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, hcl.Diagnostics{{
			Severity: hcl.DiagError,
			Summary:  "Failed to read configuration directory",
			Detail:   fmt.Sprintf("Could not read %s: %s.", dir, err),
		}}
	}

	var diags hcl.Diagnostics
	var files []*hcl.File
	for _, entry := range entries {
		if entry.IsDir() || !IsConfigFile(entry.Name()) {
			continue
		}
		file, fileDiags := l.parser.ParseHCLFile(filepath.Join(dir, entry.Name()))
		diags = append(diags, fileDiags...)
		if file != nil {
			files = append(files, file)
		}
	}

	if len(files) == 0 && !diags.HasErrors() {
		return nil, hcl.Diagnostics{{
			Severity: hcl.DiagError,
			Summary:  "No configuration files",
			Detail:   fmt.Sprintf("The directory %s contains no .hcl files, apart from any whose name starts with a dot, which belong to other tools.", dir),
		}}
	}
	if diags.HasErrors() {
		hintForeignFiles(files, diags)
		return nil, diags
	}

	st := &state{
		baseDir:       filepath.Clean(dir),
		funcs:         functions(),
		data:          map[string]map[string]cty.Value{},
		locals:        map[string]cty.Value{},
		envs:          map[string]*envDecl{},
		requirements:  map[string]*RequiredProvider{},
		providers:     map[string]*providerDecl{},
		secretSources: map[string]*secretSourceDecl{},
		secrets:       map[string]*secretDecl{},
		stacks:        map[string]*stackDecl{},
	}
	if abs, err := filepath.Abs(dir); err == nil {
		st.repoDir, _ = repositoryRoot(abs)
	}
	cfg := st.load(files)
	diags = append(diags, st.diags...)
	if diags.HasErrors() {
		hintForeignFiles(files, diags)
		return nil, diags
	}

	return cfg, diags
}

// state holds the declarations and values collected while loading.
type state struct {
	diags hcl.Diagnostics
	funcs map[string]function.Function

	// baseDir is the configuration directory, which the stacks folder is
	// relative to by default.
	baseDir string

	// repoDir is the root of the repository that holds the configuration,
	// which paths in the configuration must stay inside, or empty outside a
	// repository.
	repoDir string

	stacksDir string
	tool      Tool

	// pluginCacheDir is the plugin_cache_dir of the opentofu block, or nil
	// without one.
	pluginCacheDir *string

	data   map[string]map[string]cty.Value
	locals map[string]cty.Value

	envOrder []string
	envs     map[string]*envDecl

	// Required providers are keyed by their label, which is not always their
	// local name in OpenTofu.
	requirementOrder []string
	requirements     map[string]*RequiredProvider

	providerOrder []string
	providers     map[string]*providerDecl

	secretSourceOrder []string
	secretSources     map[string]*secretSourceDecl

	secrets map[string]*secretDecl

	defaults hcl.Body

	stackOrder []string
	stacks     map[string]*stackDecl

	instances []*instanceDecl
}

type envDecl struct {
	env  *Env
	body hcl.Body
}

type providerDecl struct {
	provider *Provider

	// body is the default configuration without its alias argument, or nil
	// without a default configuration. aliases holds the alias bodies the
	// same way.
	body    hcl.Body
	aliases map[string]hcl.Body
}

type secretSourceDecl struct {
	source *SecretSource
}

type secretDecl struct {
	name   string
	source *hcl.Attribute
	key    *hcl.Attribute
}

type stackDecl struct {
	name      string
	envs      []string
	body      hcl.Body
	overrides map[string]hcl.Body
	declRange hcl.Range
}

type instanceDecl struct {
	id    string
	stack *stackDecl
	env   string
}

func (st *state) errorf(subject *hcl.Range, summary, format string, args ...any) {
	st.diags = append(st.diags, &hcl.Diagnostic{
		Severity: hcl.DiagError,
		Summary:  summary,
		Detail:   fmt.Sprintf(format, args...),
		Subject:  subject,
	})
}

// foreignFileSuffixes end the names of .hcl files that other tools keep
// next to their configuration, such as Terragrunt's terragrunt.hcl or
// Packer's templates. They are known by name because they often use
// OpenCurdle's block names too, such as Terragrunt's locals and terraform.
var foreignFileSuffixes = []string{
	"terragrunt.hcl", ".terragrunt.hcl", "terragrunt.stack.hcl", "terragrunt.values.hcl",
	".pkr.hcl", ".pkrvars.hcl", ".nomad.hcl", ".tftest.hcl", ".tfmock.hcl",
}

// hintForeignFiles explains the first error about each file that most likely
// belongs to another tool: one named like another tool's file, or one in
// which OpenCurdle knows none of the top-level blocks and arguments. HCL's
// errors about unexpected blocks do not tell that such a file is not meant
// for OpenCurdle, nor how to keep the two apart.
func hintForeignFiles(files []*hcl.File, diags hcl.Diagnostics) {
	bodies := map[string]*hclsyntax.Body{}
	for _, file := range files {
		if body, ok := file.Body.(*hclsyntax.Body); ok {
			bodies[body.SrcRange.Filename] = body
		}
	}

	seen := map[string]bool{}
	for _, diag := range diags {
		if diag.Subject == nil || seen[diag.Subject.Filename] {
			continue
		}
		filename := diag.Subject.Filename
		seen[filename] = true

		name := filepath.Base(filename)
		var reason string
		switch {
		case name == MarkerFile:
			continue
		case slices.ContainsFunc(foreignFileSuffixes, func(suffix string) bool { return name == suffix || strings.HasSuffix(name, suffix) }):
			reason = fmt.Sprintf("%s is named like a file of another tool, so it probably belongs to that tool.", name)
		case bodies[filename] != nil && foreignBody(bodies[filename]):
			reason = fmt.Sprintf("None of the blocks and arguments in %s are OpenCurdle's, so it probably belongs to another tool.", name)
		default:
			continue
		}
		diag.Detail += fmt.Sprintf(" %s Every .hcl file next to %s is part of the configuration, unless its name starts with a dot: keep the configuration in a folder of its own, and point to it with a %s file.",
			reason, MarkerFile, pointerFiles[0])
	}
}

// foreignBody reports whether a file has top-level blocks or arguments, but
// none that the root schema knows.
func foreignBody(body *hclsyntax.Body) bool {
	for name := range body.Attributes {
		if slices.ContainsFunc(rootSchema.Attributes, func(attr hcl.AttributeSchema) bool { return attr.Name == name }) {
			return false
		}
	}
	for _, block := range body.Blocks {
		if slices.ContainsFunc(rootSchema.Blocks, func(header hcl.BlockHeaderSchema) bool { return header.Type == block.Type }) {
			return false
		}
	}

	return len(body.Attributes)+len(body.Blocks) > 0
}

func (st *state) load(files []*hcl.File) *Config {
	content, diags := hcl.MergeFiles(files).Content(rootSchema)
	st.diags = append(st.diags, diags...)
	if content == nil {
		return nil
	}

	blocks := map[string][]*hcl.Block{}
	for _, block := range content.Blocks {
		blocks[block.Type] = append(blocks[block.Type], block)
	}

	// Each phase only needs the values of the phases before it. Stopping at
	// the first failing phase avoids follow-up errors about values that could
	// not be computed.
	phases := []func(){
		func() { st.loadTool(blocks["opentofu"], blocks["terraform"]) },
		func() { st.loadData(blocks["data"]) },
		func() { st.loadLocals(blocks["locals"]) },
		func() { st.loadStacksDir(content.Attributes["stacks_dir"]) },
		func() {
			st.loadEnvs(blocks["env"])
			st.loadRequiredProviders(blocks["required_provider"])
			st.loadProviders(blocks["provider"])
			st.loadSecretSources(blocks["secret_source"])
			st.loadSecrets(blocks["secret"])
			st.loadDefaults(blocks["defaults"])
		},
		func() { st.loadEnvOrder(blocks["env"]) },
		func() { st.loadStacks(blocks["stack"]) },
		st.validateLayers,
	}
	for _, phase := range phases {
		phase()
		if st.diags.HasErrors() {
			return nil
		}
	}

	return st.evaluate()
}

func (st *state) globalContext(extra map[string]cty.Value) *hcl.EvalContext {
	vars := map[string]cty.Value{
		"local": cty.ObjectVal(st.locals),
		"data":  st.dataValue(),
	}
	maps.Copy(vars, extra)

	return &hcl.EvalContext{Variables: vars, Functions: st.funcs}
}

func (st *state) dataValue() cty.Value {
	types := map[string]cty.Value{}
	for typ, byName := range st.data {
		types[typ] = cty.ObjectVal(byName)
	}

	return cty.ObjectVal(types)
}

// declareName validates a block label used as a name and reports duplicates.
func (st *state) declareName(kind string, block *hcl.Block, labelIndex int, seen map[string]hcl.Range) bool {
	name := block.Labels[labelIndex]
	rng := block.LabelRanges[labelIndex]
	if !hclsyntax.ValidIdentifier(name) {
		st.errorf(&rng, fmt.Sprintf("Invalid %s name", kind),
			"%q is not a valid %s name. Names must start with a letter or an underscore and contain only letters, digits, underscores and dashes.", name, kind)
		return false
	}

	if prev, ok := seen[name]; ok {
		st.errorf(&rng, fmt.Sprintf("Duplicate %s", kind),
			"A %s named %q was already declared at %s.", kind, name, prev)
		return false
	}
	seen[name] = block.DefRange

	return true
}

func (st *state) loadStacksDir(attr *hcl.Attribute) {
	st.stacksDir = filepath.Join(st.baseDir, "stacks")
	if attr != nil {
		dir, diags := evalString(attr, st.globalContext(nil), globalScope)
		st.diags = append(st.diags, diags...)
		if diags.HasErrors() {
			return
		}

		// Like data source paths, the folder is relative to the file that
		// sets it.
		resolved, ok := st.relativePath(dir, attr, "The stacks folder")
		if !ok {
			return
		}
		st.stacksDir = resolved
	}

	if abs, err := filepath.Abs(st.stacksDir); err == nil {
		st.stacksDir = abs
	}
}

// loadTool reads the opentofu or terraform block, which chooses the tool that
// runs the stacks. Without either, the tool is OpenTofu.
func (st *state) loadTool(opentofu, terraform []*hcl.Block) {
	// The first block in the files wins, so errors point at the later ones.
	blocks := append(slices.Clone(opentofu), terraform...)
	slices.SortStableFunc(blocks, func(a, b *hcl.Block) int {
		return cmp.Or(cmp.Compare(a.DefRange.Filename, b.DefRange.Filename), cmp.Compare(a.DefRange.Start.Byte, b.DefRange.Start.Byte))
	})

	st.tool.Name = ToolOpenTofu
	for i, block := range blocks {
		if i > 0 {
			first := blocks[0]
			if block.Type == first.Type {
				st.errorf(block.DefRange.Ptr(), "Duplicate "+block.Type+" block",
					"Only one %s block is allowed. Another one was already defined at %s.", block.Type, first.DefRange)
			} else {
				st.errorf(block.DefRange.Ptr(), "Conflicting tool blocks",
					"A configuration is run either by OpenTofu or by Terraform, and the %s block at %s already chose %s.",
					first.Type, first.DefRange, Tool{Name: first.Type}.DisplayName())
			}
			continue
		}

		st.tool.Name = block.Type
		scope := noRefScope.with("the " + block.Type + " block")
		content, diags := block.Body.Content(toolSchema)
		st.diags = append(st.diags, diags...)
		if attr := content.Attributes["version"]; attr != nil {
			version, diags := evalString(attr, st.globalContext(nil), scope)
			st.diags = append(st.diags, diags...)
			st.tool.Version = version
		}
		if attr := content.Attributes["plugin_cache_dir"]; attr != nil {
			dir, diags := evalString(attr, st.globalContext(nil), scope)
			st.diags = append(st.diags, diags...)
			// An error here does not skip the rest of the block, so that
			// mistakes in lock_platforms are reported in the same run.
			if !diags.HasErrors() {
				if dir, ok := st.cacheDir(dir, attr); ok {
					st.pluginCacheDir = &dir
				}
			}
		}
		if attr := content.Attributes["lock_platforms"]; attr != nil {
			platforms, diags := evalStrings(attr, st.globalContext(nil), scope)
			st.diags = append(st.diags, diags...)
			for _, p := range platforms {
				if !platformPattern.MatchString(p) {
					st.errorf(attr.Expr.Range().Ptr(), "Invalid platform",
						"%q is not a platform. A platform is an operating system and a CPU architecture joined by an underscore, such as linux_amd64 or darwin_arm64.", p)
				}
			}
			st.tool.LockPlatforms = platforms
		}
	}
}

// cacheDir resolves a plugin_cache_dir. Like stacks_dir, the folder is
// relative to the file that sets it, and an empty string turns the cache off.
// Unlike stacks_dir, it may be absolute or start with ~ for the home folder,
// as in OpenTofu's CLI configuration, because the cache never changes what
// is generated.
func (st *state) cacheDir(dir string, attr *hcl.Attribute) (string, bool) {
	if dir == "" {
		return "", true
	}

	dir, err := expandHome(dir)
	if err != nil {
		st.errorf(attr.Expr.Range().Ptr(), "Invalid plugin cache folder", "%s.", err)
		return "", false
	}

	if !filepath.IsAbs(dir) {
		dir = filepath.Join(filepath.Dir(attr.Range.Filename), filepath.FromSlash(dir))
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}

	return dir, true
}

// expandHome replaces a leading ~ in path with the home folder, as a shell
// and OpenTofu's CLI configuration do, and returns other paths as they are.
// ~user would be another user's home folder in a shell, which a path relative
// to the file must not silently stand in for, so it is an error.
func expandHome(path string) (string, error) {
	rest, ok := strings.CutPrefix(path, "~")
	if !ok {
		return path, nil
	}
	if rest != "" && !strings.HasPrefix(rest, "/") && !strings.HasPrefix(rest, string(filepath.Separator)) {
		return "", fmt.Errorf("%q starts with ~, which stands for your home folder only when it is followed by a slash or nothing else", path)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("%q starts with ~, but the home folder is not known: %w", path, err)
	}

	return filepath.Join(home, filepath.FromSlash(rest)), nil
}

// platformPattern matches the platforms that OpenTofu and Terraform accept
// in "providers lock -platform", such as linux_amd64.
var platformPattern = regexp.MustCompile(`^[a-z0-9]+_[a-z0-9]+$`)

func (st *state) loadData(blocks []*hcl.Block) {
	seen := map[string]hcl.Range{}
	for _, block := range blocks {
		typ, name := block.Labels[0], block.Labels[1]
		if typ != "json" {
			st.errorf(block.LabelRanges[0].Ptr(), "Unsupported data source type",
				"The data source type %q is not supported. The supported types are: json.", typ)
			continue
		}

		key := typ + "." + name
		if prev, ok := seen[key]; ok {
			st.errorf(block.LabelRanges[1].Ptr(), "Duplicate data source",
				"A %s data source named %q was already declared at %s.", typ, name, prev)
			continue
		}
		if !st.declareName("data source", block, 1, map[string]hcl.Range{}) {
			continue
		}
		seen[key] = block.DefRange

		content, diags := block.Body.Content(dataSchema)
		st.diags = append(st.diags, diags...)
		if diags.HasErrors() {
			continue
		}

		attr := content.Attributes["path"]
		path, diags := evalString(attr, st.globalContext(nil), noRefScope)
		st.diags = append(st.diags, diags...)
		if diags.HasErrors() {
			continue
		}

		// Paths are relative to the file that declares them, like module
		// sources in OpenTofu, so that a configuration can be loaded from
		// any working directory.
		written := path
		path, ok := st.relativePath(path, attr, "A data source path")
		if !ok {
			continue
		}

		val, err := readJSON(path)
		if err != nil {
			st.errorf(attr.Expr.Range().Ptr(), "Failed to read data source", "Could not read %s: %s.", path, err)
			continue
		}
		if at, found := findNUL(val); found {
			if at == "" {
				at = "its top level"
			}
			st.errorf(attr.Expr.Range().Ptr(), "Invalid character in data source",
				"The JSON file %s contains a NUL character at %s. OpenCurdle uses NUL characters to stand for secrets and outputs of other stacks, so data cannot contain them.",
				written, at)
			continue
		}

		if st.data[typ] == nil {
			st.data[typ] = map[string]cty.Value{}
		}
		st.data[typ][name] = val
	}
}

// relativePath resolves a path that generation reads or writes against the
// folder of the file that sets it. An absolute path is an error, and so is a
// path that leaves the repository that holds the configuration, because the
// generated files would then depend on where, and next to what, the
// repository is checked out. Outside a repository there is no such bound,
// so that a configuration that is valid in a checkout stays valid in a copy
// without the .git folder, such as an export or a build context.
func (st *state) relativePath(path string, attr *hcl.Attribute, what string) (string, bool) {
	rng := attr.Expr.Range()
	if filepath.IsAbs(path) || strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\`) || filepath.VolumeName(path) != "" {
		st.errorf(&rng, "Absolute path",
			"%s must be relative to the file that sets it, so that generating gives the same result on every machine. %q is absolute.",
			what, path)
		return "", false
	}

	resolved := filepath.Join(filepath.Dir(attr.Range.Filename), filepath.FromSlash(path))
	if st.repoDir == "" {
		return resolved, true
	}
	abs, err := filepath.Abs(resolved)
	if err != nil {
		return resolved, true
	}
	if rel, err := filepath.Rel(st.repoDir, abs); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		st.errorf(&rng, "Path outside the repository",
			"%s must stay inside the repository that holds the configuration, %s, so that generating gives the same result in every checkout. %q leads out of it.",
			what, st.repoDir, path)
		return "", false
	}

	return resolved, true
}

func readJSON(path string) (cty.Value, error) {
	buf, err := os.ReadFile(path)
	if err != nil {
		return cty.NilVal, err
	}

	ty, err := ctyjson.ImpliedType(buf)
	if err != nil {
		return cty.NilVal, err
	}

	return ctyjson.Unmarshal(buf, ty)
}

// findNUL returns the path of the first string or object key in val that
// contains a NUL character.
func findNUL(val cty.Value) (string, bool) {
	var found cty.Path
	_ = cty.Walk(val, func(path cty.Path, v cty.Value) (bool, error) {
		if found != nil {
			return false, nil
		}
		if len(path) > 0 {
			var key string
			switch step := path[len(path)-1].(type) {
			case cty.GetAttrStep:
				key = step.Name
			case cty.IndexStep:
				if step.Key.Type() == cty.String {
					key = step.Key.AsString()
				}
			}
			if strings.Contains(key, "\x00") {
				found = path.Copy()
				return false, nil
			}
		}
		if v.Type() == cty.String && v.IsKnown() && !v.IsNull() && strings.Contains(v.AsString(), "\x00") {
			found = path.Copy()
			return false, nil
		}
		return true, nil
	})

	return formatPath(found), found != nil
}

func (st *state) loadLocals(blocks []*hcl.Block) {
	attrs := map[string]*hcl.Attribute{}
	var names []string
	for _, block := range blocks {
		blockAttrs, diags := block.Body.JustAttributes()
		st.diags = append(st.diags, diags...)

		// Attributes are visited in source order so that diagnostics and
		// evaluation order do not depend on map iteration.
		sorted := sortedAttributes(blockAttrs)
		for _, attr := range sorted {
			if prev, ok := attrs[attr.Name]; ok {
				st.errorf(attr.NameRange.Ptr(), "Duplicate local value",
					"A local value named %q was already defined at %s.", attr.Name, prev.NameRange)
				continue
			}
			attrs[attr.Name] = attr
			names = append(names, attr.Name)
		}
	}

	edges := map[string][]string{}
	for _, name := range names {
		for _, traversal := range attrs[name].Expr.Variables() {
			if traversal.RootName() != "local" {
				continue
			}
			// Local values are evaluated in the order they refer to each
			// other, so local as a whole would only hold the ones evaluated
			// before.
			var ref string
			ok := len(traversal) >= 2
			if ok {
				ref, ok = traversalStepName(traversal[1])
			}
			if !ok {
				st.errorf(traversal.SourceRange().Ptr(), "Reference to all local values",
					"A local value can only refer to other local values by name, such as local.name, because local values are evaluated in the order in which they refer to each other.")
				continue
			}
			if attrs[ref] == nil {
				st.errorf(traversal.SourceRange().Ptr(), "Reference to undeclared local value",
					"No local value named %q has been declared.", ref)
				continue
			}
			edges[name] = append(edges[name], ref)
		}
	}
	if st.diags.HasErrors() {
		return
	}

	order, cycle := topoSort(names, edges)
	if cycle != nil {
		st.errorf(attrs[cycle[0]].NameRange.Ptr(), "Cycle in local values",
			"Local values cannot depend on themselves: %s.", strings.Join(cycle, " → "))
		return
	}

	// A local value that fails does not stop the others, so that every
	// independent mistake is reported at once. Those that refer to a failed
	// one are skipped, since their errors would only repeat it.
	failed := map[string]bool{}
	for _, name := range order {
		if slices.ContainsFunc(edges[name], func(ref string) bool { return failed[ref] }) {
			failed[name] = true
			continue
		}
		val, diags := evalExpr(attrs[name].Expr, st.globalContext(nil), localScope, cty.DynamicPseudoType)
		st.diags = append(st.diags, diags...)
		if diags.HasErrors() {
			failed[name] = true
			continue
		}
		st.locals[name] = val
	}
}

func (st *state) loadEnvs(blocks []*hcl.Block) {
	seen := map[string]hcl.Range{}
	for _, block := range blocks {
		if !st.declareName("env", block, 0, seen) {
			continue
		}

		content, remain, diags := block.Body.PartialContent(envSchema)
		st.diags = append(st.diags, diags...)

		env := &Env{ID: block.Labels[0], Name: block.Labels[0], DeclRange: block.DefRange}
		ctx := st.globalContext(nil)
		if attr := content.Attributes["name"]; attr != nil {
			name, diags := evalString(attr, ctx, globalScope)
			st.diags = append(st.diags, diags...)
			env.Name = name
		}
		if attr := content.Attributes["description"]; attr != nil {
			description, diags := evalString(attr, ctx, globalScope)
			st.diags = append(st.diags, diags...)
			env.Description = description
		}

		st.envOrder = append(st.envOrder, env.ID)
		st.envs[env.ID] = &envDecl{env: env, body: expandVariables(remain)}
	}
}

// loadEnvOrder evaluates the after arguments, which reference other envs and
// therefore need every env to be declared first.
func (st *state) loadEnvOrder(blocks []*hcl.Block) {
	ctx := st.globalContext(map[string]cty.Value{"envs": st.envsValue(nil)})
	afterRanges := map[string]hcl.Range{}
	for _, block := range blocks {
		decl := st.envs[block.Labels[0]]
		if decl == nil || decl.env.DeclRange != block.DefRange {
			continue
		}

		content, _, _ := block.Body.PartialContent(envSchema)
		attr := content.Attributes["after"]
		if attr == nil {
			continue
		}
		afterRanges[decl.env.ID] = attr.Range

		after, diags := evalRefs(attr, ctx, envRefScope, refEnv)
		st.diags = append(st.diags, diags...)
		if diags.HasErrors() || !st.checkDeclaredEnvs(attr, after) {
			continue
		}
		if slices.Contains(after, decl.env.ID) {
			st.errorf(attr.Expr.Range().Ptr(), "Env ordered after itself",
				"The env %q cannot list itself in after.", decl.env.ID)
			continue
		}
		decl.env.After = after
		decl.env.AfterRange = attr.Range
	}
	if st.diags.HasErrors() {
		return
	}

	edges := map[string][]string{}
	for _, id := range st.envOrder {
		edges[id] = st.envs[id].env.After
	}
	if _, cycle := topoSort(st.envOrder, edges); cycle != nil {
		rng := afterRanges[cycle[0]]
		st.errorf(&rng, "Cycle in env order",
			"Envs cannot be ordered after themselves: %s.", strings.Join(cycle, " → "))
	}
}

// checkDeclaredEnvs verifies that every env ID a reference produced belongs to
// a declared env. classifyRef only accepts the env objects of the envs
// namespace, so this guards against that namespace and the declarations
// disagreeing.
func (st *state) checkDeclaredEnvs(attr *hcl.Attribute, ids []string) bool {
	for _, id := range ids {
		if st.envs[id] == nil {
			st.errorf(attr.Expr.Range().Ptr(), "Reference to undeclared env", "No env named %q has been declared.", id)
			return false
		}
	}

	return true
}

func (st *state) loadRequiredProviders(blocks []*hcl.Block) {
	seen := map[string]hcl.Range{}
	for _, block := range blocks {
		if !st.declareName("required provider", block, 0, seen) {
			continue
		}

		content, diags := block.Body.Content(requiredProviderSchema)
		st.diags = append(st.diags, diags...)
		if diags.HasErrors() {
			continue
		}

		ctx := st.globalContext(nil)
		req := &RequiredProvider{ID: block.Labels[0], Name: block.Labels[0], DeclRange: block.DefRange}
		if attr := content.Attributes["name"]; attr != nil {
			name, diags := evalString(attr, ctx, globalScope)
			st.diags = append(st.diags, diags...)
			if diags.HasErrors() {
				continue
			}
			if !hclsyntax.ValidIdentifier(name) {
				st.errorf(attr.Expr.Range().Ptr(), "Invalid provider name",
					"%q is not a valid local name for a provider.", name)
				continue
			}
			req.Name = name
		}
		var diags2 hcl.Diagnostics
		req.Source, diags2 = evalString(content.Attributes["source"], ctx, globalScope)
		st.diags = append(st.diags, diags2...)
		req.Version, diags2 = evalString(content.Attributes["version"], ctx, globalScope)
		st.diags = append(st.diags, diags2...)

		st.requirementOrder = append(st.requirementOrder, req.ID)
		st.requirements[req.ID] = req
	}
}

func (st *state) loadProviders(blocks []*hcl.Block) {
	seenDefaults := map[string]hcl.Range{}
	seenAliases := map[string]map[string]hcl.Range{}
	for _, block := range blocks {
		if !st.declareName("provider", block, 0, map[string]hcl.Range{}) {
			continue
		}
		name := block.Labels[0]

		body, alias, ok := st.splitProviderBody(block)
		if !ok {
			continue
		}

		if alias == "" {
			if prev, dup := seenDefaults[name]; dup {
				st.errorf(block.LabelRanges[0].Ptr(), "Duplicate provider",
					"A default configuration of provider %q was already declared at %s. Give one of them an alias.", name, prev)
				continue
			}
			seenDefaults[name] = block.DefRange
		} else {
			if seenAliases[name] == nil {
				seenAliases[name] = map[string]hcl.Range{}
			}
			if prev, dup := seenAliases[name][alias]; dup {
				st.errorf(block.DefRange.Ptr(), "Duplicate provider alias",
					"Provider %q already has an alias named %q, declared at %s.", name, alias, prev)
				continue
			}
			seenAliases[name][alias] = block.DefRange
		}

		decl := st.providers[name]
		if decl == nil {
			decl = &providerDecl{provider: &Provider{Name: name, DeclRange: block.DefRange}, aliases: map[string]hcl.Body{}}
			st.providerOrder = append(st.providerOrder, name)
			st.providers[name] = decl
		}
		if alias == "" {
			decl.body = body
		} else {
			decl.aliases[alias] = body
			decl.provider.Aliases = append(decl.provider.Aliases, alias)
		}
	}
}

// splitProviderBody separates a provider block's alias from its
// configuration, which is everything else in the block.
func (st *state) splitProviderBody(block *hcl.Block) (hcl.Body, string, bool) {
	body, ok := block.Body.(*hclsyntax.Body)
	if !ok {
		st.errorf(block.DefRange.Ptr(), "Unsupported provider block",
			"Provider blocks must be written in the native HCL syntax.")
		return nil, "", false
	}

	valid := true
	for _, name := range []string{"version", "for_each", "count", "depends_on", "source"} {
		attr := body.Attributes[name]
		if attr == nil {
			continue
		}
		valid = false
		switch name {
		case "version", "source":
			st.errorf(attr.NameRange.Ptr(), "Unsupported argument",
				"A provider block only configures the provider. Set its %s in a required_provider block.", name)
		default:
			st.errorf(attr.NameRange.Ptr(), "Unsupported argument",
				"OpenCurdle does not support %s in provider blocks.", name)
		}
	}
	if !valid {
		return nil, "", false
	}

	alias := ""
	if attr := body.Attributes["alias"]; attr != nil {
		val, diags := evalString(attr.AsHCLAttribute(), nil, noRefScope.with("a provider alias"))
		st.diags = append(st.diags, diags...)
		if diags.HasErrors() {
			return nil, "", false
		}
		switch {
		case !hclsyntax.ValidIdentifier(val):
			st.errorf(attr.Expr.Range().Ptr(), "Invalid provider alias name",
				"%q is not a valid alias. Names must start with a letter or an underscore and contain only letters, digits, underscores and dashes.", val)
			return nil, "", false
		case reservedAliasNames[val]:
			st.errorf(attr.Expr.Range().Ptr(), "Reserved alias name",
				"A provider alias cannot be named %q, because provider.%s.%s is one of the provider's own attributes.", val, block.Labels[0], val)
			return nil, "", false
		}
		alias = val
	}

	// The configuration is a copy of the body without the alias, so that it
	// can be evaluated and rendered as it is.
	config := *body
	config.Attributes = hclsyntax.Attributes{}
	for name, attr := range body.Attributes {
		if name != "alias" {
			config.Attributes[name] = attr
		}
	}

	return &config, alias, true
}

func (st *state) loadSecretSources(blocks []*hcl.Block) {
	seen := map[string]hcl.Range{}
	for _, block := range blocks {
		if !st.declareName("secret source", block, 0, seen) {
			continue
		}

		content, diags := block.Body.Content(secretSourceSchema)
		st.diags = append(st.diags, diags...)
		if diags.HasErrors() {
			continue
		}

		attr := content.Attributes["command"]
		command, diags := evalStrings(attr, st.globalContext(nil), globalScope)
		st.diags = append(st.diags, diags...)
		if diags.HasErrors() {
			continue
		}
		if len(command) == 0 {
			st.errorf(attr.Expr.Range().Ptr(), "Invalid value", "The command must not be empty.")
			continue
		}
		// Without this, an empty program would only fail when a run reads
		// the secret, after validate said the configuration is fine.
		if command[0] == "" {
			st.errorf(attr.Expr.Range().Ptr(), "Invalid value",
				"The first element of the command, the program to run, must not be empty. Name a program on the PATH, such as \"pass\", or a path to one.")
			continue
		}
		program, err := commandPath(command[0], attr.Range.Filename)
		if err != nil {
			st.errorf(attr.Expr.Range().Ptr(), "Invalid value", "The command %s.", err)
			continue
		}
		command[0] = program

		source := &SecretSource{Name: block.Labels[0], Command: command, DeclRange: block.DefRange}
		st.secretSourceOrder = append(st.secretSourceOrder, source.Name)
		st.secretSources[source.Name] = &secretSourceDecl{source: source}
	}
}

// commandPath resolves a command with a path, such as ./get-secret.sh,
// against the folder of the file that declares it, like local app sources.
// Run as written, it would be relative to the working directory, which
// changes with --dir and with running from a subfolder. A leading ~ stands
// for the home folder, as in plugin_cache_dir: the command runs without a
// shell, so it would otherwise become a folder named ~ next to the file. A
// bare name is left for a PATH lookup.
func commandPath(command, filename string) (string, error) {
	command, err := expandHome(command)
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(command) || !strings.ContainsAny(command, "/"+string(filepath.Separator)) {
		return command, nil
	}
	path := filepath.Join(filepath.Dir(filename), filepath.FromSlash(command))
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}

	return path, nil
}

func (st *state) loadSecrets(blocks []*hcl.Block) {
	seen := map[string]hcl.Range{}
	for _, block := range blocks {
		if !st.declareName("secret", block, 0, seen) {
			continue
		}
		// A secret used in provider configuration becomes a variable of the
		// same name, so it is subject to the same restrictions.
		if name := block.Labels[0]; reservedVariableNames[name] {
			st.errorf(block.LabelRanges[0].Ptr(), "Reserved secret name",
				"A secret cannot be named %q, because OpenTofu does not allow a variable with that name.", name)
			continue
		}

		content, diags := block.Body.Content(secretSchema)
		st.diags = append(st.diags, diags...)
		if diags.HasErrors() {
			continue
		}

		decl := &secretDecl{
			name:   block.Labels[0],
			source: content.Attributes["source"],
			key:    content.Attributes["key"],
		}
		st.validateSecret(decl)
		st.secrets[decl.name] = decl
	}
}

// validateSecret checks a secret once, whether or not any stack uses it, so
// that a mistake surfaces when it is written rather than when a provider first
// references the secret. Secrets are evaluated per instance, so only the
// arguments that do not depend on the instance can be evaluated here; the
// others are checked for references that are not allowed.
func (st *state) validateSecret(decl *secretDecl) {
	ctx := st.globalContext(map[string]cty.Value{"secret_source": st.secretSourcesValue()})
	static := func(attr *hcl.Attribute) bool {
		for _, traversal := range attr.Expr.Variables() {
			switch traversal.RootName() {
			case "local", "data", "secret_source":
			default:
				return false
			}
		}
		return true
	}

	if static(decl.source) {
		source, diags := evalRef(decl.source, ctx, secretScope, refSecretSource)
		st.diags = append(st.diags, diags...)
		if !diags.HasErrors() && st.secretSources[source] == nil {
			st.errorf(decl.source.Expr.Range().Ptr(), "Reference to undeclared secret source",
				"No secret source named %q has been declared.", source)
		}
	} else {
		st.diags = append(st.diags, secretScope.check(decl.source.Expr)...)
	}

	if static(decl.key) {
		_, diags := evalString(decl.key, ctx, secretScope)
		st.diags = append(st.diags, diags...)
	} else {
		st.diags = append(st.diags, secretScope.check(decl.key.Expr)...)
	}
}

func (st *state) loadDefaults(blocks []*hcl.Block) {
	for i, block := range blocks {
		if i > 0 {
			st.errorf(block.DefRange.Ptr(), "Duplicate defaults block",
				"Only one defaults block is allowed. Another one was already defined at %s.", blocks[0].DefRange)
			continue
		}
		st.defaults = expandVariables(block.Body)
	}
}

func (st *state) loadStacks(blocks []*hcl.Block) {
	ctx := st.globalContext(map[string]cty.Value{"envs": st.envsValue(nil)})
	seen := map[string]hcl.Range{}
	for _, block := range blocks {
		if !st.declareName("stack", block, 0, seen) {
			continue
		}

		content, remain, diags := block.Body.PartialContent(stackSchema)
		st.diags = append(st.diags, diags...)
		if diags.HasErrors() {
			continue
		}

		stack := &stackDecl{
			name:      block.Labels[0],
			body:      expandVariables(remain),
			overrides: map[string]hcl.Body{},
			declRange: block.DefRange,
		}

		envsAttr := content.Attributes["envs"]
		envs, diags := evalRefs(envsAttr, ctx, stackHeaderScope, refEnv)
		st.diags = append(st.diags, diags...)
		if diags.HasErrors() {
			continue
		}
		if len(envs) == 0 {
			st.errorf(envsAttr.Expr.Range().Ptr(), "Invalid value", "A stack must be deployed to at least one env.")
			continue
		}
		if !st.checkDeclaredEnvs(envsAttr, envs) {
			continue
		}
		stack.envs = envs

		overrideRanges := map[string]hcl.Range{}
		for _, override := range content.Blocks {
			env := override.Labels[0]
			rng := override.LabelRanges[0]
			switch {
			case st.envs[env] == nil:
				st.errorf(&rng, "Override for undeclared env", "No env named %q has been declared.", env)
			case !slices.Contains(envs, env):
				st.errorf(&rng, "Override for env not in envs",
					"The stack %q is not deployed to the env %q, so the override would never apply. Add envs.%s to envs or remove the override.",
					stack.name, env, env)
			case overrideRanges[env] != (hcl.Range{}):
				st.errorf(&rng, "Duplicate override",
					"An override for the env %q was already defined at %s.", env, overrideRanges[env])
			default:
				overrideRanges[env] = override.DefRange
				stack.overrides[env] = expandVariables(override.Body)
			}
		}

		st.stackOrder = append(st.stackOrder, stack.name)
		st.stacks[stack.name] = stack
	}
}

// validateLayers checks the structure of every layer once, before the layers
// are merged per instance, so that a mistake in a shared layer such as
// defaults is reported once rather than once for every instance it affects.
func (st *state) validateLayers() {
	var layers []hcl.Body
	if st.defaults != nil {
		layers = append(layers, st.defaults)
	}
	for _, id := range st.envOrder {
		layers = append(layers, st.envs[id].body)
	}
	for _, name := range st.stackOrder {
		stack := st.stacks[name]
		layers = append(layers, stack.body)
		for _, env := range stack.envs {
			if override := stack.overrides[env]; override != nil {
				layers = append(layers, override)
			}
		}
	}

	for _, layer := range layers {
		content, diags := layer.Content(relaxSchema(layerSchema))
		st.diags = append(st.diags, diags...)
		st.diags = append(st.diags, checkDuplicateBlocks(content.Blocks)...)

		for _, block := range content.Blocks {
			switch block.Type {
			case "params", "labels", "environment":
				_, diags := block.Body.JustAttributes()
				st.diags = append(st.diags, diags...)
			case "variable":
				st.validateVariableBlock(block)
			case "backend":
				st.diags = append(st.diags, checkLabels(block.Labels, block.LabelRanges[0])...)
			case "app":
				appContent, _, diags := block.Body.PartialContent(relaxSchema(appSchema))
				st.diags = append(st.diags, diags...)
				st.diags = append(st.diags, checkDuplicateBlocks(appContent.Blocks)...)
				_, diags = appArguments(block.Body)
				st.diags = append(st.diags, diags...)
				for _, nested := range appContent.Blocks {
					_, diags := nested.Body.JustAttributes()
					st.diags = append(st.diags, diags...)
				}
			}
		}
	}
}

// validateVariableBlock checks a variable block's name and type once, since
// neither depends on the instance. The attributes of variables blocks are
// checked here too, as the variable blocks they stand for (see
// expandVariables).
func (st *state) validateVariableBlock(block *hcl.Block) {
	name := block.Labels[0]
	rng := block.LabelRanges[0]
	switch {
	case !hclsyntax.ValidIdentifier(name):
		st.errorf(&rng, "Invalid variable name",
			"%q is not a valid variable name. Names must start with a letter or an underscore and contain only letters, digits, underscores and dashes.", name)
	case reservedVariableNames[name]:
		st.errorf(&rng, "Reserved variable name",
			"OpenTofu does not allow a variable named %q, because it is a meta-argument of module blocks.", name)
	}

	content, diags := block.Body.Content(relaxSchema(variableSchema))
	st.diags = append(st.diags, diags...)
	if attr := content.Attributes["type"]; attr != nil {
		_, defaults, diags := typeexpr.TypeConstraintWithDefaults(attr.Expr)
		st.diags = append(st.diags, diags...)
		st.diags = append(st.diags, checkDefaults(defaults, attr.Expr)...)
	}
}

// envsValue builds the envs namespace. When stacks is nil, the env objects
// have no stacks attribute; that is the case while the stacks themselves are
// still being declared.
func (st *state) envsValue(stacks map[string]map[string]cty.Value) cty.Value {
	envs := map[string]cty.Value{}
	for _, id := range st.envOrder {
		envs[id] = st.envValue(id, stacks)
	}

	return cty.ObjectVal(envs)
}

func (st *state) envValue(id string, stacks map[string]map[string]cty.Value) cty.Value {
	env := st.envs[id].env
	attrs := map[string]cty.Value{
		"id":          cty.StringVal(env.ID),
		"name":        cty.StringVal(env.Name),
		"description": cty.StringVal(env.Description),
	}
	if stacks != nil {
		attrs["stacks"] = cty.ObjectVal(stacks[id])
	}

	return cty.ObjectVal(attrs)
}

func (st *state) providersValue() cty.Value {
	providers := map[string]cty.Value{}
	for _, name := range st.providerOrder {
		decl := st.providers[name]
		attrs := map[string]cty.Value{
			"name":  cty.StringVal(name),
			"alias": cty.NullVal(cty.String),
		}
		for _, alias := range decl.provider.Aliases {
			attrs[alias] = cty.ObjectVal(map[string]cty.Value{
				"name":  cty.StringVal(name),
				"alias": cty.StringVal(alias),
			})
		}
		providers[name] = cty.ObjectVal(attrs)
	}

	return cty.ObjectVal(providers)
}

func (st *state) requiredProvidersValue() cty.Value {
	requirements := map[string]cty.Value{}
	for _, name := range st.requirementOrder {
		req := st.requirements[name]
		requirements[name] = cty.ObjectVal(map[string]cty.Value{
			"id":      cty.StringVal(req.ID),
			"name":    cty.StringVal(req.Name),
			"source":  cty.StringVal(req.Source),
			"version": cty.StringVal(req.Version),
		})
	}

	return cty.ObjectVal(requirements)
}

func (st *state) secretSourcesValue() cty.Value {
	sources := map[string]cty.Value{}
	for _, name := range st.secretSourceOrder {
		source := st.secretSources[name].source
		command := make([]cty.Value, len(source.Command))
		for i, arg := range source.Command {
			command[i] = cty.StringVal(arg)
		}
		sources[name] = cty.ObjectVal(map[string]cty.Value{
			"name":    cty.StringVal(source.Name),
			"command": cty.TupleVal(command),
		})
	}

	return cty.ObjectVal(sources)
}

// secretsValue builds the secret namespace. Every secret is a placeholder
// string marked with its name, so that the generated files never contain
// secret values and the secrets an instance uses can be found from the marks.
func (st *state) secretsValue() cty.Value {
	secrets := map[string]cty.Value{}
	for name := range st.secrets {
		secrets[name] = cty.StringVal(SecretPlaceholder(name)).Mark(SecretRef{Name: name})
	}

	return cty.ObjectVal(secrets)
}

func stackRefValue(env, name string) cty.Value {
	return cty.ObjectVal(map[string]cty.Value{
		"id":   cty.StringVal(env + "/" + name),
		"name": cty.StringVal(name),
		"env":  cty.StringVal(env),
	})
}

// traversalStepName returns the name a traversal step selects, accepting both
// attribute access (local.a) and index access with a string key (local["a"]),
// which address the same value.
func traversalStepName(step hcl.Traverser) (string, bool) {
	switch s := step.(type) {
	case hcl.TraverseAttr:
		return s.Name, true
	case hcl.TraverseIndex:
		if s.Key.Type() == cty.String && s.Key.IsKnown() && !s.Key.IsNull() && !s.Key.IsMarked() {
			return s.Key.AsString(), true
		}
	}

	return "", false
}

func sortedAttributes(attrs hcl.Attributes) []*hcl.Attribute {
	sorted := make([]*hcl.Attribute, 0, len(attrs))
	for _, attr := range attrs {
		sorted = append(sorted, attr)
	}
	slices.SortFunc(sorted, func(a, b *hcl.Attribute) int {
		if c := strings.Compare(a.Range.Filename, b.Range.Filename); c != 0 {
			return c
		}
		return a.Range.Start.Byte - b.Range.Start.Byte
	})

	return sorted
}

// topoSort orders nodes so that every node comes after the nodes it has edges
// to. When the edges contain a cycle, it returns the cycle instead, starting
// and ending with the same node.
func topoSort(nodes []string, edges map[string][]string) ([]string, []string) {
	const (
		unvisited = iota
		visiting
		done
	)

	marks := map[string]int{}
	var order, stack, cycle []string

	var visit func(node string) bool
	visit = func(node string) bool {
		switch marks[node] {
		case done:
			return true
		case visiting:
			start := slices.Index(stack, node)
			cycle = append(slices.Clone(stack[start:]), node)
			return false
		}

		marks[node] = visiting
		stack = append(stack, node)
		for _, next := range edges[node] {
			if !visit(next) {
				return false
			}
		}
		stack = stack[:len(stack)-1]
		marks[node] = done
		order = append(order, node)

		return true
	}

	for _, node := range nodes {
		if !visit(node) {
			return nil, cycle
		}
	}

	return order, nil
}
