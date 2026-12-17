package config

import (
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/typeexpr"
	"github.com/zclconf/go-cty/cty"
)

// Config is a fully evaluated configuration.
type Config struct {
	// StacksDir is the absolute path of the folder that stack instances are
	// generated in.
	StacksDir string

	Tool              Tool
	Envs              []*Env
	RequiredProviders []*RequiredProvider
	Providers         []*Provider
	SecretSources     []*SecretSource

	// Instances holds one entry per stack and env combination, ordered by
	// stack declaration and then by the order of the stack's envs.
	Instances []*Instance

	// console holds the evaluation contexts that Console evaluates
	// expressions in.
	console consoleContext
}

// The tools that can run the stacks. The generated files work with both.
const (
	ToolOpenTofu  = "opentofu"
	ToolTerraform = "terraform"
)

// Tool holds the settings of the opentofu or terraform block, which chooses
// the tool that runs the stacks.
type Tool struct {
	// Name is ToolOpenTofu or ToolTerraform, the type of the block.
	Name string

	// Version is the version constraint, or empty when none was given.
	Version string

	// PluginCacheDir is the absolute path of the provider plugin cache that
	// OpenTofu runs with, or empty when the cache is turned off.
	PluginCacheDir string

	// LockPlatforms lists the platforms, such as linux_amd64, that
	// "curdle providers lock" records provider checksums for.
	LockPlatforms []string
}

// Env is a deployment target that stacks are instantiated in.
type Env struct {
	ID          string
	Name        string
	Description string

	// After lists the IDs of the envs whose stacks must be applied before the
	// stacks of this env.
	After []string

	// AfterRange is the range of the after argument, or empty without one.
	AfterRange hcl.Range

	DeclRange hcl.Range
}

// RequiredProvider is a provider that stack instances can require, as in
// OpenTofu's required_providers: its local name, source and version.
type RequiredProvider struct {
	// ID is the block's label. Name is the local name in OpenTofu, which
	// differs from the ID when several required providers stand for
	// different versions of one provider.
	ID      string
	Name    string
	Source  string
	Version string

	DeclRange hcl.Range
}

// Provider holds the configurations of a provider that stacks can use. Its
// source and version come from the required provider with the same local name
// that each stack lists.
type Provider struct {
	Name string

	// Aliases lists the provider's alias blocks in declaration order.
	Aliases []string

	// DeclRange is the range of the provider's first block.
	DeclRange hcl.Range
}

// SecretSource describes how secret values are read when OpenTofu runs.
type SecretSource struct {
	Name string

	// Command is the command to run. The runner substitutes the secret's key
	// for the "$KEY" placeholder. A command with a path is absolute, resolved
	// against the file that declares the source; a bare name is looked up
	// in PATH.
	Command []string

	DeclRange hcl.Range
}

// Instance is a stack instantiated in one env, with every layer merged and
// every expression evaluated.
type Instance struct {
	// ID is "<env>/<name>".
	ID   string
	Env  string
	Name string

	// Dir is the folder the instance's OpenTofu files are generated in,
	// relative to the stacks folder.
	Dir string

	// Needs lists the IDs of the instances this instance explicitly depends
	// on.
	Needs []string

	// NeedsRange is the range of the needs argument, in whichever layer set
	// it, or empty without one.
	NeedsRange hcl.Range

	// Dependencies lists the instances this instance depends on, through
	// needs or the after argument of its env, sorted by ID. An instance
	// listed in both appears once, as a needs dependency.
	Dependencies []Dependency

	// Reads lists the instances whose outputs this instance reads, sorted by
	// ID. Each of them is also in Needs.
	Reads []OutputRead

	Providers []*InstanceProvider

	// RequiredProviders lists the required providers of the instance, sorted
	// by their local name: those it lists in required_providers, and the one
	// named like each of its other provider configurations.
	RequiredProviders []*RequiredProvider

	// Environment holds the environment variables that OpenTofu runs with.
	// Strings that come from secrets contain secret placeholders and carry a
	// SecretRef mark, as in provider configuration.
	Environment map[string]cty.Value

	Parallelism           bool
	IncludeWithDependents bool

	Params map[string]cty.Value
	Labels map[string]string

	// Variables holds the root module variables of the instance, from both
	// variables blocks and variable blocks.
	Variables map[string]*Variable

	// Backend is nil when no layer configures a backend.
	Backend *Backend

	// App is nil when the stack has no app.
	App *App

	// Secrets lists the secrets the instance's providers use, sorted by name.
	Secrets []*InstanceSecret

	// Settings lists every argument that the instance's layers set, with
	// where it is set and what it replaced: the top-level arguments in the
	// order of the layer schema, then the arguments of each block.
	Settings []*Setting

	DeclRange hcl.Range
}

// Variable is a root module variable of an instance.
type Variable struct {
	Value cty.Value

	// Type is the declared type, or cty.NilType when the type is to be
	// inferred from Value.
	Type cty.Type

	// Defaults holds the defaults of optional object attributes in Type,
	// such as 8080 in optional(number, 8080). It is nil without any.
	// Value already has them applied.
	Defaults *typeexpr.Defaults

	Description string
	Sensitive   bool

	// NotNullable is set by nullable = false. It is the negation of
	// OpenTofu's nullable, so that the zero value keeps OpenTofu's default.
	NotNullable bool
}

// InstanceProvider is a provider's configuration for one instance. Strings
// that come from secrets contain secret placeholders (see SecretPlaceholder)
// and carry a SecretRef mark.
type InstanceProvider struct {
	Name string

	// Alias is empty for the provider's default configuration.
	Alias string

	Config *Body
}

// Address returns the provider configuration's address in OpenTofu, such as
// "aws" or "aws.us_east_1".
func (p *InstanceProvider) Address() string {
	if p.Alias == "" {
		return p.Name
	}

	return p.Name + "." + p.Alias
}

// Backend is the state backend of an instance.
type Backend struct {
	Type   string
	Config *Body
}

// App is the module an instance instantiates.
type App struct {
	// Source is an absolute path for local sources, and the source as written
	// otherwise.
	Source string

	// Local reports whether Source is a local path.
	Local bool

	Version string

	// Arguments holds the arguments passed to the app module.
	Arguments map[string]cty.Value

	// Providers maps provider configuration addresses in the app module, such
	// as "aws" or "aws.src", to addresses in the stack, such as
	// "aws.us_east_1". It is nil when the app inherits OpenTofu's default
	// provider configurations.
	Providers map[string]string

	// Outputs maps the names of app outputs to re-export to how the stack
	// declares them.
	Outputs map[string]AppOutput
}

// AppOutput is an app output that the stack re-exports as a root module
// output.
type AppOutput struct {
	Description string

	// Sensitive marks the root output as sensitive, which OpenTofu requires
	// when the app's output is.
	Sensitive bool
}

// InstanceSecret is a secret resolved for one instance.
type InstanceSecret struct {
	Name   string
	Source string
	Key    string
}

// SecretRef marks values that come from a secret. A secret's value is not
// known at generation time; expressions see a placeholder string instead (see
// SecretPlaceholder), so that secrets are never written to generated files.
type SecretRef struct {
	Name string
}

// OutputRef marks values that come from an output of another stack instance,
// which OpenTofu reads from that instance's state when it runs. Expressions
// see a placeholder string instead (see OutputPlaceholder).
type OutputRef struct {
	// Instance is the ID of the instance whose output is read.
	Instance string

	// Path selects the output, and possibly part of it, written as in
	// OpenTofu after "outputs": ".zone" or `.subnets["europe-west1"].id`.
	Path string
}

// OutputRead records that an instance reads outputs of another instance.
type OutputRead struct {
	Instance string

	// Range is where the first of the outputs is referenced.
	Range hcl.Range
}

// Placeholders are delimited by NUL bytes, which have no use in
// configuration values, so a placeholder is not confused with text a user
// wrote.
const (
	placeholderPrefix = "\x00curdle-"
	placeholderSuffix = "\x00"
	secretKind        = "secret:"
	outputKind        = "output:"

	// outputSeparator separates an output placeholder's instance from its
	// path.
	outputSeparator = "\x01"
)

// SecretPlaceholder returns the string that stands in for the value of the
// named secret during evaluation. Placeholders survive string interpolation,
// so "Bearer ${secret.token}" keeps its structure and the renderer can turn it
// into a reference that OpenTofu resolves when it runs.
func SecretPlaceholder(name string) string {
	return placeholderPrefix + secretKind + name + placeholderSuffix
}

// OutputPlaceholder returns the string that stands in for an output of
// another stack instance during evaluation, like SecretPlaceholder does for
// secrets.
func OutputPlaceholder(ref OutputRef) string {
	return placeholderPrefix + outputKind + ref.Instance + outputSeparator + ref.Path + placeholderSuffix
}

// StringPart is a piece of a string that may contain placeholders: literal
// text, a reference to a secret, or a reference to an output of another stack
// instance.
type StringPart struct {
	Text string

	// Secret is the name of the referenced secret, or empty.
	Secret string

	// Output is the referenced output, or nil.
	Output *OutputRef
}

// IsText reports whether the part is literal text.
func (p StringPart) IsText() bool {
	return p.Secret == "" && p.Output == nil
}

// SplitPlaceholders splits s into literal text and the references its
// placeholders stand for. It reports whether s contained a malformed
// placeholder, which happens when a function such as upper changed a
// placeholder's text.
func SplitPlaceholders(s string) ([]StringPart, bool) {
	var parts []StringPart
	for {
		start := strings.Index(s, placeholderPrefix)
		if start < 0 {
			break
		}
		rest := s[start+len(placeholderPrefix):]
		content, after, ok := strings.Cut(rest, placeholderSuffix)
		if !ok {
			return nil, true
		}
		if start > 0 {
			parts = append(parts, StringPart{Text: s[:start]})
		}

		if name, ok := strings.CutPrefix(content, secretKind); ok {
			parts = append(parts, StringPart{Secret: name})
		} else if ref, ok := strings.CutPrefix(content, outputKind); ok {
			instance, path, ok := strings.Cut(ref, outputSeparator)
			if !ok || instance == "" || path == "" {
				return nil, true
			}
			parts = append(parts, StringPart{Output: &OutputRef{Instance: instance, Path: path}})
		} else {
			return nil, true
		}
		s = after
	}
	if s != "" {
		parts = append(parts, StringPart{Text: s})
	}

	for _, part := range parts {
		if strings.Contains(part.Text, "\x00") {
			return nil, true
		}
	}

	return parts, false
}

// Body is an evaluated block body whose structure is not known in advance,
// such as a provider configuration or backend settings.
type Body struct {
	Attributes map[string]cty.Value
	Blocks     []*Block
}

// Block is a nested block of a Body.
type Block struct {
	Type   string
	Labels []string
	Body   *Body
}

// Command returns the name of the tool's executable.
func (t Tool) Command() string {
	if t.Name == ToolTerraform {
		return "terraform"
	}

	return "tofu"
}

// DisplayName returns the tool's name for messages.
func (t Tool) DisplayName() string {
	if t.Name == ToolTerraform {
		return "Terraform"
	}

	return "OpenTofu"
}
