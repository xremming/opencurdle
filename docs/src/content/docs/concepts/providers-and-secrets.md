---
title: Providers and secrets
description: Declare providers once, configure them per stack instance, and pass secrets without writing them to files.
---

## Providers

A provider is declared once at the top level, and stacks list the providers
they use:

```hcl
provider "google" {
  source  = "hashicorp/google"
  version = "~> 7.22"

  config {
    project        = params.cloud_project
    region         = params.region
    default_labels = stack.labels
  }
}

stack "network" {
  envs      = [envs.dev, envs.prod]
  providers = [provider.google]
}
```

- `source` and `version` are required. They become the provider's entry in
  `required_providers`.
- The `config` block is the provider's configuration, written into the
  generated `provider` block. It is free-form: anything the provider accepts,
  including nested blocks.
- `environment` is a map of environment variables that opencurdle sets when it
  runs OpenTofu for an instance that uses the provider. It is never written to
  the generated files.

`config` and `environment` are evaluated **for each stack instance**, so they
can use `params`, `env`, `stack` and `stack.labels`. That is how one provider
declaration serves every env.

The provider declaration itself is not a [layer](/concepts/layers/): envs and
stacks cannot change it, and differences between instances come only from the
expressions in it. `providers` in a stack is a layer setting, so it can differ
per env.

:::note
Each stack instance has one configuration per provider. Provider aliases are
not supported yet.
:::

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
newline, is the value. It can prompt on the terminal, for example to unlock a
password store.

The key is evaluated per instance, so one secret can have a different value in
every env.

Secrets can only be used in two places: provider `config` and provider
`environment`.

### Secrets in provider configuration

```hcl
provider "keycloak" {
  source  = "keycloak/keycloak"
  version = "~> 5.10"

  config {
    url       = "https://auth.${params.domain}"
    client_id = "admin-cli"
    password  = secret.identity_admin_password
  }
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

When opencurdle runs OpenTofu, it reads the secret and passes it as
`TF_VAR_identity_admin_password`.

### Secrets in provider environment variables

Many providers read their credentials from environment variables:

```hcl
provider "cloudflare" {
  source  = "cloudflare/cloudflare"
  version = "~> 5.8"

  environment = {
    CLOUDFLARE_API_TOKEN = secret.cloudflare_token
  }
}
```

Nothing about this appears in the generated files. opencurdle sets
`CLOUDFLARE_API_TOKEN` on the OpenTofu process.

### How secrets are used

A secret can be inserted into a string, such as `"Bearer ${secret.token}"`,
but not changed by a function or converted to another type: its value is not
known when the files are generated.

### When secrets are read

`init`, `plan` and `apply` read every secret the selected instances need
**before** starting OpenTofu, so a missing secret fails the run before
anything changes. Each secret source and key is read once per run.

Values already in your environment win:

- If `TF_VAR_<secret>` is set, it is used wherever that secret appears, in
  provider configuration and in provider environment variables, and the
  secret is not read.
- If a provider environment variable, such as `CLOUDFLARE_API_TOKEN`, is
  already set, opencurdle leaves it alone and does not read the secrets in it.

### Running without opencurdle

A generated folder works with plain `tofu`, but then you provide what
opencurdle would have: the `TF_VAR_<secret>` variables for secrets in provider
configuration, and the provider environment variables.

```bash
export TF_VAR_identity_admin_password="$(pass show acme/identity/prod/admin-password)"
tofu plan
```
