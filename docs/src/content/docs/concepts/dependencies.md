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

Dependency cycles are errors, and every command that loads the configuration
reports them: cycles in env `after`, a stack that lists itself in `needs`, and
cycles between stack instances that involve `needs`, including ones that
combine them with `after`. The error lists the instances of the cycle and
where each dependency in it was declared.

## Run order

Instances are grouped into layers: an instance without dependencies is in
layer 0, and every other instance is one layer above its highest dependency.
Instances run layer by layer, and alphabetically by ID within a layer.
`curdle list` prints this order, and `curdle graph` draws the graph.

`init`, `plan` and `apply` currently run one stack instance at a time.
`apply` stops at the first failure, and so does `init` with
`--migrate-state` or `--force-copy`, which move state. `plan` and any other
`init` change no infrastructure, so they go on with the next instance;
`plan` reports every instance in its [summary](/reference/cli/#plan-summary).
See [init, plan and apply](/reference/cli/#init-plan-and-apply).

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

With `prod` after `global`, `curdle plan prod/api` plans
`global/projects` first, then `prod/api`, but not the other instances between
them.

A filter starting with `!`, or given to `--exclude`, keeps an instance out,
even one that would come along as a dependency:
`curdle plan prod/api --exclude global/` plans only `prod/api`. Changes to
the excluded instances wait for a run that selects them.

## Reading outputs of other stacks

App arguments and provider configuration can use the outputs of the stack
instances in `needs`, through the name `needs`:

```hcl
provider "kubernetes" {
  host = needs.cluster.endpoint
}

stack "api" {
  envs      = [envs.dev, envs.prod]
  needs     = [stacks.cluster, stacks.database, envs.global.stacks.dns]
  providers = [provider.kubernetes]

  app {
    source = "./apps/api"

    database = needs.database.connection_name
    zone_id  = needs.dns.zone_id
  }
}
```

`needs` stays a plain list of stack instances, and the `needs` name is built
from it for each instance. `needs.<stack>.<output>` is an output of the
needed instance of that stack, whichever env it is in, so `needs.dns` above
is `global/dns`. `needs["<env>/<stack>"].<output>` names the instance by its
ID, which is required when two needed instances share a stack name, such as
`dev/dns` and `global/dns`.

A stack has to list another stack in `needs` before it can use its outputs.
Using an output does not add a dependency by itself, so the dependencies are
always the ones `needs` lists. When an [override](/concepts/layers/) removes
a stack from `needs`, the outputs of that stack cannot be used in that env
either.

The values are only known once the other stack is applied, so OpenCurdle
does not read them itself. It writes a `terraform_remote_state` data source
into the generated files, which reads the other instance's state with that
instance's backend configuration, and refers to the output through it:

```json
"database": "${data.terraform_remote_state.dev_database.outputs.connection_name}"
```

The stack folder keeps working with plain OpenTofu. A stack without a
backend, or with the local backend and no `path`, keeps its state in its own
folder, and the data source reads it from there. A `path` that a layer sets to
`null` counts as no `path`, and so does any other backend setting that is
`null`: the data source leaves it out.

The data source can only be generated from a backend that OpenCurdle knows.
A stack whose outputs another stack reads must therefore set its backend in
the OpenCurdle configuration, not in a hand-written `backend` or `cloud` block
in its folder. OpenCurdle looks for such blocks in the files of the folder
and reports an error at the reference that reads the output; [Adopting
OpenCurdle](/guides/adopting-and-removing/) describes how to move the backend
over. This includes OpenTofu
[override files](https://opentofu.org/docs/language/files/override/), such as
`backend_override.tf`, even when the OpenCurdle configuration sets a backend:
OpenTofu merges them into the generated configuration, so a `backend` or
`cloud` block in one moves the state away from where the readers look for it.

The data source takes the backend's settings as an object, so a backend
with labelled nested blocks cannot be read either. The data sources are named
after the instance IDs with `/` replaced by `_`. When a stack reads two
instances whose IDs differ only there, such as `a/b_c` and `a_b/c`, the one
that sorts later gets a numbered suffix, as in `a_b_c_2`. A data source's
name holds no state, so it may change without moving any.

- The other stack must have the output in its root module: listed in its
  app's [`outputs`](/concepts/apps/#outputs) block, or declared in an
  [OpenTofu file in its folder](/concepts/stack-files/). OpenCurdle does not
  check the name; OpenTofu reports a missing output when it plans.
- An output can be used as it is, inserted into a string, or narrowed with
  attribute and index steps whose keys are written out, such as
  `needs.network.subnets["europe-west1"].id`. Changing it with a function,
  comparing it, falling back from it with `try` or using it as a collection,
  as in `concat(needs.network.subnets, ["x"])` or `needs.network.subnets[*]`,
  is an error, because its value and type are not known yet; see [Secrets and
  outputs](/reference/expressions/#secrets-and-outputs).
- Outputs cannot be used in other settings. Params, labels, `needs`, `dir`
  and the backend must be known when generating, and variables files and
  environment variables reach OpenTofu as they are, without being evaluated.

:::caution
A plan reads the current state of the stacks whose outputs it uses. When a
plan covers a stack and a stack whose outputs it reads, the reading stack's
plan does not see the changes planned for the other one, and it fails if the
other one has never been applied. `curdle plan` prints a note when this
happens, and its [summary](/reference/cli/#plans-that-may-still-change)
marks the plans that may still change. `apply` is not affected, because it
applies each instance before it plans the next.
:::
