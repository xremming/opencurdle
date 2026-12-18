---
title: Envs and stacks
description: Envs are deployment targets, stacks are pieces of infrastructure, and every stack becomes one instance per env.
---

OpenCurdle's model has three parts: **envs**, **stacks** and the **stack
instances** that combine them.

## Envs

An env is a deployment target: `dev`, `staging`, `prod`, but also places for
things that exist only once, such as `global` for DNS or `tools` for CI
runners. There is no special kind of stack without an env; shared
infrastructure simply lives in an env of its own.

```hcl
env "global" {
  description = "Infrastructure every other env builds on."
}

env "prod" {
  name  = "Production"
  after = [envs.global]

  params {
    cloud_project = "acme-prod"
  }
}
```

- `name` is a display name and defaults to the ID. `description` is free text.
  Both are available to expressions as `env.name` and `env.description`.
- `after` lists envs whose stacks run first. See
  [Dependencies](/concepts/dependencies/).
- Everything else in an env block is a [layer](/concepts/layers/): settings
  that apply to every stack instance in the env.

An env is not a cloud account. Two envs can use the same cloud project, and
the cloud project is just a value, usually a [param](/concepts/params-labels-variables/).

## Stacks

A stack is one piece of infrastructure with its own state: a network, a
database, an API. It lists the envs it is deployed to. Its resources come
from an [app](/concepts/apps/), one module that all its instances call, or
from [OpenTofu files written in its folders](/concepts/stack-files/).

```hcl
stack "database" {
  envs      = [envs.dev, envs.staging, envs.prod]
  needs     = [stacks.network]
  providers = [provider.google]

  app {
    source = "./apps/database"
    tier   = "db-custom-1-3840"
  }

  override "prod" {
    app {
      tier = "db-custom-4-15360"
    }
  }
}
```

- `envs` is required and must list at least one env.
- `override "<env>"` blocks change settings for one env only. An override for
  an env that is not in `envs` is an error, because it would never apply.
- Everything else in a stack block is a layer.

## Stack instances

OpenCurdle expands every stack into one instance per env in its `envs`. The
instance's ID is `<env>/<stack>`, such as `prod/database`. IDs are what you
use in [filters](/reference/cli/#filters), and what errors and `curdle list`
show.

Each instance gets its settings by merging four layers: `defaults`, its env,
its stack, and its stack's override for the env. See [Layers and
overrides](/concepts/layers/).

Each instance is generated into its own folder under the stacks folder, named
by its [`dir`](/reference/configuration/#dir) setting. The default is
`<env>/<stack>`; a flat layout such as `prod_database` is one line in
`defaults`:

```hcl
defaults {
  dir = "${env.id}_${stack.name}"
}
```

Two instances cannot share a folder, not even one whose name differs only in
case, and `dir` must stay inside the stacks folder.

## Envs, not workspaces

OpenTofu workspaces keep several states for one configuration. OpenCurdle
does not use them: every copy of a stack is an instance in an env of its
own, with its own folder and a single state in the default workspace. The
generated configuration reads the outputs of other stacks from their
default workspace, so a stack run in another workspace would combine its own
state with theirs.

`init`, `plan` and `apply` therefore fail before running anything, and
before reading secrets unless `TF_DATA_DIR` uses one, when `TF_WORKSPACE`
names a workspace other than `default`, or when `tofu workspace select`
chose one in a stack folder. An `environment` block cannot set
`TF_WORKSPACE` either.

A workspace selected in a stack folder does not stop `init --backend=false`
and `providers lock`, which use no backend, nor `init --reconfigure` and
`init --migrate-state`. After a change to the backend,
`tofu workspace select default` fails until `init` has run, so run one of
those first, then select the default workspace.

A stack folder with a hand-written `backend` or `cloud` block, and no
backend in the OpenCurdle configuration, is another exception. Such a block
may need another workspace: a `cloud` block has no default workspace, so its
`init` selects the one the block names, and neither has a `remote` backend
with a workspace `prefix`. OpenCurdle never reads the outputs of a stack
whose state a hand-written block configures.

## Instances refer to each other

Expressions in a stack instance can reach other instances:

- `stacks.<name>` is the instance of another stack **in the same env**. It
  only exists if that stack is deployed to the env.
- `envs.<id>.stacks.<name>` is an instance in any env.
- `stack` is the instance itself, with `stack.id`, `stack.name`, `stack.env`
  and `stack.labels`.
- `env` is the instance's env, with `env.id`, `env.name`, `env.description`
  and `env.stacks`.

These references are mostly used in [`needs`](/concepts/dependencies/).
