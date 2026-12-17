---
title: Layers and overrides
description: How defaults, envs, stacks and overrides merge into the settings of each stack instance.
---

Most settings can be written in four places. Each place is a **layer**, and
the layers of a stack instance merge in this order, later layers winning:

1. `defaults`: every instance.
2. `env "<id>"`: every instance in that env.
3. `stack "<name>"`: every instance of that stack.
4. `override "<env>"` inside the stack: that one instance.

```hcl
defaults {
  parallelism = true

  labels {
    managed-by = "opencurdle"
  }
}

env "prod" {
  labels {
    criticality = "high"
  }
}

stack "database" {
  envs = [envs.dev, envs.prod]

  labels {
    team = "data"
  }

  override "prod" {
    # Failovers are not safe to run in parallel with other changes.
    parallelism = false
  }
}
```

Here `prod/database` gets all three labels and `parallelism = false`, while
`dev/database` gets two labels and keeps `parallelism = true`.

The settings a layer can hold are listed in the [configuration
reference](/reference/configuration/#layer-settings).

## Merge rules

**Attributes replace each other entirely.** A higher layer's `needs`,
`providers`, `required_providers` or `dir` replaces the lower one; lists and
maps are not combined. To remove the `needs` of one instance, set
`needs = []` in its override; env order from `after` still applies.

**Blocks with the same type and labels merge.** `params`, `labels`,
`environment`, `variables`, `app`, `outputs` inside `app`, `variable "<name>"`
and a `backend` of the same type merge attribute by attribute. That is why an
override can change one app argument and keep the rest:

```hcl title="stacks.hcl"
stack "network" {
  envs = [envs.dev, envs.prod]

  app {
    source       = "./apps/network"
    cidr         = params.cidr
    subnet_count = 1
  }

  override "prod" {
    app {
      subnet_count = 3 # source and cidr stay as they are
    }
  }
}
```

An `app` block can also drop the arguments and outputs of lower layers by
listing them in [`unset`](/concepts/apps/#arguments).

An attribute of a `variables` block counts as the `value` of a `variable`
block of the same name, so a layer can set the value of a variable that a
lower layer declares with a type, or declare the type of one whose value a
lower layer sets, in either form. See
[Variables](/concepts/params-labels-variables/#variables).

**A backend of a different type replaces the lower one.** Merging a `gcs`
backend into a `local` one would give a configuration nobody asked for, so a
higher layer's `backend "local" {}` replaces a lower `backend "gcs"` block
completely, while a higher `backend "gcs"` merges into it:

```hcl
defaults {
  backend "gcs" {
    bucket = "acme-tofu-state"
    prefix = "${env.id}_${stack.name}"
  }
}

# Same type: only the bucket changes, the prefix is kept.
env "backups" {
  backend "gcs" {
    bucket = "acme-tofu-state-backups"
  }
}

# Different type: the gcs backend is replaced entirely.
env "local" {
  backend "local" {}
}
```

Inside a backend block, a nested block that appears once in both layers
merges. When a layer repeats a nested block, as with a list of rules, the
higher layer's blocks replace the lower layer's blocks of that type.

**Required arguments can come from any layer.** An `app` in `defaults` may set
only arguments, as long as some layer sets `source`.

**Replaced values are never evaluated.** If an override replaces an attribute,
the lower layer's expression for it is not evaluated for that instance. A
`defaults` expression that would fail in one env can be replaced there.

## Seeing the result

[`curdle explain`](/reference/cli/#explain) prints the merged settings of one
stack instance, with the layer that set each one and the layers it replaced.
With the `network` stack above in `stacks.hcl`, and envs that set its
`cidr`:

```hcl title="curdle.hcl"
env "dev" {
  params {
    cidr = "10.0.0.0/16"
  }
}

env "prod" {
  params {
    cidr = "10.1.0.0/16"
  }
}
```

```console
$ curdle explain prod/network app
prod/network

app
  cidr         = "10.1.0.0/16"     stack "network" (stacks.hcl:6)
  source       = "./apps/network"  stack "network" (stacks.hcl:5)
  subnet_count = 3                 override "prod" (stacks.hcl:12), replaces stack "network" (stacks.hcl:7)
```

A value that a higher layer sets again unchanged, or an override that
replaces nothing, is easy to spot there.

## Expressions are evaluated per instance

Layers are merged before anything is evaluated, and every expression is then
evaluated for each instance separately. An expression in `defaults` such as
`"${env.id}_${stack.name}"` therefore gives a different value for every
instance, and `params.project` resolves to whatever the instance's merged
params say.

An error in a shared layer is reported once, with the list of instances it
affects.
