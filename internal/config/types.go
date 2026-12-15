package config

import (
	"strings"

	"github.com/hashicorp/hcl/v2"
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
	// for the "$KEY" placeholder.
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

	DeclRange hcl.Range
}

// Variable is a root module variable of an instance.
type Variable struct {
	Value cty.Value

	// Type is the declared type, or cty.NilType when the type is to be
	// inferred from Value.
	Type cty.Type

	Description string
	Sensitive   bool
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

	// Outputs maps the names of app outputs to re-export to their
	// descriptions.
	Outputs map[string]string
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

// secretPlaceholderPrefix and secretPlaceholderSuffix delimit the name of a
// secret inside a placeholder. NUL bytes have no use in configuration values,
// so a placeholder is not confused with text a user wrote.
const (
	secretPlaceholderPrefix = "\x00opencurdle-secret:"
	secretPlaceholderSuffix = "\x00"
)

// SecretPlaceholder returns the string that stands in for the value of the
// named secret during evaluation. Placeholders survive string interpolation,
// so "Bearer ${secret.token}" keeps its structure and the renderer can turn it
// into a reference that OpenTofu resolves when it runs.
func SecretPlaceholder(name string) string {
	return secretPlaceholderPrefix + name + secretPlaceholderSuffix
}

// StringPart is a piece of a string that may contain secret placeholders:
// either literal text or a reference to a secret.
type StringPart struct {
	Text string

	// Secret is the name of the referenced secret, or empty for literal text.
	Secret string
}

// SplitSecretPlaceholders splits s into literal text and secret references.
// It reports whether s contained a malformed placeholder, which happens when
// a function such as upper changed a placeholder's text.
func SplitSecretPlaceholders(s string) ([]StringPart, bool) {
	var parts []StringPart
	for {
		start := strings.Index(s, secretPlaceholderPrefix)
		if start < 0 {
			break
		}
		rest := s[start+len(secretPlaceholderPrefix):]
		before, after, ok := strings.Cut(rest, secretPlaceholderSuffix)
		if !ok {
			return nil, true
		}
		if start > 0 {
			parts = append(parts, StringPart{Text: s[:start]})
		}
		parts = append(parts, StringPart{Secret: before})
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

// ReplaceSecretPlaceholders replaces every secret placeholder in s with the
// result of replace. It returns the number of placeholders replaced and
// whether s contained a malformed placeholder.
func ReplaceSecretPlaceholders(s string, replace func(name string) string) (string, int, bool) {
	parts, malformed := SplitSecretPlaceholders(s)
	if malformed {
		return "", 0, true
	}

	var out strings.Builder
	count := 0
	for _, part := range parts {
		if part.Secret == "" {
			out.WriteString(part.Text)
			continue
		}
		out.WriteString(replace(part.Secret))
		count++
	}

	return out.String(), count, false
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
