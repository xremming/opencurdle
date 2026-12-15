---
title: Configuration
description: Every block and argument of the opencurdle configuration language.
---

A configuration is a folder of `.hcl` files. opencurdle reads every `.hcl`
file directly in the folder, not in subfolders, and treats them as one
configuration. How you split blocks between files is up to you.

Names of envs, stacks, providers, secret sources, secrets and data sources
must start with a letter or an underscore and contain only letters, digits,
underscores and dashes.

## Top level

| Block or argument | Count | Description |
|---|---|---|
| [`stacks_dir`](#stacks_dir) | optional | Where stack folders are generated. |
| [`opentofu`](#opentofu) | at most one | The required OpenTofu version. |
| [`data "json" "<name>"`](#data) | any | A JSON file to read. |
| [`locals`](#locals) | any | Values derived from data and other locals. |
| [`defaults`](#defaults) | at most one | The lowest layer of every stack instance. |
| [`env "<id>"`](#env) | any | A deployment target. |
| [`provider "<name>"`](#provider) | any | A provider stacks can use. |
| [`secret_source "<name>"`](#secret_source) | any | A command that reads secrets. |
| [`secret "<name>"`](#secret) | any | A secret read from a secret source. |
| [`stack "<name>"`](#stack) | any | A piece of infrastructure deployed to envs. |

### stacks_dir

```hcl
stacks_dir = "generated"
```

The folder that stack folders are generated into, relative to the file that
sets it. Defaults to `stacks` next to the configuration.

### opentofu

```hcl
opentofu {
  version = "~> 1.12"
}
```

| Argument | Description |
|---|---|
| `version` | Optional. A version constraint, written as `terraform.required_version`. Cannot reference any names. |

### data

```hcl
data "json" "tenants" {
  path = "data/tenants.json"
}
```

Reads a JSON file, relative to the file that declares the data source. The
content is available as `data.json.<name>`; JSON objects become objects and
arrays become tuples. `json` is the only type.

| Argument | Description |
|---|---|
| `path` | Required. Cannot reference any names. |

### locals

```hcl
locals {
  state_bucket = "acme-tofu-state"
  tenant_ids   = sort([for t in data.json.tenants.tenants : t.id])
}
```

Named values for use as `local.<name>` everywhere except the `opentofu`
block and data sources. Locals can refer to data
sources and to other locals, in any order, but not in a cycle. A name can be
defined only once across all `locals` blocks.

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

### provider

```hcl
provider "google" {
  source  = "hashicorp/google"
  version = "~> 7.22"

  config {
    project = params.cloud_project
  }

  environment = {
    GOOGLE_IMPERSONATE_SERVICE_ACCOUNT = "tofu@acme-shared.iam.gserviceaccount.com"
  }
}
```

| Argument or block | Description |
|---|---|
| `source` | Required. The provider's source address. |
| `version` | Required. A version constraint. |
| `config { }` | Optional. The provider configuration, free-form, evaluated per stack instance. Can use secrets. |
| `environment` | Optional. A map of environment variables to set when OpenTofu runs, evaluated per stack instance. Can use secrets. Never written to files. |

See [Providers and secrets](/concepts/providers-and-secrets/).

### secret_source

```hcl
secret_source "pass" {
  command = ["pass", "show", "acme/$KEY"]
}
```

| Argument | Description |
|---|---|
| `command` | Required. A non-empty list of strings: the command and its arguments. `$KEY` in any argument is replaced with the secret's key. The command runs without a shell, and its standard output, without a trailing newline, is the secret. |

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
| `providers` | `[]` | Providers the instance uses, as `provider.<name>`. |
| `parallelism` | `true` | `false` runs `tofu plan` and `tofu apply` with `-parallelism=1`. |
| `include_with_dependents` | `false` | Select this instance whenever a selected instance depends on it. See [Selecting instances](/concepts/dependencies/#selecting-instances). |
| `params { }` | | Values for use as `params.<name>`. |
| `labels { }` | | String values for use as `stack.labels`. |
| `variables { }` | | Root variables with inferred types. |
| [`variable "<name>" { }`](#variable) | | A root variable with an explicit type or settings. |
| [`backend "<type>" { }`](#backend) | | The state backend. |
| [`app { }`](#app) | | Optional. The module the instance calls. Without one, the stack's resources are [written in its folder](/concepts/stack-files/). |

### dir

```hcl
dir = "${env.id}_${stack.name}"
```

The folder of the instance's generated files, relative to the stacks folder.
It must stay inside the stacks folder, and no two instances can share one.
Forward slashes create nested folders on every platform.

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
values must be strings. See [Params, labels and
variables](/concepts/params-labels-variables/).

### variable

```hcl
variable "tenants" {
  type        = map(object({ name = string }))
  description = "Every tenant, keyed by ID."
  sensitive   = false
  value       = local.tenants
}
```

| Argument | Description |
|---|---|
| `value` | Required, from any layer. The value is converted to `type`. |
| `type` | Optional. An OpenTofu type constraint. Inferred from the value when omitted. |
| `description` | Optional. |
| `sensitive` | Optional. Marks the variable as sensitive. |

A name cannot be set in both a `variables` block and a `variable` block, and
cannot be an OpenTofu module meta-argument.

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

### app

```hcl
app {
  source  = "./apps/api"
  version = "1.2.0"

  hostname = "api.${params.domain}"

  outputs {
    url = "The public URL of the API."
  }
}
```

| Argument or block | Description |
|---|---|
| `source` | Required, from any layer. A local path starting with `./` or `../`, resolved against the file that sets it, or any other module source. |
| `version` | Optional. The module version, for registry sources. |
| `outputs { }` | Optional. App outputs to re-export, each with a description. |
| any other attribute | An argument of the module. |

See [Apps](/concepts/apps/).
