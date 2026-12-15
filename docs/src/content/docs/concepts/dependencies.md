---
title: Dependencies and run order
description: How needs, env order and include_with_dependents decide which stack instances run and in what order.
---

Stack instances depend on each other in two ways: a stack **needs** other
stacks, and an env comes **after** other envs. Together they decide the order
in which `init`, `plan` and `apply` run instances, and which instances a
filter pulls in.

## needs

`needs` lists the stack instances an instance depends on:

```hcl
stack "database" {
  envs  = [envs.dev, envs.prod]
  needs = [stacks.network]
}

stack "api" {
  envs  = [envs.dev, envs.prod]
  needs = [stacks.database, envs.global.stacks.dns]
}
```

- `stacks.<name>` is the stack's instance **in the same env**, so
  `prod/database` needs `prod/network`.
- `envs.<id>.stacks.<name>` is an instance in a specific env, so every `api`
  instance needs `global/dns`.

If a stack is not deployed to an env, `stacks.<name>` does not exist there,
and using it is an error. Override `needs` for that env instead:

```hcl
stack "identity" {
  envs  = [envs.local, envs.dev, envs.prod]
  needs = [stacks.database]

  # There is no database stack on developer machines.
  override "local" {
    needs = []
  }
}
```

`needs` is a layer setting, so a higher layer replaces it entirely.

## Env order

`after` on an env makes every stack instance in it depend on every instance
in the listed envs:

```hcl
env "dev" {
  after = [envs.global]
}

env "staging" {
  after = [envs.dev]
}

env "prod" {
  after = [envs.staging]
}
```

With this, every `prod` instance runs after every `staging` instance, which is
the usual way to roll a change out env by env.

If a listed env has no stack instances, the order continues through that
env's own `after`, so the chain is not broken by an empty env.

Dependency cycles are errors. Cycles in env `after`, and a stack that lists
itself in `needs`, are reported by every command. Cycles between stack
instances that involve `needs`, including ones that combine `needs` and
`after`, are reported by the commands that build the dependency graph:
`graph`, `list`, `init`, `plan` and `apply`.

## Run order

Instances are grouped into layers: an instance without dependencies is in
layer 0, and every other instance is one layer above its highest dependency.
Instances run layer by layer, and alphabetically by ID within a layer.
`opencurdle list` prints this order, and `opencurdle graph` draws the graph.

`init`, `plan` and `apply` currently run one stack instance at a time, and
stop at the first failure.

## Selecting instances

Filters such as `prod/`, `/api` or `prod/api` select instances; see
[Filters](/reference/cli/#filters). A selection does not include the
selected instances' dependencies, except:

- with `--with-deps`, every dependency of a selected instance is included,
  directly or indirectly;
- an instance whose stack sets `include_with_dependents = true` is included
  whenever something selected depends on it, directly or indirectly.

`include_with_dependents` is meant for stacks that everything else builds on,
such as one that creates cloud projects:

```hcl
stack "projects" {
  envs                    = [envs.global]
  include_with_dependents = true
}
```

With `prod` after `global`, `opencurdle plan prod/api` plans
`global/projects` first, then `prod/api`, but not the other instances between
them.

## Reading outputs of other stacks

opencurdle does not pass values between stacks. A stack that needs another
stack's outputs reads them from its state with a `terraform_remote_state`
data source: inside its app, or in an [OpenTofu file in its
folder](/concepts/stack-files/) when it has no app. The other stack re-exports the outputs through its
app's [`outputs`](/concepts/apps/#outputs) block.

This keeps every stack folder usable with plain OpenTofu.

:::caution
A plan reads the current state of the stacks it depends on. When a run
changes a stack and a dependent stack in one go, the dependent stack's plan
does not see the change until the first stack is applied, so plans of
dependent stacks can be incomplete. `apply` runs instances in order and is not
affected.
:::
