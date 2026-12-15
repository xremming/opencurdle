---
title: Introduction
description: What OpenCurdle is, the problem it solves, and the principles it follows.
---

OpenCurdle generates [OpenTofu](https://opentofu.org) configuration for
infrastructure that is deployed to several environments. The configuration
works with [Terraform](https://developer.hashicorp.com/terraform) too, and
OpenCurdle can [run either](/reference/configuration/#terraform).

## The problem

A typical infrastructure repository deploys the same pieces (a network, a
database, an API) to several environments, plus some pieces that exist only
once (DNS, CI runners, backups). Each piece in each environment should be its
own OpenTofu root module with its own state, so that a change to the dev
database cannot touch production, and so that a plan stays small and fast.

Doing that by hand means many folders that are almost the same: the same
backend block with a different prefix, the same provider blocks with a
different project, the same module call with slightly different arguments.
Keeping them in sync is tedious and error-prone. Tools that generate them
often become something you cannot work without.

## What OpenCurdle does

You describe your **envs** (deployment targets such as `dev` or `prod`) and
your **stacks** (pieces of infrastructure, each with its own state) in HCL.
OpenCurdle expands every stack into one **instance** per env it is deployed to,
merges the settings that apply to it, and writes a folder of OpenTofu JSON
files for it. With a flat folder layout, such as `dir =
"${env.id}_${stack.name}"`, that looks like this:

```text
stacks/
├── dev_network/
│   ├── config.tf.json
│   └── variables.auto.tfvars.json
├── prod_network/
│   ├── config.tf.json
│   └── variables.auto.tfvars.json
└── ...
```

A stack's resources come from an **app**, one module shared by all of the
stack's instances, or from OpenTofu files you write directly in its folders.

It can then run `tofu init`, `plan` and `apply` across the instances you
select, in dependency order, with secrets read from a command such as `pass`.

## Principles

**Every generated folder is self-contained.** A generated folder is an
ordinary OpenTofu root module. You can run `tofu plan` in it without
OpenCurdle installed, review it in a pull request, and read it without knowing
OpenCurdle exists. OpenCurdle never becomes load-bearing.

**Easy to add, easy to remove.** Because the output is committed plain
OpenTofu, you can adopt OpenCurdle in an existing repository one stack at a
time, and stop using it by deleting its configuration and keeping the
generated folders. See [Adopting and removing
OpenCurdle](/guides/adopting-and-removing/).

**Configuration, not code.** The configuration is HCL with the expressions
you know from OpenTofu and a subset of its
[functions](/reference/expressions/#functions). There is no plugin system
and no templating language.

**Secrets never touch the disk.** Secrets are only allowed in provider
configuration and `environment` blocks, and are passed to OpenTofu
through environment variables when it runs.

## Why the name?

Tofu is made by curdling soy milk: a coagulant turns hot soy milk into curds,
which are pressed into blocks. OpenCurdle plays that part for OpenTofu: it
turns an HCL configuration into the plain OpenTofu stacks that `tofu` runs.

The names follow OpenTofu's. The project is called OpenCurdle and the command
is `curdle`, just as OpenTofu's command is `tofu`. These docs use OpenCurdle
for the project and `curdle` only for what you type.

## Next steps

- [Getting started](/start-here/getting-started/) walks through a first
  configuration.
- [Envs and stacks](/concepts/envs-and-stacks/) explains the model in detail.
- The [multi-env
  example](https://github.com/xremming/opencurdle/tree/main/examples/multi-env)
  is a realistic configuration with seven envs and ten stacks.
