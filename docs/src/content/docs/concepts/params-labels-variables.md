---
title: Params, labels and variables
description: Three ways to attach values to a stack instance, and where each one ends up.
---

A stack instance can carry values in three ways. They look similar, but they
end up in different places:

| Block | What it is | Read as | Written to generated files |
|---|---|---|---|
| `params { }` | OpenCurdle's own data | `params.<name>` | no, only where you use it |
| `labels { }` | string metadata, merged key by key | `stack.labels` | no, only where you use it |
| `variables { }`, `variable "<name>" { }` | OpenTofu root variables | `var.<name>` in OpenTofu | yes |

App module arguments are a fourth thing: they are written directly in the
[`app` block](/concepts/apps/).

## Params

Params hold the data that differs between envs or stacks: cloud projects,
regions, domains, address ranges. They can have any type.

```hcl
env "prod" {
  params {
    cloud_project = "acme-prod"
    domain        = "example.com"
    cidr          = "10.30.0.0/16"
  }
}

stack "api" {
  envs = [envs.dev, envs.prod]

  app {
    source   = "./apps/api"
    hostname = "api.${params.domain}"
  }
}
```

Params are never written anywhere by themselves. A stack folder only contains
the params a stack actually uses, in the places it uses them. This keeps a
stack's generated files free of data that belongs to other stacks.

Params are evaluated first, so everything else can use them. For the same
reason, params cannot refer to other params or to `stack.labels`; use a
[local value](/reference/configuration/#locals) for values derived from
others.

## Labels

Labels are string metadata such as the owning team or a criticality level.
They are read as one map, `stack.labels`, which is typically passed to a
provider to tag every resource:

```hcl
defaults {
  labels {
    managed-by = "opencurdle"
    env        = env.id
    stack      = stack.name
  }
}

stack "database" {
  envs = [envs.dev, envs.prod]

  labels {
    team = "data"
  }
}

provider "google" {
  default_labels = stack.labels
}
```

Labels exist separately from params because of how they merge. A `labels`
block merges label by label across all layers, so `prod/database` above gets
`managed-by`, `env`, `stack` and `team`. A map stored in a param would be
replaced as a whole by a higher layer instead.

Label values must be known strings. Labels are evaluated right after params,
so they can use params, but params cannot use labels.

## Variables

`variables` and `variable` declare root variables of the generated OpenTofu
configuration. Each one becomes a `variable` declaration in `config.tf.json`
and a value in `variables.auto.tfvars.json`.

```hcl
defaults {
  # Types are inferred from the values.
  variables {
    env     = env.id
    project = params.cloud_project
  }

  # An explicit type, description, sensitivity or nullability needs a
  # variable block.
  variable "tenants" {
    type        = map(object({ name = string, plan = string }))
    description = "Every tenant, keyed by ID."
    nullable    = false
    value       = local.tenants
  }
}
```

Root variables are useful for hand-written `.tf` files next to the generated
ones, which can then use `var.env` or `var.tenants`.

Variable values are written in plain text to the committed
`variables.auto.tfvars.json`, even with `sensitive = true`, which only makes
OpenTofu hide them in plans and output. Pass credentials as
[secrets](/concepts/providers-and-secrets/) instead, which are never written
to the generated files.

:::note
Root variables are **not** passed to the app module. To give the app a value,
write it as an app argument, such as `project = params.cloud_project` inside
`app`.
:::

An attribute of a `variables` block is short for a `variable` block that sets
only `value`, so both forms are one setting and merge across
[layers](/concepts/layers/) like any other block. A lower layer can declare a
variable in one form and a higher layer can set its value, or add a type or
description, in the other:

```hcl
defaults {
  variable "replicas" {
    type        = number
    description = "How many replicas run."
    value       = 1
  }
}

env "prod" {
  # Keeps the type and description from defaults.
  variables {
    replicas = 3
  }
}
```

Within one layer, a name can be set in a `variables` block or in a `variable`
block, but not in both. Names that OpenTofu reserves for module
meta-arguments, such as `count` or `source`, cannot be used.

## Which one to use

- A value the stack's module needs: an **app argument**, usually reading a
  **param**.
- A value that differs per env or stack and is used in several places: a
  **param**.
- Metadata for tagging resources: a **label**.
- A value hand-written OpenTofu files in the stack folder need: a
  **variable**.
