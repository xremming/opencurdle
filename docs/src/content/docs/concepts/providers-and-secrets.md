---
title: Providers and secrets
description: Require providers, configure them per stack instance, and pass secrets without writing them to files.
---

## Providers

As in OpenTofu, a provider has two parts, declared separately at the top
level:

- A **required provider** says which provider and which versions: its source
  and version constraint.
- A **provider** block is a configuration of the provider: its region,
  project, credentials and so on.

Stacks list the configurations they use, and each brings the required
provider of the same name with it:

```hcl
required_provider "google" {
  source  = "hashicorp/google"
  version = "~> 7.22"
}

provider "google" {
  project        = params.cloud_project
  region         = params.region
  default_labels = stack.labels
}

stack "network" {
  envs      = [envs.dev, envs.prod]
  providers = [provider.google]
}
```

The generated folder of `network` contains the `google` provider block and
the `google` entry of `required_providers`.

## Required providers

`source` and `version` are both required. A required provider's label is its
local name in OpenTofu, the name that provider blocks and resources use, such
as `google` for `google_compute_network`.

A stack's generated `required_providers` contains, for every provider
configuration it lists, the required provider with the same label. Its
`required_providers` setting lists more of them, for two purposes:

- to require a provider that no configuration brings in, such as one that
  the stack's own `.tf` files configure (see [Stack
  files](/concepts/stack-files/));
- to require a different version, as described below, which replaces the
  required provider with the same local name.

```hcl
stack "dns" {
  envs               = [envs.global]
  required_providers = [required_provider.cloudflare]
}
```

`required_providers` is a [layer](/concepts/layers/) setting, so it can be
set in `defaults` or per env. Like other lists, a higher layer replaces it as
a whole.

### Several versions of a provider

OpenTofu installs one version of each provider for a whole configuration, so
a stack can require only one version of a provider. Different stacks can
require different versions, for example while migrating to a new major
version one stack at a time.

`name` sets the local name when it differs from the label, so that two
required providers can stand for two versions of one provider:

```hcl
required_provider "aws" {
  source  = "hashicorp/aws"
  version = "~> 6.0"
}

# For stacks that have not been migrated yet.
required_provider "aws_v5" {
  name    = "aws"
  source  = "hashicorp/aws"
  version = "~> 5.0"
}

stack "queue" {
  envs               = [envs.prod]
  providers          = [provider.aws]
  required_providers = [required_provider.aws_v5]
}
```

`provider.aws` brings in `required_provider.aws` everywhere except in
`queue`, which lists `aws_v5` instead. Both have the local name `aws`, so the
same `provider "aws"` configuration, app and `.tf` files work with either.
Listing both in one stack is an error.

## Provider configurations

A provider block is written as in OpenTofu: everything in it is the
provider's configuration, including nested blocks, and is written into the
generated `provider` block. It takes no `source` or `version`; those belong
to required providers.

The configuration is evaluated **for each stack instance**, so it can use
`params`, `env`, `stack` and `stack.labels`. That is how one provider
declaration serves every env. The declaration itself is not a
[layer](/concepts/layers/): envs and stacks cannot change it, and differences
between instances come only from the expressions in it. `providers` in a
stack is a layer setting, so it can differ per env.

`dynamic` blocks are not expanded, and are an error. To compute nested
blocks, set the block type as an argument to a list of objects, one for each
block. The generated file is JSON, in which OpenTofu reads such a list as
blocks:

```hcl
provider "aws" {
  region      = "eu-north-1"
  assume_role = [for arn in local.role_arns : { role_arn = arn }]
}
```

## Aliases

Some stacks need more than one configuration of a provider: an AWS stack
that also needs `us-east-1` for certificates, or a GCP stack that writes to
a second project. As in OpenTofu, a provider block with an `alias` argument
is an additional configuration:

```hcl
provider "aws" {
  region = "eu-north-1"
}

provider "aws" {
  alias  = "us_east_1"
  region = "us-east-1"
}

stack "cdn" {
  envs      = [envs.dev, envs.prod]
  providers = [provider.aws, provider.aws.us_east_1]
}
```

- An alias is referenced as `provider.<name>.<alias>`, such as
  `provider.aws.us_east_1`, and listed in a stack's `providers` like any
  other configuration.
- The configuration without an alias, the default one, is optional. A stack
  can list aliases without it.
- An alias does not inherit anything from the default configuration.
- `alias` must be a literal string. Aliases cannot be named `alias` or
  `name`, which are attributes of `provider.<name>`.

The generated configuration contains both provider blocks, the alias with
its `alias` argument:

```json
"provider": {
  "aws": [
    {
      "region": "eu-north-1"
    },
    {
      "alias": "us_east_1",
      "region": "us-east-1"
    }
  ]
}
```

### Passing aliases to the app

OpenTofu never passes aliased configurations to a module by itself. When a
stack lists aliases, OpenCurdle passes them to its [app](/concepts/apps/)
under their own addresses, and the app keeps inheriting the default
configurations:

```json
"module": {
  "app": {
    "providers": {
      "aws.us_east_1": "aws.us_east_1"
    },
    "source": "../../apps/cdn"
  }
}
```

The app declares the aliases it expects in its `required_providers`:

```hcl
terraform {
  required_providers {
    aws = {
      source                = "hashicorp/aws"
      configuration_aliases = [aws.us_east_1]
    }
  }
}
```

When the app expects other names, set the app's `providers` map yourself. As
in OpenTofu, the keys are addresses in the app and the values are providers of
the stack. The map replaces the automatic one, and OpenTofu's rules for module
`providers` apply to it: list every configuration the app needs, default ones
included:

```hcl
app {
  source = "./apps/tunnel"

  providers = {
    "aws.src" = provider.aws
    "aws.dst" = provider.aws.us_east_1
  }
}
```

A stack without aliases passes nothing, so its app inherits the default
configurations, as OpenTofu modules do. Like other app settings, the map
merges across [layers](/concepts/layers/) as a whole; `providers = null` in a
higher layer returns to the automatic behaviour.

### Choosing providers per env

A provider with aliases has an attribute for each of them, so references to
providers with different aliases have different types. A conditional such as
`env.id == "prod" ? [provider.aws] : [provider.google]` fails when only one
of them has aliases, and choosing between a default configuration and an
alias with a conditional always fails. Set `providers` in an
[override](/concepts/layers/) instead, which is the usual way to vary a
setting by env:

```hcl
stack "cdn" {
  envs      = [envs.dev, envs.prod]
  providers = [provider.aws]

  override "prod" {
    providers = [provider.aws, provider.aws.us_east_1]
  }
}
```

## Secrets

Credentials should not end up in generated files, which are committed. A
**secret source** is a command that prints a secret, and a **secret** names a
key to read from it:

```hcl
secret_source "pass" {
  command = ["pass", "show", "acme/$KEY"]
}

secret "identity_admin_password" {
  source = secret_source.pass
  key    = "identity/${env.id}/admin-password"
}
```

`$KEY` in the command is replaced with the secret's key. The command runs
directly, without a shell, and its standard output, without the trailing
newline, is the value. A path to the program is relative to the file that
declares the secret source, and a leading `~/` stands for your home folder;
see [`secret_source`](/reference/configuration/#secret_source). It can prompt
on the terminal, for example to unlock a password store.

The key is evaluated per instance, so one secret can have a different value in
every env.

Secrets can only be used in two places: provider configurations and
`environment` blocks.

### Secrets in provider configuration

```hcl
provider "keycloak" {
  url       = "https://auth.${params.domain}"
  client_id = "admin-cli"
  password  = secret.identity_admin_password
}
```

The generated configuration refers to a variable instead of the value, and
declares that variable as sensitive:

```json
"provider": {
  "keycloak": [
    {
      "client_id": "admin-cli",
      "password": "${var.identity_admin_password}",
      "url": "https://auth.example.com"
    }
  ]
}
```

When OpenCurdle runs OpenTofu, it reads the secret and passes it as
`TF_VAR_identity_admin_password`.

Since the secret becomes a root variable, a stack whose provider
configuration uses it cannot have a [variable](/concepts/params-labels-variables/#variables)
of the same name, and its `environment` block cannot set
`TF_VAR_identity_admin_password`, which would replace the secret.

### Secrets in environment variables

Many providers read their credentials from environment variables. The
`environment` block of a [layer](/concepts/layers/) sets environment
variables for every OpenTofu command of a stack instance:

```hcl
stack "dns" {
  envs      = [envs.global]
  providers = [provider.cloudflare]

  environment {
    CLOUDFLARE_API_TOKEN = secret.cloudflare_token
  }
}
```

Nothing about this appears in the generated files. OpenCurdle sets
`CLOUDFLARE_API_TOKEN` on the OpenTofu process. Like `labels`, `environment`
blocks merge key by key across layers, so `defaults` can set a variable for
every stack. Environment variables also reach providers that a stack's own
`.tf` files configure.

### How secrets are used

A secret can be inserted into a string, such as `"Bearer ${secret.token}"`,
but not changed by a function, compared or converted to another type: its
value is not known when the files are generated. [Secrets and
outputs](/reference/expressions/#secrets-and-outputs) lists what can be done
with one.

### When secrets are read

Secrets are read **before** OpenTofu starts, so a missing secret fails the
run before anything changes. Each secret source and key is read once per run.
Which secrets are read depends on the command:

| Command | Reads |
|---|---|
| `plan`, `apply` | Every secret the selected instances use. |
| `init` | Only the secrets of `environment` blocks, which can carry backend credentials or registry tokens. `tofu init` never configures providers, so their secrets are not needed. |
| `init --backend=false` | None. Environment variables that use secrets are not set, and a note names them. |
| `force-unlock` | Only the secrets of `environment` blocks, as for `init`, since releasing a lock needs the backend's credentials. |
| `providers lock` | None, as for `init --backend=false`. |
| Every other command | None. |

Values already in your environment win, which is how CI passes its own
secrets:

- If `TF_VAR_<secret>` is set, it is used wherever that secret appears, in
  provider configuration and in environment variables, and the secret is not
  read.
- If an environment variable from an `environment` block, such as
  `CLOUDFLARE_API_TOKEN`, is already set, OpenCurdle leaves it alone and does
  not read the secrets in it.

OpenCurdle warns once per run, on standard error, naming each variable it
takes from your environment instead of the configuration, and each instance
it does so for. A variable already set to the value the configuration gives
it, without secrets, changes nothing and is not named.

:::caution
A variable exported in your shell for another purpose wins over every stack
of the run, in every env. Say each env picks its cloud account through its
`environment` block:

```hcl
defaults {
  environment {
    AWS_PROFILE = env.id
  }
}
```

With `AWS_PROFILE=prod` still exported from earlier work, `curdle apply dev/`
runs the dev stacks, and their backends, against the prod account. Read the
warning, and unset such variables, or run OpenCurdle from a clean shell.

The same goes for `TF_VAR_<secret>`: one value stands in for the secret in
every instance of the run, even when its `key` differs per env, such as
`key = "identity/${env.id}/admin-password"`. OpenCurdle warns separately when
that happens. Set such a variable only for runs of a single env.
:::

### Running without OpenCurdle

A generated folder works with plain `tofu`, but then you provide what
OpenCurdle would have: the `TF_VAR_<secret>` variables for secrets in provider
configuration, and the variables of `environment` blocks.

```bash
export TF_VAR_identity_admin_password="$(pass show acme/identity/prod/admin-password)"
tofu plan
```
