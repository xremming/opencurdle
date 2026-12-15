package config

import (
	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"
)

// Config is a fully evaluated configuration.
type Config struct {
	OpenTofu      OpenTofu
	Envs          []*Env
	Providers     []*Provider
	SecretSources []*SecretSource

	// Instances holds one entry per stack and env combination, ordered by
	// stack declaration and then by the order of the stack's envs.
	Instances []*Instance
}

// OpenTofu holds the settings of the opentofu block.
type OpenTofu struct {
	// Version is the version constraint, or empty when none was given.
	Version string
}

// Env is a deployment target that stacks are instantiated in.
type Env struct {
	ID          string
	Name        string
	Description string

	// After lists the IDs of the envs whose stacks must be applied before the
	// stacks of this env.
	After []string

	DeclRange hcl.Range
}

// Provider is an OpenTofu provider that stacks can use.
type Provider struct {
	Name      string
	Source    string
	Version   string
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

	Providers             []*InstanceProvider
	Parallelism           bool
	IncludeWithDependents bool

	Vars      map[string]cty.Value
	Labels    map[string]string
	Variables map[string]cty.Value

	// Backend is nil when no layer configures a backend.
	Backend *Backend

	// App is nil when the stack has no app.
	App *App

	// Secrets lists the secrets the instance's providers use, sorted by name.
	Secrets []*InstanceSecret

	DeclRange hcl.Range
}

// InstanceProvider is a provider's configuration for one instance. Values
// that come from secrets are unknown and carry a SecretRef mark.
type InstanceProvider struct {
	Name        string
	Config      *Body
	Environment map[string]cty.Value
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

	Version   string
	Variables map[string]cty.Value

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

// SecretRef marks values that come from a secret. Such values are unknown at
// generation time, so that secrets are never written to generated files.
type SecretRef struct {
	Name string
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
