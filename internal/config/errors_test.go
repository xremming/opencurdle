package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"
)

// loadSource writes the given files to a temporary directory and loads it.
func loadSource(t *testing.T, files map[string]string) (*Config, hcl.Diagnostics, *Loader) {
	t.Helper()

	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	loader := NewLoader()
	cfg, diags := loader.LoadDir(dir)

	return cfg, diags, loader
}

func TestLoadErrors(t *testing.T) {
	// aliasOnly declares the aws provider with an alias but no default
	// configuration, on lines 2 to 9.
	const aliasOnly = `required_provider "aws" {
  source  = "hashicorp/aws"
  version = "~> 6.0"
}

provider "aws" {
  alias = "us_east_1"
}`

	// appArgument declares a database stack and an api stack that needs
	// it, whose app argument on line 8 is expr.
	appArgument := func(expr string) string {
		return `env "dev" {}
stack "database" { envs = [envs.dev] }
stack "api" {
  envs = [envs.dev]
  needs = [stacks.database]
  app {
    source = "./apps/api"
    value  = ` + expr + `
  }
}`
	}

	tests := []struct {
		name string
		src  string

		// summary and detail are substrings that one error must contain.
		summary string
		detail  string

		// line is the line the error's subject must start on.
		line int

		// others lists the summaries of the other errors the case expects,
		// which are reported before the one checked. A case has no other
		// errors without it, so that follow-up errors of a mistake fail.
		others []string
	}{
		{
			name: "version in a provider block",
			src: `provider "aws" {
  version = "~> 6.0"
}`,
			summary: "Unsupported argument",
			detail:  "required_provider",
			line:    2,
		},
		{
			name: "source in a provider block",
			src: `provider "aws" {
  region = "eu-north-1"
  source = "hashicorp/aws"
}`,
			summary: "Unsupported argument",
			detail:  "required_provider",
			line:    3,
		},
		{
			name: "for_each in a provider block",
			src: `provider "aws" {
  alias    = "by_region"
  for_each = toset(["eu-north-1"])
}`,
			summary: "Unsupported argument",
			line:    3,
		},
		{
			name: "alias from a reference",
			src: `locals {
  alias = "x"
}
provider "aws" {
  alias = local.alias
}`,
			summary: "Reference not allowed here",
			line:    5,
		},
		{
			name: "invalid alias",
			src: `provider "aws" {
  alias = "us-east.1"
}`,
			summary: "Invalid provider alias name",
			line:    2,
		},
		{
			name: "reserved alias name",
			src: `provider "aws" {
  alias = "name"
}`,
			summary: "Reserved alias name",
			line:    2,
		},
		{
			name: "duplicate default configuration",
			src: `provider "aws" {}
provider "aws" {
  region = "us-east-1"
}`,
			summary: "Duplicate provider",
			line:    2,
		},
		{
			name: "duplicate alias",
			src: `provider "aws" {
  alias = "us_east_1"
}
provider "aws" {
  alias = "us_east_1"
}`,
			summary: "Duplicate provider alias",
			line:    4,
		},
		{
			name: "opentofu and terraform blocks",
			src: `terraform {}
opentofu {
  version = "~> 1.12"
}`,
			summary: "Conflicting tool blocks",
			detail:  "the terraform block at",
			line:    2,
		},
		{
			name: "needs in params",
			src: `env "dev" {}
stack "database" { envs = [envs.dev] }
stack "api" {
  envs  = [envs.dev]
  needs = [stacks.database]
  params {
    x = needs.database.x
  }
}`,
			summary: "Reference not allowed here",
			detail:  "Outputs of needed stacks can only be used in app arguments and provider configuration",
			line:    7,
		},
		{
			name: "needs in needs",
			src: `env "dev" {}
stack "database" { envs = [envs.dev] }
stack "api" {
  envs  = [envs.dev]
  needs = [needs.database]
}`,
			summary: "Reference not allowed here",
			detail:  "app arguments and provider configuration",
			line:    5,
		},
		{
			name: "output of a stack that is not in needs",
			src: `env "dev" {}
stack "database" { envs = [envs.dev] }
stack "api" {
  envs = [envs.dev]
  app {
    source = "./apps/api"
    value  = needs.database.name
  }
}`,
			summary: "Stack not in needs",
			detail:  "does not need database, so it cannot read its outputs. Add the stack to needs first.",
			line:    7,
		},
		{
			name: "needs removed by an override",
			src: `env "dev" {}
env "local" {}
stack "database" { envs = [envs.dev, envs.local] }
stack "api" {
  envs  = [envs.dev, envs.local]
  needs = [stacks.database]
  app {
    source = "./apps/api"
    value  = needs.database.name
  }
  override "local" {
    needs = []
  }
}`,
			summary: "Stack not in needs",
			detail:  "This happened while evaluating the stack instance local/api.",
			line:    9,
		},
		{
			name: "stack name shared by two needed instances",
			src: `env "global" {}
env "dev" {}
stack "dns" { envs = [envs.global, envs.dev] }
stack "api" {
  envs  = [envs.dev]
  needs = [stacks.dns, envs.global.stacks.dns]
  app {
    source = "./apps/api"
    value  = needs.dns.zone
  }
}`,
			summary: "Ambiguous stack name",
			detail:  `needs several instances of the stack dns: dev/dns and global/dns. Refer to one by its ID, such as needs["dev/dns"].`,
			line:    9,
		},
		{
			name:    "needs without a stack",
			src:     appArgument("needs"),
			summary: "Invalid reference to needs",
			line:    8,
		},
		{
			name:    "all outputs at once",
			src:     appArgument("needs.database"),
			summary: "Missing output name",
			line:    8,
		},
		{
			name:    "output used whole and in parts",
			src:     appArgument("[needs.database.a, needs.database.a.b]"),
			summary: "Conflicting uses of an output",
			detail:  "the output a is used both as a whole and in parts",
			line:    8,
		},
		{
			name:    "output converted by a function",
			src:     appArgument("tonumber(needs.database.port)"),
			summary: "Invalid use of a secret or output",
			detail:  "The tonumber function cannot be applied to an output of another stack",
			line:    8,
		},
		{
			name:    "two terraform blocks",
			src:     "terraform {}\nterraform {}",
			summary: "Duplicate terraform block",
			line:    2,
		},
		{
			name:    "reference in a terraform block",
			src:     "locals {\n  v = \"1.9\"\n}\nterraform {\n  version = local.v\n}",
			summary: "Reference not allowed here",
			detail:  "local cannot be referenced in the terraform block.",
			line:    5,
		},
		{
			name:    "null value for a non-nullable variable",
			src:     "env \"dev\" {}\nstack \"app\" {\n  envs = [envs.dev]\n  variable \"ips\" {\n    type     = list(string)\n    nullable = false\n    value    = null\n  }\n}",
			summary: "Null value for a non-nullable variable",
			detail:  `The variable "ips" sets nullable = false`,
			line:    7,
		},
		{
			name:    "nullable not a bool",
			src:     "env \"dev\" {}\nstack \"app\" {\n  envs = [envs.dev]\n  variable \"ips\" {\n    nullable = \"no\"\n    value    = []\n  }\n}",
			summary: "Incorrect value type",
			line:    5,
		},
		{
			name:    "invalid lock platform",
			src:     "opentofu {\n  lock_platforms = [\"linux_amd64\", \"linux-arm64\"]\n}",
			summary: "Invalid platform",
			detail:  `"linux-arm64" is not a platform`,
			line:    2,
		},
		{
			name:    "lock platforms not a list",
			src:     "opentofu {\n  lock_platforms = \"linux_amd64\"\n}",
			summary: "Incorrect value type",
			line:    2,
		},
		{
			name:    "provider with two labels",
			src:     `provider "aws" "us_east_1" {}`,
			summary: "Extraneous label for provider",
			line:    1,
		},
		{
			name: "default configuration of a provider with only aliases",
			src: "env \"dev\" {}\n" + aliasOnly + `
stack "app" {
  envs               = [envs.dev]
  providers = [provider.aws]
}`,
			summary: "Provider without default configuration",
			line:    12,
		},
		{
			name: "provider without a required provider",
			src: `env "dev" {}
provider "aws" {
  alias = "us_east_1"
}
stack "app" {
  envs      = [envs.dev]
  providers = [provider.aws.us_east_1]
}`,
			summary: "Missing required provider",
			line:    7,
		},
		{
			name: "required provider with another local name",
			src: `env "dev" {}
required_provider "aws" {
  name    = "aws5"
  source  = "hashicorp/aws"
  version = "~> 5.0"
}
provider "aws" {}
stack "app" {
  envs      = [envs.dev]
  providers = [provider.aws]
}`,
			summary: "Missing required provider",
			detail:  `has the local name "aws5"`,
			line:    10,
		},
		{
			name: "app providers checked despite an unrelated error",
			src: `env "dev" {}
required_provider "aws" {
  source  = "hashicorp/aws"
  version = "~> 6.0"
}
provider "aws" {}
stack "app" {
  envs      = [envs.dev]
  providers = [provider.aws]
  dir       = "../outside"
  app {
    source    = "./app"
    providers = { "aws.a.b" = provider.aws }
  }
}`,
			summary: "Invalid provider address",
			detail:  `"aws.a.b" is not a provider address.`,
			line:    13,
			others:  []string{"Invalid stack folder"},
		},
		{
			name: "two versions of a provider in one stack",
			src: `env "dev" {}
required_provider "aws" {
  source  = "hashicorp/aws"
  version = "~> 6.0"
}
required_provider "aws_v5" {
  name    = "aws"
  source  = "hashicorp/aws"
  version = "~> 5.0"
}
stack "app" {
  envs               = [envs.dev]
  required_providers = [required_provider.aws, required_provider.aws_v5]
}`,
			summary: "Conflicting required providers",
			line:    13,
		},
		{
			name: "invalid local name",
			src: `required_provider "aws_v5" {
  name    = "aws.v5"
  source  = "hashicorp/aws"
  version = "~> 5.0"
}`,
			summary: "Invalid provider name",
			line:    2,
		},
		{
			name: "required provider without a version",
			src: `required_provider "aws" {
  source = "hashicorp/aws"
}`,
			summary: "Missing required argument",
			detail:  `The argument "version" is required`,
			line:    1,
		},
		{
			name: "provider where a required provider is expected",
			src: `env "dev" {}
required_provider "aws" {
  source  = "hashicorp/aws"
  version = "~> 6.0"
}
provider "aws" {}
stack "app" {
  envs               = [envs.dev]
  required_providers = [provider.aws]
}`,
			summary: "Invalid reference",
			line:    9,
		},
		{
			name: "app given a provider the stack does not list",
			src: `env "dev" {}
required_provider "aws" {
  source  = "hashicorp/aws"
  version = "~> 6.0"
}
provider "aws" {}
provider "aws" {
  alias = "us_east_1"
}
stack "app" {
  envs               = [envs.dev]
  providers = [provider.aws]
  app {
    source    = "./app"
    providers = { "aws.virginia" = provider.aws.us_east_1 }
  }
}`,
			summary: "Provider not used by the stack",
			line:    15,
		},
		{
			name: "invalid provider address for the app",
			src: `env "dev" {}
required_provider "aws" {
  source  = "hashicorp/aws"
  version = "~> 6.0"
}
provider "aws" {}
stack "app" {
  envs               = [envs.dev]
  providers = [provider.aws]
  app {
    source    = "./app"
    providers = { "aws.a.b" = provider.aws }
  }
}`,
			summary: "Invalid provider address",
			line:    12,
		},
		{
			name: "override for undeclared env",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  override "prd" {}
}`,
			summary: "Override for undeclared env",
			line:    4,
		},
		{
			name: "override for env not in envs",
			src: `env "dev" {}
env "prod" {}
stack "app" {
  envs = [envs.dev]
  override "prod" {}
}`,
			summary: "Override for env not in envs",
			detail:  "Add envs.prod to envs",
			line:    5,
		},
		{
			name: "duplicate override",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  override "dev" {}
  override "dev" {}
}`,
			summary: "Duplicate override",
			line:    5,
		},
		{
			name: "duplicate env",
			src: `env "dev" {}
env "dev" {}`,
			summary: "Duplicate env",
			line:    2,
		},
		{
			name:    "invalid env name",
			src:     `env "my env" {}`,
			summary: "Invalid env name",
			detail:  `"my env" is not a valid env name.`,
			line:    1,
		},
		{
			name: "env order cycle",
			src: `env "a" { after = [envs.b] }
env "b" { after = [envs.a] }`,
			summary: "Cycle in env order",
			detail:  "a → b → a",
			line:    1,
		},
		{
			name:    "env after itself",
			src:     `env "a" { after = [envs.a] }`,
			summary: "Env ordered after itself",
			detail:  `The env "a" cannot list itself in after.`,
			line:    1,
		},
		{
			name: "local value cycle",
			src: `locals {
  a = local.b
  b = local.a
}`,
			summary: "Cycle in local values",
			detail:  "a → b → a",
			line:    2,
		},
		{
			name: "undeclared local",
			src: `locals {
  a = local.missing
}`,
			summary: "Reference to undeclared local value",
			line:    2,
		},
		{
			name: "local referencing env",
			src: `locals {
  a = env.id
}`,
			summary: "Reference not allowed here",
			detail:  "env cannot be referenced in local values",
			line:    2,
		},
		{
			name:    "var copied from OpenTofu",
			src:     appArgument(`var.region`),
			summary: "Unknown variable",
			detail:  "Use params for values that differ between envs and stacks",
			line:    8,
		},
		{
			name: "path.module copied from OpenTofu",
			src: `locals {
  a = "${path.module}/files"
}`,
			summary: "Unknown variable",
			detail:  "Paths in the configuration are relative to the file that sets them.",
			line:    2,
		},
		{
			name:    "module output copied from OpenTofu",
			src:     appArgument(`module.network.vpc_id`),
			summary: "Unknown variable",
			detail:  "refer to needs.<stack>.<output>",
			line:    8,
		},
		{
			name: "params referencing params",
			src: `env "dev" {
  params {
    a = "x"
  }
}
stack "app" {
  envs = [envs.dev]
  params {
    b = params.a
  }
}`,
			summary: "Reference not allowed here",
			detail:  "use a local value",
			line:    9,
		},
		{
			name: "labels referencing stack labels",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  labels {
    a = stack.labels.b
  }
}`,
			summary: "Reference not allowed here",
			detail:  "stack.labels cannot be referenced in labels",
			line:    5,
		},
		{
			name: "secret outside provider configuration",
			src: `env "dev" {}
secret_source "vault" { command = ["vault"] }
secret "token" {
  source = secret_source.vault
  key    = "TOKEN"
}
stack "app" {
  envs = [envs.dev]
  variables {
    token = secret.token
  }
}`,
			summary: "Reference not allowed here",
			detail:  "Secrets can only be used in provider configuration",
			line:    10,
		},
		{
			name: "needs undeclared stack",
			src: `env "dev" {}
stack "app" {
  envs  = [envs.dev]
  needs = [stacks.missing]
}`,
			summary: "Unsupported attribute",
			detail:  `This object does not have an attribute named "missing".`,
			line:    4,
		},
		{
			name: "needs wrong kind",
			src: `env "dev" {}
stack "app" {
  envs  = [envs.dev]
  needs = [envs.dev]
}`,
			summary: "Invalid reference",
			detail:  "but got a reference to an env",
			line:    4,
		},
		{
			name: "needs itself",
			src: `env "dev" {}
stack "app" {
  envs  = [envs.dev]
  needs = [stack]
}`,
			summary: "Stack depends on itself",
			detail:  "The stack instance dev/app cannot list itself in needs.",
			line:    4,
		},
		{
			name: "stack without envs",
			src: `stack "app" {
}`,
			summary: "Missing required argument",
			detail:  `The argument "envs" is required`,
			line:    1,
		},
		{
			name: "stack with empty envs",
			src: `stack "app" {
  envs = []
}`,
			summary: "Invalid value",
			detail:  "at least one env",
			line:    2,
		},
		{
			name: "duplicate stack folder",
			src: `env "dev" {}
env "prod" {}
defaults {
  dir = "same"
}
stack "app" {
  envs = [envs.dev, envs.prod]
}`,
			summary: "Duplicate stack folder",
			detail:  "dev/app and prod/app",
			line:    4,
		},
		{
			name: "stack folders that differ only in case",
			src: `env "prod" {}
env "Prod" {}
stack "app" {
  envs = [envs.prod, envs.Prod]
}`,
			summary: "Duplicate stack folder",
			detail:  `prod/app and Prod/app would be generated in the folders "prod/app" and "Prod/app", which differ only in case`,
			line:    3,
		},
		{
			name: "stack folder set by dir that differs only in case",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
}
stack "App" {
  envs = [envs.dev]
  dir  = "DEV/APP"
}`,
			summary: "Duplicate stack folder",
			detail:  `dev/app and dev/App would be generated in the folders "dev/app" and "DEV/APP"`,
			line:    2,
		},
		{
			name: "stack folder outside stacks folder",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  dir  = "../elsewhere"
}`,
			summary: "Invalid stack folder",
			detail:  `The folder "../elsewhere" must be a relative path inside the stacks folder.`,
			line:    4,
		},
		{
			name: "stacks folder as a stack folder",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  dir  = "./"
}`,
			summary: "Invalid stack folder",
			detail:  "cannot be the stacks folder itself",
			line:    4,
		},
		{
			// Orphans skips dot folders, so such a stack would never be
			// reported as left over once it is removed.
			name: "stack folder starting with a dot",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  dir  = "envs/.terraform"
}`,
			summary: "Invalid stack folder",
			detail:  `a part that starts with a dot, ".terraform"`,
			line:    4,
		},
		{
			name: "stack folder with a backslash",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  dir  = "dev\\app"
}`,
			summary: "Invalid stack folder",
			detail:  "contains a backslash",
			line:    4,
		},
		{
			name: "stack folder with a character Windows does not allow",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  dir  = "dev/app?"
}`,
			summary: "Invalid stack folder",
			detail:  `a character that Windows does not allow in file names, "app?"`,
			line:    4,
		},
		{
			name: "stack folder ending with a space",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  dir  = "dev /app"
}`,
			summary: "Invalid stack folder",
			detail:  `ends with a dot or a space, "dev "`,
			line:    4,
		},
		{
			// The default folder is checked too, and the error points at
			// the stack, since no dir is set.
			name: "default stack folder reserved on Windows",
			src: `env "dev" {}
stack "nul" {
  envs = [envs.dev]
}`,
			summary: "Invalid stack folder",
			detail:  `The folder "dev/nul" has a part that Windows reserves for a device, "nul"`,
			line:    2,
		},
		{
			name: "stack folder reserved on Windows with an extension",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  dir  = "Com1.d/app"
}`,
			summary: "Invalid stack folder",
			detail:  `reserves for a device, "Com1.d"`,
			line:    4,
		},
		{
			name: "nested stack folders",
			src: `env "dev" {}
stack "outer" {
  envs = [envs.dev]
  dir  = "dev"
}
stack "inner" {
  envs = [envs.dev]
  dir  = "DEV/inner/x"
}`,
			summary: "Nested stack folder",
			detail:  `dev/inner would be generated in the folder "DEV/inner/x", inside the folder "dev" of dev/outer`,
			line:    8,
		},
		{
			name: "unsupported data source type",
			src: `data "yaml" "x" {
  path = "x.yaml"
}`,
			summary: "Unsupported data source type",
			detail:  `The data source type "yaml" is not supported.`,
			line:    1,
		},
		{
			name: "missing data file",
			src: `data "json" "x" {
  path = "missing.json"
}`,
			summary: "Failed to read data source",
			detail:  "missing.json",
			line:    2,
		},
		{
			name: "absolute data source path",
			src: `data "json" "x" {
  path = "/etc/acme/tenants.json"
}`,
			summary: "Absolute path",
			detail:  `A data source path must be relative to the file that sets it, so that generating gives the same result on every machine. "/etc/acme/tenants.json" is absolute.`,
			line:    2,
		},
		{
			name:    "absolute stacks folder",
			src:     `stacks_dir = "/srv/stacks"`,
			summary: "Absolute path",
			detail:  "The stacks folder must be relative to the file that sets it",
			line:    1,
		},
		{
			name: "duplicate backend in one layer",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  backend "local" {}
  backend "gcs" {}
}`,
			summary: "Duplicate block",
			line:    5,
		},
		{
			name: "required provider without source",
			src: `required_provider "google" {
  version = "1.0"
}`,
			summary: "Missing required argument",
			detail:  `The argument "source" is required`,
			line:    1,
		},
		{
			name: "undeclared provider reference",
			src: `env "dev" {}
stack "app" {
  envs      = [envs.dev]
  providers = [provider.google]
}`,
			summary: "Unsupported attribute",
			detail:  `This object does not have an attribute named "google".`,
			line:    4,
		},
		{
			name: "app without source",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  app {}
}`,
			summary: "Missing required argument",
			detail:  `The argument "source" is required`,
			line:    4,
		},
		{
			name: "non-string label",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  labels {
    count = 1
  }
}`,
			summary: "Invalid label value",
			detail:  `The label "count" must be a known string, but it is number.`,
			line:    5,
		},
		{
			name: "hand-built env reference in envs",
			src: `stack "app" {
  envs = [{ id = "ghost", description = "" }]
}`,
			summary: "Invalid reference",
			detail:  `but got an object that only has the attributes of one, for "ghost".`,
			line:    2,
		},
		{
			name: "hand-built env reference in after",
			src: `env "dev" {
  after = [{ id = "ghost", description = "" }]
}`,
			summary: "Invalid reference",
			detail:  `but got an object that only has the attributes of one, for "ghost".`,
			line:    2,
		},
		{
			name: "hand-built secret source reference",
			src: `secret "token" {
  source = { name = "ghost", command = [] }
  key    = "TOKEN"
}`,
			summary: "Invalid reference",
			detail:  `but got an object that only has the attributes of one, for "ghost".`,
			line:    2,
		},
		{
			name: "unused secret with an undeclared source",
			src: `secret "unused" {
  source = secret_source.missing
  key    = "KEY"
}`,
			summary: "Unsupported attribute",
			line:    2,
		},
		{
			name: "unused secret with an invalid key",
			src: `secret_source "vault" { command = ["vault"] }
secret "unused" {
  source = secret_source.vault
  key    = ["not", "a", "string"]
}`,
			summary: "Incorrect value type",
			line:    4,
		},
		{
			name: "local value cycle through index syntax",
			src: `locals {
  a = local["b"]
  b = local.a
}`,
			summary: "Cycle in local values",
			detail:  "a → b → a",
			line:    2,
		},
		{
			name: "non-string label in a lower layer",
			src: `env "dev" {}
defaults {
  labels {
    count = 1
  }
}
stack "app" {
  envs = [envs.dev]
  labels {
    team = "x"
  }
}`,
			summary: "Invalid label value",
			line:    4,
		},
		{
			name: "variable set in both a variables block and a variable block of one layer",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  variables {
    x = 1
  }
  variable "x" {
    value = 2
  }
}`,
			summary: "Duplicate variable",
			detail:  `The variable "x" is also declared in a variable block at`,
			line:    5,
		},
		{
			name: "two variables blocks in one layer",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  variables {
    x = 1
  }
  variables {
    y = 2
  }
}`,
			summary: "Duplicate block",
			detail:  `Only one "variables" block is allowed here.`,
			line:    7,
		},
		{
			name: "variable block with no value in any layer",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  variable "x" {
    type = string
  }
}`,
			summary: "Missing required argument",
			detail:  `The argument "value" is required`,
			line:    4,
		},
		{
			name: "reserved variable name",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  variables {
    count = 1
  }
}`,
			summary: "Reserved variable name",
			line:    5,
		},
		{
			name: "reserved variable block name",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  variable "source" {
    value = 1
  }
}`,
			summary: "Reserved variable name",
			line:    4,
		},
		{
			name: "reserved app argument name",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  app {
    source = "./app"
    count  = 1
  }
}`,
			summary: "Reserved argument name",
			line:    6,
		},
		{
			name: "unknown attribute of an app output",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  app {
    source = "./app"
    outputs {
      pw = {
        description = "The password."
        hidden    = true
      }
    }
  }
}`,
			summary: "Unsupported attribute",
			detail:  `The output "pw" has an attribute "hidden", but only description and sensitive are expected.`,
			line:    9,
		},
		{
			name: "app output sensitive that is not a bool",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  app {
    source = "./app"
    outputs {
      pw = { sensitive = "very" }
    }
  }
}`,
			summary: "Invalid output",
			detail:  `The attribute "sensitive" of the output "pw" is invalid: a bool is required.`,
			line:    7,
		},
		{
			name: "app output that is a list",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  app {
    source = "./app"
    outputs {
      pw = ["The password."]
    }
  }
}`,
			summary: "Invalid output",
			detail:  `The output "pw" must be a description, or an object with the optional attributes description and sensitive.`,
			line:    7,
		},
		{
			name: "unset of a name no lower layer sets",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  app {
    source = "./app"
    debug  = true
  }
  override "dev" {
    app {
      unset = ["verbose"]
    }
  }
}`,
			summary: "Nothing to unset",
			detail:  `No lower layer sets an app argument or output named "verbose", so there is nothing to unset.`,
			line:    10,
		},
		{
			name: "unset in the lowest layer",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  app {
    source = "./app"
    debug  = true
    unset  = ["debug"]
  }
}`,
			summary: "Invalid unset",
			detail:  `This app block both sets and unsets "debug".`,
			line:    7,
		},
		{
			name: "unset of an app setting",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  app {
    source  = "acme/vendor/null"
    version = "1.0.0"
  }
  override "dev" {
    app {
      unset = [
        "version",
      ]
    }
  }
}`,
			summary: "Invalid unset",
			detail:  `"version" is a setting of the app itself, not a module argument or an output, so it cannot be unset.`,
			line:    11,
		},
		{
			name: "unsupported block in app",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  app {
    source = "./app"
    variables {
      x = 1
    }
  }
}`,
			summary: "Unsupported block type",
			line:    6,
		},
		{
			name: "invalid variable type",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  variable "x" {
    type  = lisst(string)
    value = []
  }
}`,
			summary: "Invalid type specification",
			line:    5,
		},
		{
			name: "variable value of the wrong type",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  variable "x" {
    type  = list(number)
    value = ["a"]
  }
}`,
			summary: "Incorrect value type",
			line:    6,
		},
		{
			name: "variable without a value",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  variable "x" {
    type = string
  }
}`,
			summary: "Missing required argument",
			detail:  `The argument "value" is required`,
			line:    4,
		},
		{
			name: "reserved secret name",
			src: `secret_source "vault" { command = ["vault"] }
secret "version" {
  source = secret_source.vault
  key    = "V"
}`,
			summary: "Reserved secret name",
			line:    2,
		},
		{
			name: "unknown argument in an override",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  override "dev" {
    envs = [envs.dev]
  }
}`,
			summary: "Unsupported argument",
			line:    5,
		},
		{
			// The content would otherwise be evaluated as an ordinary
			// block, and fail on the unknown iterator.
			name: "dynamic block in a provider",
			src: `env "dev" {}
required_provider "aws" {
  source  = "hashicorp/aws"
  version = "~> 6.0"
}
provider "aws" {
  dynamic "assume_role" {
    for_each = ["arn:a"]
    content { role_arn = assume_role.value }
  }
}
stack "app" {
  envs      = [envs.dev]
  providers = [provider.aws]
}`,
			summary: "Unsupported dynamic block",
			detail:  "set assume_role as an argument to a list of objects",
			line:    7,
		},
		{
			// OpenTofu rejects a version for a local module at init, which
			// is easy to hit when a stack replaces a registry source.
			name: "version for a local app",
			src: `env "dev" {}
defaults {
  app {
    source  = "acme/vendor/null"
    version = "1.0.0"
  }
}
stack "app" {
  envs = [envs.dev]
  app { source = "./apps/x" }
}`,
			summary: "Version for a local app",
			detail:  `"./apps/x" is a local path, set at`,
			line:    5,
		},
		{
			// local as a whole would hold only the values evaluated
			// before, which depends on the order of the others.
			name: "bare local in a local value",
			src: `locals {
  b   = 1
  all = local
}`,
			summary: "Reference to all local values",
			detail:  "A local value can only refer to other local values by name",
			line:    3,
		},
		{
			name: "local with a computed key in a local value",
			src: `locals {
  key  = "b"
  b    = 1
  pick = local[local.key]
}`,
			summary: "Reference to all local values",
			line:    4,
		},
		{
			name: "interpolation sequence in backend configuration",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  backend "local" {
    path = "state-$${x}.tfstate"
  }
}`,
			summary: "Template sequence in backend configuration",
			detail:  `The value of "path" contains "${". OpenTofu reads backend settings as templates and Terraform reads them literally`,
			line:    5,
		},
		{
			name: "directive sequence in a nested backend key",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  backend "s3" {
    assume_role = {
      tags = { "%%{x}" = "y" }
    }
  }
}`,
			summary: "Template sequence in backend configuration",
			detail:  `In the element ["tags"]: The value of "assume_role" contains "%{".`,
			line:    5,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, diags, loader := loadSource(t, map[string]string{"curdle.hcl": tt.src})
			if cfg != nil {
				t.Errorf("expected no config when there are errors")
			}

			// A mistake is reported once, without follow-up errors.
			var errs hcl.Diagnostics
			for _, diag := range diags {
				if diag.Severity == hcl.DiagError {
					errs = append(errs, diag)
				}
			}
			var summaries []string
			for _, diag := range errs {
				summaries = append(summaries, diag.Summary)
			}
			if !slices.Equal(summaries, append(slices.Clone(tt.others), tt.summary)) {
				t.Fatalf("want the errors %q, got:\n%s", append(tt.others, tt.summary), formatDiags(loader, diags))
			}
			diag := errs[len(errs)-1]
			if !strings.Contains(diag.Detail, tt.detail) || diag.Subject == nil || diag.Subject.Start.Line != tt.line {
				t.Errorf("want the error %q with detail containing %q on line %d, got:\n%s",
					tt.summary, tt.detail, tt.line, formatDiags(loader, diags))
			}
		})
	}
}

func TestSharedLayerErrorsAreReportedOnce(t *testing.T) {
	t.Run("structure", func(t *testing.T) {
		_, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `env "dev" {}
env "prod" {}
defaults {
  unknown = true
}
stack "a" { envs = [envs.dev, envs.prod] }
stack "b" { envs = [envs.dev, envs.prod] }
`})
		if len(diags) != 1 || diags[0].Summary != "Unsupported argument" {
			t.Errorf("want one unsupported argument error, got:\n%s", formatDiags(loader, diags))
		}
	})

	t.Run("evaluation", func(t *testing.T) {
		_, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `env "dev" {}
env "prod" {}
defaults {
  labels {
    x = params.missing
  }
}
stack "app" { envs = [envs.dev, envs.prod] }
`})
		if len(diags) != 1 {
			t.Fatalf("want one error, got:\n%s", formatDiags(loader, diags))
		}
		if want := "the stack instances dev/app and prod/app."; !strings.Contains(diags[0].Detail, want) {
			t.Errorf("detail %q does not contain %q", diags[0].Detail, want)
		}
	})

	// The attributes of a variables block are checked as the variable
	// blocks they stand for, before any instance is evaluated.
	t.Run("variables", func(t *testing.T) {
		_, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `env "dev" {}
env "prod" {}
defaults {
  variables {
    count = 1
    x     = 1
  }
  variable "x" {
    type = number
  }
}
stack "app" { envs = [envs.dev, envs.prod] }
`})
		var summaries []string
		for _, diag := range diags {
			summaries = append(summaries, diag.Summary)
			if strings.Contains(diag.Detail, "stack instance") {
				t.Errorf("the error %q names stack instances: %s", diag.Summary, diag.Detail)
			}
		}
		slices.Sort(summaries)
		if want := []string{"Duplicate variable", "Reserved variable name"}; !slices.Equal(summaries, want) {
			t.Errorf("want the errors %q, got:\n%s", want, formatDiags(loader, diags))
		}
	})
}

func TestLoadMultipleFiles(t *testing.T) {
	cfg, diags, loader := loadSource(t, map[string]string{
		"envs.hcl": `env "dev" {}`,
		"stacks.hcl": `stack "app" {
  envs = [envs.dev]
  app { source = "./apps/app" }
}`,
	})
	if diags.HasErrors() {
		t.Fatalf("unexpected errors:\n%s", formatDiags(loader, diags))
	}
	if len(cfg.Instances) != 1 || cfg.Instances[0].ID != "dev/app" || cfg.Instances[0].Dir != "dev/app" {
		t.Errorf("instances = %+v", cfg.Instances)
	}
}

// TestForeignFileHint checks that the first error about a file named like
// another tool's, or with nothing of OpenCurdle's in it, points it out as
// another tool's, while a misspelling in a file of the configuration gets no
// such hint.
func TestForeignFileHint(t *testing.T) {
	const hint = "keep the configuration in a folder of its own"

	_, diags, _ := loadSource(t, map[string]string{
		"curdle.hcl": `env "dev" {}`,
		// Terragrunt uses OpenCurdle's locals and terraform blocks too, so
		// only its name tells, and the first error is in the terraform block.
		"terragrunt.hcl": `locals {
  region = "eu-north-1"
}
terraform {
  source = "../modules/vpc"
}`,
		"other.hcl": `remote_state {
  backend = "s3"
}
inputs = {}`,
		"stacks.hcl": `stack "app" { envs = [envs.dev] }
stak "typo" {}`,
	})

	var hinted []string
	for _, diag := range diags {
		if strings.Contains(diag.Detail, hint) {
			hinted = append(hinted, filepath.Base(diag.Subject.Filename))
		}
	}
	slices.Sort(hinted)
	if !slices.Equal(hinted, []string{"other.hcl", "terragrunt.hcl"}) {
		t.Errorf("hinted at %v, want other.hcl and terragrunt.hcl once each in:\n%s", hinted, diags.Error())
	}
}

func TestDuplicateStackFolderReportedOnce(t *testing.T) {
	_, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `env "a" {}
env "b" {}
env "c" {}
defaults {
  dir = "same"
}
stack "app" { envs = [envs.a, envs.b, envs.c] }
`})
	if len(diags) != 1 || !strings.Contains(diags[0].Detail, "a/app, b/app and c/app") {
		t.Errorf("want one error naming all three instances, got:\n%s", formatDiags(loader, diags))
	}
}

func TestLoadEdgeCases(t *testing.T) {
	t.Run("local value through index syntax", func(t *testing.T) {
		cfg, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `locals {
  a = local["b"]
  b = "x"
}
env "dev" {}
stack "app" {
  envs = [envs.dev]
  variables {
    a = local.a
  }
}`})
		if diags.HasErrors() {
			t.Fatalf("unexpected errors:\n%s", formatDiags(loader, diags))
		}
		assertValues(t, "variables", map[string]cty.Value{"a": cty.StringVal("x")}, variableValues(cfg.Instances[0].Variables))
	})

	t.Run("environment value marked as a whole", func(t *testing.T) {
		cfg, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `env "dev" {}
secret_source "vault" { command = ["vault"] }
secret "s" {
  source = secret_source.vault
  key    = "S"
}
required_provider "p" {
  source  = "acme/p"
  version = "1.0"
}

provider "p" {}
stack "app" {
  envs               = [envs.dev]
  providers = [provider.p]

  environment {
    A = element([secret.s], 0)
  }
}`})
		if diags.HasErrors() {
			t.Fatalf("unexpected errors:\n%s", formatDiags(loader, diags))
		}
		inst := cfg.Instances[0]
		if a := inst.Environment["A"]; !a.HasMark(SecretRef{Name: "s"}) {
			t.Errorf("A = %#v, want a value marked as a secret", a)
		}
		if len(inst.Secrets) != 1 || inst.Secrets[0].Name != "s" {
			t.Errorf("secrets = %+v", inst.Secrets)
		}
	})

	t.Run("replaced backend attribute is not evaluated", func(t *testing.T) {
		cfg, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `env "dev" {}
defaults {
  backend "gcs" {
    bucket = params.bucket
    prefix = stack.name
  }
}
stack "app" {
  envs = [envs.dev]
  backend "gcs" {
    bucket = "explicit"
  }
}`})
		if diags.HasErrors() {
			t.Fatalf("unexpected errors:\n%s", formatDiags(loader, diags))
		}
		assertValues(t, "backend", map[string]cty.Value{
			"bucket": cty.StringVal("explicit"),
			"prefix": cty.StringVal("app"),
		}, cfg.Instances[0].Backend.Config.Attributes)
	})

	t.Run("repeated nested blocks replace the lower layer's", func(t *testing.T) {
		cfg, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `env "dev" {}
defaults {
  backend "s3" {
    rule { n = 1 }
    single {
      a = "lower"
      b = "lower"
    }
  }
}
stack "app" {
  envs = [envs.dev]
  backend "s3" {
    rule { n = 2 }
    rule { n = 3 }
    single { b = "higher" }
  }
}`})
		if diags.HasErrors() {
			t.Fatalf("unexpected errors:\n%s", formatDiags(loader, diags))
		}

		var rules []cty.Value
		var single *Body
		for _, block := range cfg.Instances[0].Backend.Config.Blocks {
			switch block.Type {
			case "rule":
				rules = append(rules, block.Body.Attributes["n"])
			case "single":
				single = block.Body
			}
		}
		if len(rules) != 2 || !rules[0].RawEquals(cty.NumberIntVal(2)) || !rules[1].RawEquals(cty.NumberIntVal(3)) {
			t.Errorf("rules = %#v, want n = 2 and n = 3", rules)
		}
		if single == nil {
			t.Fatal("the single block is missing")
		}
		assertValues(t, "single", map[string]cty.Value{
			"a": cty.StringVal("lower"),
			"b": cty.StringVal("higher"),
		}, single.Attributes)
	})
}

func TestVariableBlocksMergeAcrossLayers(t *testing.T) {
	cfg, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `env "dev" {}
defaults {
  variable "x" {
    type        = list(string)
    description = "X."
    nullable    = false
    value       = []
  }
}
stack "app" {
  envs = [envs.dev]
  variable "x" {
    value = ["a"]
  }
}`})
	if diags.HasErrors() {
		t.Fatalf("unexpected errors:\n%s", formatDiags(loader, diags))
	}

	x := cfg.Instances[0].Variables["x"]
	want := cty.ListVal([]cty.Value{cty.StringVal("a")})
	if !x.Type.Equals(cty.List(cty.String)) || x.Description != "X." || !x.NotNullable || !x.Value.RawEquals(want) {
		t.Errorf("x = %#v", x)
	}
}

func TestDataSourceWithNUL(t *testing.T) {
	tests := []struct {
		json string
		at   string
	}{
		{`{"tenants": [{"name": "a"}, {"name": "b\u0000"}]}`, `at ["tenants"][1]["name"]`},
		{`{"tenants": {"a\u0000b": 1}}`, `at ["tenants"]["a\u0000b"]`},
		{`"\u0000curdle-secret:token\u0000"`, "at its top level"},
	}

	for _, tt := range tests {
		t.Run(tt.at, func(t *testing.T) {
			_, diags, loader := loadSource(t, map[string]string{
				"curdle.hcl":   "data \"json\" \"tenants\" {\n  path = \"tenants.json\"\n}\n",
				"tenants.json": tt.json,
			})
			want := "The JSON file tenants.json contains a NUL character " + tt.at + "."
			if len(diags) != 1 || diags[0].Summary != "Invalid character in data source" ||
				!strings.Contains(diags[0].Detail, want) || diags[0].Subject.Start.Line != 2 {
				t.Errorf("want one error on line 2 with detail %q, got:\n%s", want, formatDiags(loader, diags))
			}
		})
	}
}

// TestValuesAreChecked covers the values that evaluation rejects after the
// static checks of opaque.go: placeholders that no mark backs, placeholders
// that a function changed in a way the syntax does not show, and values that
// cannot be written to the generated files. Each error points at the
// expression.
func TestValuesAreChecked(t *testing.T) {
	const (
		forgedSecret = `"\u0000curdle-secret:token\u0000"`
		forgedOutput = `"\u0000curdle-output:dev/database\u0001.x\u0000"`
	)

	// stack declares a stack whose block on line 2 holds body.
	stack := func(body string) string {
		return "env \"dev\" {}\nstack \"app\" {\n  envs = [envs.dev]\n  " + body + "\n}"
	}

	tests := []struct {
		name string
		src  string

		summary, detail string
		line            int
	}{
		{
			name:    "forged secret in a provider",
			src:     opaqueSource(`"a"`, `"b"`, forgedSecret),
			summary: "Invalid character in string",
			detail:  "Strings cannot contain NUL characters",
			line:    11,
		},
		{
			name:    "forged secret in the environment",
			src:     opaqueSource(`"a"`, forgedSecret, `"c"`),
			summary: "Invalid character in string",
			line:    27,
		},
		{
			name:    "forged output in an app argument",
			src:     opaqueSource(forgedOutput, `"b"`, `"c"`),
			summary: "Invalid character in string",
			line:    24,
		},
		{
			name:    "forged secret in a list in an app argument",
			src:     opaqueSource(`["a", `+forgedSecret+`]`, `"b"`, `"c"`),
			summary: "Invalid character in string",
			detail:  "In the element [1]:",
			line:    24,
		},
		{
			name:    "forged secret in params",
			src:     stack("params { p = " + forgedSecret + " }"),
			summary: "Invalid character in string",
			line:    4,
		},
		{
			name:    "forged secret in a variable",
			src:     stack("variable \"v\" { value = " + forgedSecret + " }"),
			summary: "Invalid character in string",
			line:    4,
		},
		{
			name:    "NUL from jsondecode",
			src:     opaqueSource(`jsondecode("\"\\u0000\"")`, `"b"`, `"c"`),
			summary: "Invalid character in string",
			line:    24,
		},
		{
			name:    "quoted secret in the environment",
			src:     opaqueSource(`"a"`, `format("%q", secret.token)`, `"c"`),
			summary: "Invalid use of a secret or output",
			detail:  `The format verb "%q" cannot be applied to a secret`,
			line:    27,
		},
		{
			// coalescelist moves the secret's mark onto the whole list, so
			// the element taken from it carries the mark without the
			// secret. That is rejected rather than risk a wrong reference.
			name:    "element of a list chosen from one with a secret",
			src:     opaqueSource(`"a"`, `"b"`, `coalescelist([secret.token, "p"])[1]`),
			summary: "Invalid use of a secret or output",
			detail:  "A function changed a secret",
			line:    11,
		},
		{
			// The default is checked where the type is declared, whether or
			// not a value leaves the attribute out.
			name:    "NUL in an optional default",
			src:     stack("variable \"v\" {\n    type  = object({ a = optional(string, \"x\\u0000y\") })\n    value = { a = \"z\" }\n  }"),
			summary: "Invalid character in string",
			detail:  `In the default of the optional attribute "a": Strings cannot contain NUL characters`,
			line:    5,
		},
		{
			name:    "forged secret in a nested optional default",
			src:     stack("variable \"v\" {\n    type  = list(object({ a = optional(map(string), { k = " + forgedSecret + " }) }))\n    value = [{}]\n  }"),
			summary: "Invalid character in string",
			detail:  `In the element ["k"] of the default of the optional attribute "a": Strings cannot contain NUL characters`,
			line:    5,
		},
		{
			name:    "NUL in a key of an optional default",
			src:     stack("variable \"v\" {\n    type  = object({ a = optional(map(number), { \"k\\u0000\" = 1 }) })\n    value = {}\n  }"),
			summary: "Invalid character in string",
			detail:  `In the default of the optional attribute "a": Strings cannot contain NUL characters`,
			line:    5,
		},
		{
			name: "forged secret in the label of a provider block",
			src: `env "dev" {}
required_provider "p" {
  source  = "acme/p"
  version = "1.0"
}
provider "p" {
  rule ` + forgedSecret + ` {
    a = 1
  }
}
stack "app" {
  envs      = [envs.dev]
  providers = [provider.p]
}`,
			summary: "Invalid character in string",
			detail:  `The block label "\x00curdle-secret:token\x00" contains a NUL character.`,
			line:    7,
		},
		{
			// The default is written into the generated declaration even
			// when the value sets the attribute.
			name:    "infinite optional default",
			src:     stack("variable \"v\" {\n    type  = object({ a = optional(number, 1 / 0) })\n    value = { a = 1 }\n  }"),
			summary: "Invalid value",
			detail:  `In the default of the optional attribute "a": The value of "a" is infinite`,
			line:    5,
		},
		{
			name: "NUL in the type of a backend",
			src: stack(`backend "\u0000curdle-secret:token\u0000" {
    path = "state"
  }`),
			summary: "Invalid character in string",
			detail:  "Block labels cannot contain NUL characters",
			line:    4,
		},
		{
			name: "NUL in the label of a nested backend block",
			src: stack(`backend "s3" {
    bucket = "state"
    assume_role "a\u0000b" {
      role_arn = "x"
    }
  }`),
			summary: "Invalid character in string",
			detail:  "Block labels cannot contain NUL characters",
			line:    6,
		},
		{
			name:    "infinite number in a provider",
			src:     opaqueSource(`"a"`, `"b"`, `1 / 0`),
			summary: "Invalid value",
			detail:  `The value of "value" is infinite`,
			line:    11,
		},
		{
			name:    "infinite number in params",
			src:     stack("params { p = { n = 1 / 0 } }"),
			summary: "Invalid value",
			detail:  `In the element ["n"]: The value of "p" is infinite`,
			line:    4,
		},
		{
			name:    "infinite number in a variable",
			src:     stack("variable \"v\" { value = 1 / 0 }"),
			summary: "Invalid value",
			detail:  `The value of "v" is infinite`,
			line:    4,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, diags, loader := loadSource(t, map[string]string{"curdle.hcl": tt.src})
			if len(diags) != 1 || diags[0].Summary != tt.summary || !strings.Contains(diags[0].Detail, tt.detail) ||
				diags[0].Subject == nil || diags[0].Subject.Start.Line != tt.line {
				t.Errorf("want one error %q with detail %q on line %d, got:\n%s", tt.summary, tt.detail, tt.line, formatDiags(loader, diags))
			}
		})
	}
}

func TestValuesThatKeepTheReference(t *testing.T) {
	for _, expr := range []string{
		`coalescelist([secret.token, 1])`,
		`concat([secret.token], ["p"])`,
		`{ a = [secret.token, "p"] }`,
	} {
		t.Run(expr, func(t *testing.T) {
			_, diags, loader := loadSource(t, map[string]string{"curdle.hcl": opaqueSource(`"a"`, `"b"`, expr)})
			if diags.HasErrors() {
				t.Errorf("unexpected errors:\n%s", formatDiags(loader, diags))
			}
		})
	}

	// Locals may be infinite while they are only used to compute others.
	_, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `locals {
  inf = 1 / 0
}
env "dev" {}
stack "app" {
  envs = [envs.dev]
  params {
    big = local.inf > 0
  }
}`})
	if diags.HasErrors() {
		t.Errorf("unexpected errors:\n%s", formatDiags(loader, diags))
	}
}

// TestNameClashes covers names that would collide in the generated files.
func TestNameClashes(t *testing.T) {
	// withSecret declares a provider that uses the secret token, and a stack
	// that uses the provider, with body on line 15.
	withSecret := func(provider, body string) string {
		return `env "dev" {}
secret_source "vault" { command = ["vault"] }
secret "token" {
  source = secret_source.vault
  key    = "T"
}
required_provider "p" {
  source  = "acme/p"
  version = "1.0"
}
provider "p" { ` + provider + ` }
stack "app" {
  envs      = [envs.dev]
  providers = [provider.p]
  ` + body + `
}`
	}

	tests := []struct {
		name string
		src  string

		// summary is empty for a valid configuration.
		summary, detail string
		line            int
	}{
		{
			name:    "secret named like a variable",
			src:     withSecret("value = secret.token", `variables { token = "x" }`),
			summary: "Secret named like a variable",
			detail:  `The secret "token" is used in provider configuration, where it becomes a root variable of the same name, so no variable can be named "token".`,
			line:    15,
		},
		{
			name:    "secret named like a variable block",
			src:     withSecret("value = secret.token", `variable "token" { value = "x" }`),
			summary: "Secret named like a variable",
			line:    15,
		},
		{
			name: "secret in the environment named like a variable",
			src:  withSecret("", `variables { token = "x" }`+"\n  environment { TOKEN = secret.token }"),
		},
		{
			name:    "TF_VAR_ of a provider secret",
			src:     withSecret("value = secret.token", `environment { TF_VAR_token = "x" }`),
			summary: "Conflicting environment variable",
			detail:  `The environment variable TF_VAR_token would replace the secret "token", which OpenCurdle passes to provider configuration as TF_VAR_token.`,
			line:    15,
		},
		{
			name:    "TF_WORKSPACE in the environment",
			src:     withSecret("", `environment { TF_WORKSPACE = "staging" }`),
			summary: "Unsupported environment variable",
			detail:  "TF_WORKSPACE would run the stack in another workspace, but every stack instance uses only the default workspace",
			line:    15,
		},
		{
			name: "TF_VAR_ of a secret only in the environment",
			src:  withSecret("", `environment { TF_VAR_token = secret.token }`),
		},
		{
			name:    "argument and block with the same name",
			src:     withSecret("\n  rule = [{ n = 0 }]\n  rule {\n    n = 1\n  }\n", ""),
			summary: "Argument and block with the same name",
			detail:  `"rule" is used both as an argument and as a block.`,
			line:    13,
		},
		{
			name:    "blocks with different numbers of labels",
			src:     withSecret("\n  endpoint \"eu\" {}\n  endpoint {}\n", ""),
			summary: "Inconsistent block labels",
			detail:  `Blocks of type "endpoint" are used with 1 and with 0 labels`,
			line:    13,
		},
		{
			name: "blocks with the same numbers of labels",
			src:  withSecret("\n  endpoint \"eu\" {}\n  endpoint \"us\" {}\n", ""),
		},
		{
			name: "labelled backend block of a stack that is read",
			src: `env "dev" {}
stack "db" {
  envs = [envs.dev]
  backend "local" {
    nested "x" {}
  }
}
stack "app" {
  envs  = [envs.dev]
  needs = [stacks.db]
  app {
    source = "./apps/app"
    name   = needs.db.name
  }
}`,
			summary: "Backend cannot be read",
			detail:  `The outputs read here come from a stack instance whose backend has the block "nested" with labels, at `,
			line:    13,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, diags, loader := loadSource(t, map[string]string{"curdle.hcl": tt.src})
			if tt.summary == "" {
				if diags.HasErrors() {
					t.Errorf("unexpected errors:\n%s", formatDiags(loader, diags))
				}
				return
			}
			if len(diags) != 1 || diags[0].Summary != tt.summary || !strings.Contains(diags[0].Detail, tt.detail) ||
				diags[0].Subject == nil || diags[0].Subject.Start.Line != tt.line {
				t.Errorf("want one error %q with detail %q on line %d, got:\n%s", tt.summary, tt.detail, tt.line, formatDiags(loader, diags))
			}
		})
	}
}

func TestLabelledBackendReportedOnce(t *testing.T) {
	_, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `env "dev" {}
env "prod" {}
defaults {
  backend "local" {
    nested "x" {}
  }
}
stack "db" { envs = [envs.dev, envs.prod] }
stack "app" {
  envs  = [envs.dev, envs.prod]
  needs = [stacks.db]
  app {
    source = "./apps/app"
    name   = needs.db.name
  }
}`})

	if len(diags) != 1 || diags[0].Summary != "Backend cannot be read" || diags[0].Subject.Start.Line != 14 ||
		!strings.HasSuffix(diags[0].Detail, "This happened while evaluating the stack instances dev/app and prod/app.") {
		t.Errorf("want one error on line 14 for dev/app and prod/app, got:\n%s", formatDiags(loader, diags))
	}
}

// TestDiagnosticOrder loads configurations with several errors that come from
// the elements of one map, which Go iterates in a random order, and checks
// that the errors come out in the same order on every run.
func TestDiagnosticOrder(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "reserved variable names",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  variables {
    count      = 1
    source     = 2
    for_each   = 3
    depends_on = 4
  }
}`,
			want: []string{`"count"`, `"source"`, `"for_each"`, `"depends_on"`},
		},
		{
			name: "app output attributes",
			src: `env "dev" {}
stack "app" {
  envs = [envs.dev]
  app {
    source = "./apps/app"
    outputs {
      url = { d = 1, c = 2, b = 3, a = 4 }
    }
  }
}`,
			want: []string{`"a"`, `"b"`, `"c"`, `"d"`},
		},
		{
			name: "app provider addresses",
			src: `env "dev" {}
required_provider "p" {
  source  = "acme/p"
  version = "1.0"
}
provider "p" {}
stack "app" {
  envs      = [envs.dev]
  providers = [provider.p]
  app {
    source    = "./apps/app"
    providers = { "d d" = provider.p, "c c" = provider.p, "b b" = provider.p, "a a" = provider.p }
  }
}`,
			want: []string{`"a a"`, `"b b"`, `"c c"`, `"d d"`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Go randomises map iteration on every loop, so a few runs
			// would almost certainly catch an order that depends on it.
			for range 10 {
				_, diags, loader := loadSource(t, map[string]string{"curdle.hcl": tt.src})
				if len(diags) != len(tt.want) {
					t.Fatalf("want %d errors, got:\n%s", len(tt.want), formatDiags(loader, diags))
				}
				for i, want := range tt.want {
					if !strings.Contains(diags[i].Detail, want) {
						t.Fatalf("error %d does not mention %s:\n%s", i, want, formatDiags(loader, diags))
					}
				}
			}
		})
	}
}

// TestIndependentErrorsReportedTogether checks that a mistake does not hide
// others that do not depend on it, so that one run reports them all.
func TestIndependentErrorsReportedTogether(t *testing.T) {
	t.Run("local values", func(t *testing.T) {
		_, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `locals {
  a = 1 + "x"
  b = local.a + 1
  c = upper(1, 2)
  d = "fine"
}`})
		if len(diags) != 2 || diags[0].Subject.Start.Line != 2 || diags[1].Subject.Start.Line != 4 {
			t.Errorf("want errors on lines 2 and 4 only, got:\n%s", formatDiags(loader, diags))
		}
	})

	t.Run("tool block", func(t *testing.T) {
		_, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `opentofu {
  plugin_cache_dir = 1 + "x"
  lock_platforms   = ["linux"]
}`})
		if len(diags) != 2 || diags[0].Subject.Start.Line != 2 || diags[1].Summary != "Invalid platform" {
			t.Errorf("want errors about plugin_cache_dir and the platform, got:\n%s", formatDiags(loader, diags))
		}
	})
}

func TestNullAppVersionDropsLowerVersion(t *testing.T) {
	cfg, diags, loader := loadSource(t, map[string]string{"curdle.hcl": `env "dev" {}
defaults {
  app {
    source  = "acme/vendor/null"
    version = "1.0.0"
  }
}
stack "registry" { envs = [envs.dev] }
stack "local" {
  envs = [envs.dev]
  app {
    source  = "./apps/x"
    version = null
  }
}`})
	if diags.HasErrors() {
		t.Fatalf("unexpected errors:\n%s", formatDiags(loader, diags))
	}
	if got := cfg.Instances[0].App.Version; got != "1.0.0" {
		t.Errorf("registry app version = %q, want 1.0.0", got)
	}
	if app := cfg.Instances[1].App; !app.Local || app.Version != "" {
		t.Errorf("local app = %+v, want a local source without a version", app)
	}
}
