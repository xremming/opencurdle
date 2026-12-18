---
title: Apps
description: Stacks, apps and modules, and the app block that makes a stack call one shared module.
---

A stack instance's folder is an ordinary OpenTofu root module, and its
content can come from two places:

- an **app**: one module, written once, that every instance of the stack
  calls with its own arguments;
- **OpenTofu files written directly in the stack folder**, next to the
  generated ones. See [OpenTofu files in stack
  folders](/concepts/stack-files/).

Apps are optional. They are the right choice when a stack's instances are the
same infrastructure with different settings.

## Stacks, apps and modules

OpenCurdle separates three levels:

- A **stack** is what you deploy: a unit with its own state, expanded into one
  instance per env.
- An **app** is what a stack deploys: a module that is a complete, applyable
  unit, containing everything the stack manages.
- **Modules** are the building blocks that apps are made of: reusable pieces,
  such as a bucket with its policies, that an app calls as many times as it
  needs.

A stack has **at most one app**, and this is intentional. An app is the
whole of a stack, not one ingredient among several. If you find yourself
wanting two apps in one stack, either they belong together, and one app
should call both as modules, or they are separate pieces of infrastructure
and belong in two stacks.

If a stack's instances cannot share one app, because the envs differ in
structure rather than in settings, do not force them into one. Instead:

- give the envs **separate apps**, by setting `source` per env in overrides;
  or
- write [OpenTofu files in each stack folder](/concepts/stack-files/), which
  suits stacks that exist in only one env anyway.

## The app block

A stack's `app` block is written like an OpenTofu `module` block:

```hcl
stack "api" {
  envs = [envs.dev, envs.prod]

  app {
    source = "./apps/api"

    hostname      = "api.${params.domain}"
    min_instances = 0

    outputs {
      url = "The public URL of the API."
    }
  }

  override "prod" {
    app {
      min_instances = 2
    }
  }
}
```

The generated configuration calls it as `module "app"`.

## Source and version

`source` is required, from any layer. A source that starts with `./` or `../`
is a **local path**. It is resolved against the file that sets it, and written
into the generated configuration relative to the stack folder, so the
generated folder keeps working wherever the stacks folder is:

```json
"module": {
  "app": {
    "source": "../../apps/api"
  }
}
```

A local source may lead out of the repository, such as to a modules
repository checked out next to it, as `../../modules/api`. This differs from
[`stacks_dir` and data paths](/reference/configuration/#stacks_dir), which
must stay inside the repository: OpenCurdle reads data files into the
generated files and writes the stacks folder, so those would depend on what
is checked out next to the repository. A local app source is only written
down as a path, which is the same in every checkout, and OpenTofu reads the
module when it runs, as it would from a hand-written module block. When the
folder is missing, `tofu init` reports it.

Any other source, such as a registry address or a Git URL, is passed to
OpenTofu as written. `version` is optional and is passed through too:

```hcl
app {
  source  = "acme/ci-runners/google"
  version = "2.1.0"
}
```

OpenTofu accepts no version for a local path, so a version that reaches an
app with a local source is an error. When a lower layer sets a registry
source with a version and a higher one switches to a local path, set
`version = null` there to drop the version.

## Arguments

Every other attribute in `app` is an argument of the module. Because `app`
blocks [merge](/concepts/layers/) across layers attribute by attribute, an
override or an env can change one argument and keep the others. An argument
whose value is a map or a list is replaced as a whole.

Setting an argument to `null` still passes it, as `null`, which is not the
same as leaving it out: OpenTofu refuses an argument the module does not
declare, and `null` replaces the default of a nullable variable. To drop
arguments or [outputs](#outputs) that lower layers set, list their names in
`unset`:

```hcl
override "dev" {
  app {
    unset = ["min_instances"]
  }
}
```

`unset` removes the names from the layers below the one that lists them, and
the layers above can set them again. A name that no lower layer sets as an
argument or an output is an error, since it is most likely a typo, and so is
a name that the same `app` block also sets. The check applies to every
instance, so an `unset` in a stack's `app` block must find each name in the
layers of every env the stack is in. To drop a name that only some envs set,
list it in those envs' overrides, or make the list depend on `env`, as in
`unset = env.id == "prod" ? ["debug"] : []`. A name that is both an argument
and an output is dropped as both.

Arguments can use everything stack configuration can use: params, labels
through `stack.labels`, locals, data, `env` and `stack`. They can also use
[outputs of the stacks in `needs`](/concepts/dependencies/#reading-outputs-of-other-stacks),
such as `needs.database.connection_name`. They cannot use secrets,
because their values are written to the generated files.

Arguments named like module meta-arguments (`count`, `depends_on`,
`for_each`, `lifecycle`, `locals`) are errors, and `source`, `version`,
`providers` and `unset` are the app's own settings. Nested blocks other than
`outputs` are errors too; module arguments are always attributes.

### Literal `${` in arguments

OpenTofu reads string values in module arguments as templates, so OpenCurdle
escapes `${` and `%{` in them. To pass a literal `${...}` placeholder to a
module, write `$${...}` in HCL, as you would in OpenTofu:

```hcl
app {
  source         = "./apps/monitoring"
  alert_template = "Alert in $${env}: $${summary}"
}
```

The module receives `Alert in ${env}: ${summary}`. There is no way to write an
OpenTofu expression such as `${var.x}` into an argument; arguments are always
values that OpenCurdle computes when it generates the files.

## Providers

The app inherits the stack's default provider configurations, as OpenTofu
modules do. When the stack uses [provider
aliases](/concepts/providers-and-secrets/#aliases), OpenCurdle passes them to
the app explicitly, and the app's `providers` map can choose different
names. See [Passing aliases to the
app](/concepts/providers-and-secrets/#passing-aliases-to-the-app).

## Outputs

`outputs` lists app outputs to re-export from the stack's root module, with a
description for each:

```hcl
outputs {
  url = "The public URL of the API."
}
```

This generates:

```json
"output": {
  "url": {
    "description": "The public URL of the API.",
    "value": "${module.app.url}"
  }
}
```

An output can also be an object with the optional attributes `description`
and `sensitive`. OpenTofu refuses a root output that refers to a sensitive
value unless the output is marked sensitive too, so an app output that the
module marks sensitive, such as a password, must be re-exported with
`sensitive = true`:

```hcl
outputs {
  url      = "The public URL of the API."
  password = { description = "The admin password.", sensitive = true }
}
```

This adds `"sensitive": true` to the generated output. OpenTofu then hides the
value in plans, but still keeps it in the state, where stacks that need this
one read it. Any other attribute in the object is an error. A layer that sets
an output replaces the lower layers' entry for it as a whole, so an override
that makes an output sensitive repeats its description.

Re-exported outputs are what stacks that need this one read, as
`needs.<stack>.<output>`; see [Reading outputs of other
stacks](/concepts/dependencies/#reading-outputs-of-other-stacks).

## One app per env

When envs need structurally different infrastructure, an override can point
an env at its own app. Arguments and outputs [merge](/concepts/layers/) like
everything else in `app`, so an env-specific app receives the stack's
arguments, and re-exports the stack's outputs, too. The override changes the
values the other app takes differently, and lists in `unset` those it does
not have:

```hcl
stack "api" {
  envs = [envs.dev, envs.prod]

  app {
    source   = "./apps/api"
    hostname = "api.${params.domain}"
    debug    = true

    outputs {
      url    = "The public URL of the API."
      health = "The URL of the health check."
    }
  }

  override "prod" {
    app {
      source = "./apps/api-prod"
      unset  = ["debug", "health"]
    }
  }
}
```

Here `prod/api` calls `./apps/api-prod` with `hostname` only, and re-exports
only `url`.

If the apps share little, separate stacks, or OpenTofu files in the stack
folders, are often clearer.
