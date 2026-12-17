---
title: Configuration
description: Every block and argument of the OpenCurdle configuration language.
---

A configuration is a folder of `.hcl` files. OpenCurdle reads every `.hcl`
file directly in the folder, not in subfolders, and treats them as one
configuration. How you split blocks between files is up to you.

Files whose name starts with a dot are skipped, so other tools' configuration
in the same folder, such as TFLint's `.tflint.hcl`, is neither read nor
formatted. Other tools' `.hcl` files without a dot, such as Terragrunt's
`terragrunt.hcl` or Packer's `.pkr.hcl` files, are read and fail with errors
about unexpected blocks. Keep the configuration in a folder of its own
instead, and point to it with a [`.curdle` file](/reference/cli/#finding-the-configuration)
at the repository root.

Names of envs, stacks, providers, secret sources, secrets and data sources
must start with a letter or an underscore and contain only letters, digits,
underscores and dashes.

## Top level

| Block or argument | Count | Description |
|---|---|---|
| [`stacks_dir`](#stacks_dir) | optional | Where stack folders are generated. |
| [`opentofu`](#opentofu) | at most one | Runs the stacks with OpenTofu, the default. |
| [`terraform`](#terraform) | at most one | Runs the stacks with Terraform instead. |
| [`data "json" "<name>"`](#data) | any | A JSON file to read. |
| [`locals`](#locals) | any | Values derived from data and other locals. |
| [`defaults`](#defaults) | at most one | The lowest layer of every stack instance. |
| [`env "<id>"`](#env) | any | A deployment target. |
| [`required_provider "<name>"`](#required_provider) | any | A provider's source and version. |
| [`provider "<name>"`](#provider) | any | A configuration of a provider. |
| [`secret_source "<name>"`](#secret_source) | any | A command that reads secrets. |
| [`secret "<name>"`](#secret) | any | A secret read from a secret source. |
| [`stack "<name>"`](#stack) | any | A piece of infrastructure deployed to envs. |

### stacks_dir

```hcl
stacks_dir = "generated"
```

The folder that stack folders are generated into, relative to the file that
sets it. Defaults to `stacks` next to the configuration. An absolute path is
an error, because the [generated files](/reference/generated-files/#same-output-everywhere)
would then depend on where the repository is checked out.

The path can use `..` to reach any folder of the repository that holds the
configuration, the nearest folder up from it with a `.git` entry, but not to
leave it, since the result would depend on what is checked out next to the
repository. Outside a repository, such as in a copy without the `.git`
folder, there is nothing to leave, so `..` is not limited. Data source paths
follow the same rules.

### opentofu

```hcl
opentofu {
  version          = "~> 1.12"
  plugin_cache_dir = "../.cache/providers"
  lock_platforms   = ["linux_amd64", "darwin_arm64"]
}
```

| Argument | Description |
|---|---|
| `version` | Optional. A version constraint, written as `terraform.required_version`. Cannot reference any names. |
| `plugin_cache_dir` | Optional. The [provider plugin cache](/reference/cli/#provider-plugin-cache) that `init`, `plan` and `apply` give OpenTofu, relative to the file that sets it. Unlike other paths, it can be absolute or start with `~/` for your home folder, as in `"~/.terraform.d/plugin-cache"`, because the cache never changes the generated files. Defaults to `.terraform/plugin-cache` in the stacks folder; `""` turns the cache off. Cannot reference any names. |
| `lock_platforms` | Optional. The platforms, such as `linux_amd64` or `darwin_arm64`, that [`curdle providers lock`](/reference/cli/#providers-lock) records provider checksums for. Cannot reference any names. |

The block is optional: without an `opentofu` or a `terraform` block,
OpenCurdle runs OpenTofu and generates no version constraint.

### terraform

```hcl
terraform {
  version = "~> 1.12"
}
```

Makes `init`, `plan` and `apply` run Terraform instead of OpenTofu. It takes
the same arguments as the [`opentofu` block](#opentofu), and a configuration
can have only one of the two.

Only the tool that runs the stacks changes: the generated files are the same
and work with both. Provider sources without a registry host, such as
`hashicorp/aws`, resolve against each tool's own registry, and a provider or
feature that only one of the tools has works only with that tool.

### data

```hcl
data "json" "tenants" {
  path = "data/tenants.json"
}
```

Reads a JSON file, relative to the file that declares the data source. The
content is available as `data.json.<name>`; JSON objects become objects and
arrays become tuples. `json` is the only type. A string or key in the file
cannot contain a NUL character (`\u0000`), which OpenCurdle uses to stand for
secrets and outputs of other stacks.

| Argument | Description |
|---|---|
| `path` | Required. A path relative to the file that declares the data source. An absolute path, or one that leaves the repository, is an error, as for [`stacks_dir`](#stacks_dir). Cannot reference any names. |

### locals

```hcl
locals {
  state_bucket = "acme-tofu-state"
  tenant_ids   = sort([for t in data.json.tenants.tenants : t.id])
}
```

Named values for use as `local.<name>` everywhere except the `opentofu`
block and data sources. Locals can refer to data
sources and to other locals, in any order, but not in a cycle. A local
refers to another one by name, as in `local.name` or `local["name"]`: `local`
as a whole, or with a computed key, is only available outside `locals`. A
name can be defined only once across all `locals` blocks.

### defaults

```hcl
defaults {
  dir = "${env.id}_${stack.name}"
}
```

A [layer](#layer-settings) that applies to every stack instance.

### env

```hcl
env "prod" {
  name        = "Production"
  description = "Customer-facing infrastructure."
  after       = [envs.staging]

  params {
    cloud_project = "acme-prod"
  }
}
```

| Argument | Description |
|---|---|
| `name` | Optional. A display name. Defaults to the env's ID. |
| `description` | Optional. Free text. |
| `after` | Optional. A list of envs, as `envs.<id>`, whose stack instances run before this env's. See [Env order](/concepts/dependencies/#env-order). |

Everything else in the block is a [layer](#layer-settings) for the env's
stack instances.

### required_provider

```hcl
required_provider "google" {
  source  = "hashicorp/google"
  version = "~> 7.22"
}

required_provider "google_v6" {
  name    = "google"
  source  = "hashicorp/google"
  version = "~> 6.0"
}
```

| Argument | Description |
|---|---|
| `name` | Optional. The provider's local name in OpenTofu. Defaults to the label. |
| `source` | Required. The provider's source address. |
| `version` | Required. A version constraint. |

A provider configuration that a stack lists brings in the required provider
with the same label. Stacks list other ones in `required_providers`, as
`required_provider.<label>`, which replaces the implicit one with the same
local name. A stack can list only one required provider per local name. See [Required
providers](/concepts/providers-and-secrets/#required-providers).

### provider

```hcl
provider "google" {
  project = params.cloud_project
}

provider "google" {
  alias   = "shared"
  project = "acme-shared"
}
```

A configuration of a provider, written as in OpenTofu and evaluated per
stack instance. It can use secrets.

| Argument | Description |
|---|---|
| `alias` | Optional. A literal name for an additional configuration, referenced as `provider.<name>.<alias>`. Cannot be `alias` or `name`. |
| everything else | The provider configuration, written into the generated `provider` block. |

`source`, `version`, `count`, `depends_on` and `for_each` are errors, and so
are `dynamic` blocks, here and in backends; set the block type to a list of
objects instead. Each provider has at most one configuration without an
alias. See [Providers and
secrets](/concepts/providers-and-secrets/#provider-configurations).

### secret_source

```hcl
secret_source "pass" {
  command = ["pass", "show", "acme/$KEY"]
}
```

| Argument | Description |
|---|---|
| `command` | Required. A non-empty list of strings: the command and its arguments. The first element, the program to run, cannot be empty. `$KEY` in any argument is replaced with the secret's key. The command runs without a shell, and its standard output, without a trailing newline, is the secret. |

A command with a path, such as `./scripts/get-secret.sh`, is relative to the
file that declares the secret source, like the other paths in the
configuration, so the same script runs wherever `curdle` is started, also with
`--dir` or from a subfolder. A bare name, such as `pass`, is looked up in
`PATH`. Since there is no shell to expand it, OpenCurdle expands a leading
`~/` in the command to your home folder itself, as in `~/bin/get-secret`, like
in [`plugin_cache_dir`](#opentofu); `~user` is an error. Only the command is
resolved: arguments reach it as they are, `~` included, and it runs in the
working directory of `curdle`.

### secret

```hcl
secret "cloudflare_token" {
  source = secret_source.pass
  key    = "cloudflare/api-token"
}
```

| Argument | Description |
|---|---|
| `source` | Required. A secret source, as `secret_source.<name>`. |
| `key` | Required. The key to read. Evaluated per stack instance, so it can depend on `env` or `params`. |

A secret cannot be named like an OpenTofu module meta-argument (`count`,
`depends_on`, `for_each`, `lifecycle`, `locals`, `providers`, `source`,
`version`), because secrets in provider configuration become variables.

### stack

```hcl
stack "database" {
  envs = [envs.dev, envs.prod]

  app {
    source = "./apps/database"
  }

  override "prod" {
    parallelism = false
  }
}
```

| Argument or block | Description |
|---|---|
| `envs` | Required. A non-empty list of envs, as `envs.<id>`, that the stack is deployed to. |
| `override "<env>" { }` | Optional, one per env. A [layer](#layer-settings) for the stack's instance in that env. The env must be in `envs`. |

Everything else in the block is a [layer](#layer-settings) for the stack's
instances.

## Layer settings

`defaults`, `env` blocks, `stack` blocks and `override` blocks all accept the
following settings. They [merge](/concepts/layers/) in that order for each
stack instance.

| Setting | Default | Description |
|---|---|---|
| [`dir`](#dir) | `"<env>/<stack>"` | The instance's folder inside the stacks folder. |
| [`needs`](#needs) | `[]` | Stack instances this instance depends on. |
| `providers` | `[]` | Provider configurations the instance uses, as `provider.<name>` or `provider.<name>.<alias>`. |
| `required_providers` | `[]` | Required providers to add, as `required_provider.<name>`, besides those named like the configurations in `providers`. One with the same local name as a configuration replaces its implicit one. |
| `parallelism` | `true` | `false` runs `tofu plan` and `tofu apply` with `-parallelism=1`. |
| `include_with_dependents` | `false` | Select this instance whenever a selected instance depends on it. See [Selecting instances](/concepts/dependencies/#selecting-instances). |
| `params { }` | | Values for use as `params.<name>`. |
| `labels { }` | | String values for use as `stack.labels`. |
| `environment { }` | | Environment variables for the instance's OpenTofu commands. Can use secrets. Never written to files. `TF_WORKSPACE` is not allowed; see [Envs, not workspaces](/concepts/envs-and-stacks/#envs-not-workspaces). See [Secrets in environment variables](/concepts/providers-and-secrets/#secrets-in-environment-variables). |
| `variables { }` | | Root variables with inferred types. |
| [`variable "<name>" { }`](#variable) | | A root variable with an explicit type or settings. |
| [`backend "<type>" { }`](#backend) | | The state backend. |
| [`app { }`](#app) | | Optional. The module the instance calls. Without one, the stack's resources are [written in its folder](/concepts/stack-files/). |

### dir

```hcl
dir = "${env.id}_${stack.name}"
```

The folder of the instance's generated files, relative to the stacks folder.
Forward slashes create nested folders on every platform. The folder must be
inside the stacks folder, and not the stacks folder itself. No two instances
can share a folder, and no instance's folder can be inside another's, because
a stack folder also holds the stack's hand-written files and OpenTofu's data.

The rules are the same on every platform, so that a configuration generates
the same layout on any machine and every platform can check it out:

- Folders that differ only in case count as the same folder, because they
  are one folder on the default file systems of macOS and Windows. A folder
  that keeps its old case after a rename is still the stack's folder, and
  [`generate`](/reference/cli/#generate) warns that it needs renaming.
- No part of the path can start with a dot. Such folders, like OpenTofu's
  `.terraform`, belong to other tools, and OpenCurdle skips them when it
  [looks for leftover stack folders](/reference/cli/#check).
- Backslashes, control characters and `<>:"|?*` are errors, and so are
  parts that end with a dot or a space, or that Windows reserves for
  devices, such as `con`, `nul` or `com1`, with or without an extension.
  This applies to the default folder too, so an env or a stack named `nul`
  needs another `dir`.

### needs

```hcl
needs = [stacks.network, envs.global.stacks.dns]
```

A list of stack instances: `stacks.<name>` for one in the same env, or
`envs.<id>.stacks.<name>` for one in any env. See
[Dependencies](/concepts/dependencies/).

### params, labels and variables

```hcl
params {
  cloud_project = "acme-prod"
}

labels {
  team = "data"
}

variables {
  region = "europe-west1"
}
```

Blocks of attributes that merge attribute by attribute across layers. Label
values must be strings. An attribute of `variables` is short for a
[`variable`](#variable) block that sets only `value`, and merges with
`variable` blocks of the same name in other layers. See [Params, labels and
variables](/concepts/params-labels-variables/).

### variable

```hcl
variable "tenants" {
  type        = map(object({ name = string }))
  description = "Every tenant, keyed by ID."
  sensitive   = false
  nullable    = false
  value       = local.tenants
}
```

| Argument | Description |
|---|---|
| `value` | Required, from any layer, including as an attribute of a `variables` block. The value is converted to `type`. |
| `type` | Optional. An OpenTofu type constraint, including optional object attributes with `optional(T)` or `optional(T, default)`. Inferred from the value when omitted. |
| `description` | Optional. |
| `sensitive` | Optional. Marks the variable as sensitive, so that OpenTofu hides its value in plans and output. The value is still written in plain text to the stack's `variables.auto.tfvars.json` and shown by `curdle inspect` and `curdle explain`; credentials belong in a [secret](/concepts/providers-and-secrets/) instead. |
| `nullable` | Optional. With `false`, the variable cannot be null, as in OpenTofu, so a hand-written `.tf` file can use it without checking for null. Defaults to `true`, which is not written into the declaration. Since the declaration has no default, a `null` value with `nullable = false` is an error. |

A layer cannot set a name in both a `variables` block and a `variable` block,
but different layers can. A name cannot be an OpenTofu module meta-argument.

Optional attributes work as in OpenTofu. The generated declaration keeps the
type as written, `optional(...)` modifiers and defaults included, and the
value in the variables file has the defaults applied:

```hcl
variable "maintenance" {
  type  = object({ day = string, hour = optional(number, 3), notify = optional(list(string)) })
  value = { day = "sunday" }
}
```

writes `{"day": "sunday", "hour": 3, "notify": null}` into
`variables.auto.tfvars.json`.

### backend

```hcl
backend "gcs" {
  bucket = "acme-tofu-state"
  prefix = "${env.id}_${stack.name}"
}
```

The state backend, free-form, written as `terraform.backend`. A higher
layer's backend of the same type merges into the lower one; one of a
different type replaces it. A layer can hold only one backend. Without a
backend, OpenTofu keeps state locally in the stack folder.

The settings' values cannot contain `${` or `%{`, written `$${` and `%%{` in
HCL. OpenTofu reads backend settings as templates, but Terraform reads them
literally, so no generated file could give both tools the same value.

### app

```hcl
app {
  source  = "./apps/api"
  version = "1.2.0"

  hostname = "api.${params.domain}"

  outputs {
    url      = "The public URL of the API."
    password = { description = "The admin password.", sensitive = true }
  }
}
```

| Argument or block | Description |
|---|---|
| `source` | Required, from any layer. A local path starting with `./` or `../`, resolved against the file that sets it, or any other module source. |
| `version` | Optional. The module version, for registry sources. A version with a local source is an error, because OpenTofu accepts none; `null` drops a version that a lower layer set. |
| `providers` | Optional. A map from provider addresses in the module, such as `"aws.src"`, to providers of the stack, such as `provider.aws.us_east_1`. Without it, or with `null`, a stack that uses aliases passes them under their own addresses. See [Passing aliases to the app](/concepts/providers-and-secrets/#passing-aliases-to-the-app). |
| `unset` | Optional. A list of module arguments and outputs, by name, that lower layers set and this layer drops. A name that no lower layer sets, or that the same block sets, is an error. See [Arguments](/concepts/apps/#arguments). |
| `outputs { }` | Optional. App outputs to re-export, each with a description, or with an object with the optional attributes `description` and `sensitive`. A layer replaces an output's whole entry. See [Outputs](/concepts/apps/#outputs). |
| any other attribute | An argument of the module. |

See [Apps](/concepts/apps/).
