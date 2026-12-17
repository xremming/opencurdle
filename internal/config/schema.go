package config

import "github.com/hashicorp/hcl/v2"

// rootSchema describes the top level of a configuration.
var rootSchema = &hcl.BodySchema{
	Attributes: []hcl.AttributeSchema{
		{Name: "stacks_dir"},
	},
	Blocks: []hcl.BlockHeaderSchema{
		{Type: "opentofu"},
		{Type: "terraform"},
		{Type: "data", LabelNames: []string{"type", "name"}},
		{Type: "locals"},
		{Type: "defaults"},
		{Type: "env", LabelNames: []string{"id"}},
		{Type: "required_provider", LabelNames: []string{"name"}},
		{Type: "provider", LabelNames: []string{"name"}},
		{Type: "secret_source", LabelNames: []string{"name"}},
		{Type: "secret", LabelNames: []string{"name"}},
		{Type: "stack", LabelNames: []string{"name"}},
	},
}

// toolSchema is the schema of the opentofu and terraform blocks.
var toolSchema = &hcl.BodySchema{
	Attributes: []hcl.AttributeSchema{
		{Name: "version"},
		{Name: "plugin_cache_dir"},
		{Name: "lock_platforms"},
	},
}

var dataSchema = &hcl.BodySchema{
	Attributes: []hcl.AttributeSchema{
		{Name: "path", Required: true},
	},
}

// envSchema holds the arguments that only an env accepts. The rest of an env
// body is a layer (see layerSchema).
var envSchema = &hcl.BodySchema{
	Attributes: []hcl.AttributeSchema{
		{Name: "name"},
		{Name: "description"},
		{Name: "after"},
	},
}

// stackSchema holds the arguments and blocks that only a stack accepts. The
// rest of a stack body is a layer (see layerSchema).
var stackSchema = &hcl.BodySchema{
	Attributes: []hcl.AttributeSchema{
		{Name: "envs", Required: true},
	},
	Blocks: []hcl.BlockHeaderSchema{
		{Type: "override", LabelNames: []string{"env"}},
	},
}

// layerSchema describes what defaults, envs, stacks and overrides can all set.
// These bodies are merged for each stack instance.
var layerSchema = &hcl.BodySchema{
	Attributes: []hcl.AttributeSchema{
		{Name: "dir"},
		{Name: "needs"},
		{Name: "providers"},
		{Name: "required_providers"},
		{Name: "parallelism"},
		{Name: "include_with_dependents"},
	},
	Blocks: []hcl.BlockHeaderSchema{
		{Type: "params"},
		{Type: "labels"},
		{Type: "environment"},
		{Type: "variables"},
		{Type: "variable", LabelNames: []string{"name"}},
		{Type: "backend", LabelNames: []string{"type"}},
		{Type: "app"},
	},
}

// variableSchema describes a variable block, which declares a root module
// variable with an explicit type or other settings that a variables block
// cannot express.
var variableSchema = &hcl.BodySchema{
	Attributes: []hcl.AttributeSchema{
		{Name: "type"},
		{Name: "value", Required: true},
		{Name: "description"},
		{Name: "sensitive"},
		{Name: "nullable"},
	},
}

// reservedVariableNames are names OpenTofu does not allow for variables,
// because they are meta-arguments of module blocks.
var reservedVariableNames = map[string]bool{
	"count":      true,
	"depends_on": true,
	"for_each":   true,
	"lifecycle":  true,
	"locals":     true,
	"providers":  true,
	"source":     true,
	"version":    true,
}

// appSchema holds the arguments of an app block that OpenCurdle itself uses.
// Every other attribute is an argument of the app module, as in an OpenTofu
// module block.
var appSchema = &hcl.BodySchema{
	Attributes: []hcl.AttributeSchema{
		{Name: "source", Required: true},
		{Name: "version"},
		{Name: "providers"},
		{Name: "unset"},
	},
	Blocks: []hcl.BlockHeaderSchema{
		{Type: "outputs"},
	},
}

// requiredProviderSchema describes a required_provider block. Both arguments
// are required, so that no generated configuration depends on OpenTofu's
// default of the hashicorp namespace or on whatever version is newest.
// The name is the provider's local name in OpenTofu, which defaults to the
// block's label; it differs when two required providers stand for two
// versions of the same provider.
var requiredProviderSchema = &hcl.BodySchema{
	Attributes: []hcl.AttributeSchema{
		{Name: "name"},
		{Name: "source", Required: true},
		{Name: "version", Required: true},
	},
}

// reservedAliasNames cannot be aliases, because provider.<name> has
// attributes with these names.
var reservedAliasNames = map[string]bool{
	"alias": true,
	"name":  true,
}

var secretSourceSchema = &hcl.BodySchema{
	Attributes: []hcl.AttributeSchema{
		{Name: "command", Required: true},
	},
}

var secretSchema = &hcl.BodySchema{
	Attributes: []hcl.AttributeSchema{
		{Name: "source", Required: true},
		{Name: "key", Required: true},
	},
}
