---
title: OpenTofu files in stack folders
description: Write OpenTofu directly in a stack folder, next to the generated files, instead of or in addition to an app.
---

Every stack folder is an ordinary OpenTofu root module. OpenCurdle writes two
files into it, `config.tf.json` and `variables.auto.tfvars.json`, and leaves
every other file alone. You can write `.tf` files in the folder yourself, and
OpenTofu reads them together with the generated ones.

A stack does not need an [app](/concepts/apps/). Without one, OpenCurdle
generates the parts that are the same everywhere (the backend, the provider
configuration, the version constraint and the root variables), and the stack's
resources live in files you write.

## When to use it

- **One-off stacks.** A stack that exists in a single env, such as DNS in
  `global` or CI runners in `tools`, gains little from a reusable module.
  Writing its resources directly in its folder is simpler.
- **Migrating to OpenCurdle.** Existing root modules can keep their `.tf`
  files. Let OpenCurdle take over the backend and provider blocks first, and
  move resources into an app later, or never. See [Adopting
  OpenCurdle](/guides/adopting-and-removing/).
- **Envs that differ in structure.** When the instances of a stack cannot
  share one app, each stack folder can hold its own files.

## Example

```hcl
env "global" {
  backend "gcs" {
    bucket = "acme-tofu-state"
    prefix = "${env.id}_${stack.name}"
  }
}

stack "dns" {
  envs      = [envs.global]
  providers = [provider.google]

  variables {
    domain = "example.com"
  }
}
```

`curdle generate` writes the backend, the `google` provider and the
`domain` variable into `stacks/global/dns/config.tf.json` and its tfvars
file. The resources go in a file you write in the same folder,
`stacks/global/dns/main.tf`:

```hcl
resource "google_dns_managed_zone" "primary" {
  name     = "primary"
  dns_name = "${var.domain}."
}
```

Root variables from [`variables` and `variable`
blocks](/concepts/params-labels-variables/#variables) are how hand-written
files receive values from the OpenCurdle configuration, such as params or
data from a JSON file.

## What not to write by hand

OpenTofu does not allow some blocks to be declared twice in one module, so
hand-written files must leave alone what OpenCurdle generates:

- a `backend` block, when any layer sets a backend;
- a `required_providers` block, when the stack lists any providers or
  required providers, because a module can have only one;
- a `provider` block for a provider the stack lists;
- a `variable` with the name of a generated variable or of a secret used in
  provider configuration;
- `module "app"`, and outputs with the names of the app's `outputs`, when the
  stack has an app.

A stack whose outputs another stack reads cannot keep a hand-written `backend`
or `cloud` block either, even when no layer sets a backend, nor one in an
override file such as `backend_override.tf`, which OpenTofu merges over the
backend that a layer sets. The stack that reads gets a generated
`terraform_remote_state`, which can only use a backend that OpenCurdle knows,
so set the backend in the OpenCurdle configuration instead; see [Reading
outputs of other stacks](/concepts/dependencies/#reading-outputs-of-other-stacks).

A stack whose hand-written files configure a provider lists its [required
provider](/concepts/providers-and-secrets/#required-providers) in
`required_providers`, so that the generated `required_providers` covers it,
and can pass it credentials through an [`environment`
block](/concepts/providers-and-secrets/#secrets-in-environment-variables).
Only a stack with no provider configurations and no `required_providers` can
write its own `required_providers` block.

## Alongside an app

A stack with an app can have hand-written files too, for example a `moved`
block during a refactoring or an `import` block. Keep the stack's actual
infrastructure in the app, though: an app is meant to be the whole of a
stack, and hand-written files cannot pass values into the app's arguments,
which OpenCurdle computes when it generates the files. See [Stacks, apps and
modules](/concepts/apps/#stacks-apps-and-modules).

## Generating and checking

`generate` and `check` compare and write only the two generated files of
each folder. Hand-written files are never overwritten and never reported as
differences. Generating reads them for two checks only: it reports a
hand-written `backend` or `cloud` block in a stack whose outputs another
stack reads, as described above, and it refuses to replace a
`config.tf.json` or `variables.auto.tfvars.json` that it did not generate.
When a stack instance is removed from the configuration, its folder stays,
hand-written files included, until you delete it; OpenCurdle only reports it
as a leftover.
