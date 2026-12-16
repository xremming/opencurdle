---
title: Expressions
description: The names and functions available in OpenCurdle expressions, and where each name can be used.
---

OpenCurdle uses HCL expressions, the same syntax as OpenTofu: string
templates, conditionals, `for` expressions, splats and function calls.
[`curdle console`](/reference/cli/#console) evaluates expressions in the
context of a stack instance, to try one before writing it into the
configuration.

## Names

| Name | Value |
|---|---|
| `local.<name>` | A [local value](/reference/configuration/#locals). |
| `data.json.<name>` | The content of a [JSON data source](/reference/configuration/#data). |
| `envs.<id>` | An env, with `id`, `name` and `description`. In stack configuration it also has `stacks.<name>`, the env's stack instances. |
| `env` | The stack instance's env, with `id`, `name`, `description` and `stacks`. |
| `stack` | The stack instance, with `id`, `name`, `env` and `labels`. |
| `stacks.<name>` | Another stack instance in the same env, with `id`, `name` and `env`. |
| `needs.<stack>.<output>` | An output of a stack instance in `needs`, read from its state when OpenTofu runs. `needs["<env>/<stack>"].<output>` names the instance by its ID. See [Reading outputs of other stacks](/concepts/dependencies/#reading-outputs-of-other-stacks). |
| `params.<name>` | The instance's merged [params](/concepts/params-labels-variables/#params). |
| `provider.<name>` | A provider's default configuration, with `name`, `alias` and its aliases. For the `providers` list. |
| `provider.<name>.<alias>` | An [alias](/concepts/providers-and-secrets/#aliases) of a provider. |
| `required_provider.<name>` | A [required provider](/concepts/providers-and-secrets/#required-providers), with `id`, `name`, `source` and `version`. For the `required_providers` list. |
| `secret.<name>` | A [secret](/concepts/providers-and-secrets/#secrets). |
| `secret_source.<name>` | A secret source, for a secret's `source`. |

## Where names can be used

Settings are evaluated in a fixed order, and each can only use names that are
known by then:

| Where | Can use |
|---|---|
| `opentofu` and `terraform` blocks, data source `path` | nothing |
| `locals` | `local`, `data` |
| `stacks_dir`, env `name` and `description`, provider `source` and `version`, secret source `command` | `local`, `data` |
| env `after`, stack `envs` | `local`, `data`, `envs` (without `stacks`) |
| `params` | `local`, `data`, `envs`, `env`, `stack` (without `labels`), `stacks`, `provider` |
| `labels` | everything `params` can use, plus `params` |
| every other layer setting: `dir`, `needs`, `providers`, `required_providers`, `parallelism`, `include_with_dependents`, `variables`, `variable`, `backend`, `app` | everything `labels` can use, plus `stack.labels` |
| app arguments | everything a layer setting can use, plus `needs` |
| provider configurations | everything a layer setting can use, plus `secret` and `needs` |
| `environment` blocks | everything a layer setting can use, plus `secret` |
| secret `source` and `key` | everything a layer setting can use, plus `secret_source` |

Using a name in the wrong place is an error that explains why it is not
available there.

Settings that decide how files are generated, such as `dir`, `parallelism` or
a provider's `source`, must be known values, and cannot come from a secret.

## Functions

These functions are available, and behave as they do in OpenTofu except
where noted below:

`abs`, `can`, `ceil`, `chomp`, `chunklist`, `coalesce`, `coalescelist`,
`compact`, `concat`, `contains`, `distinct`, `element`, `flatten`, `floor`,
`format`, `formatlist`, `indent`, `join`, `jsondecode`, `jsonencode`, `keys`,
`length`, `lookup`, `lower`, `max`, `merge`, `min`, `parseint`, `range`,
`regex`, `regexall`, `replace`, `reverse`, `setintersection`, `setproduct`,
`setsubtract`, `setunion`, `slice`, `sort`, `split`, `strrev`, `substr`,
`title`, `tobool`, `tolist`, `tomap`, `tonumber`, `toset`, `tostring`,
`trim`, `trimprefix`, `trimspace`, `trimsuffix`, `try`, `upper`, `values`,
`zipmap`.

Two functions differ from OpenTofu's:

- `replace` replaces plain substrings only; it has no `/regex/` form. Use
  `regex` or `regexall` for patterns.
- `lookup` always needs its third argument, the default value. It may be
  `null`, as in `lookup(local.project_ids, env.id, null)`.

Everything else follows OpenTofu, including how functions treat `null`
arguments: `coalesce` skips empty strings as well as nulls, and `length` also
counts the characters of a string and the attributes of an object.

Other OpenTofu functions, such as `cidrsubnet`, `base64encode` or the hashing
functions, are not available. Neither are functions that read files, such as
`file` or `templatefile`; use a [JSON data
source](/reference/configuration/#data) to read data from files.

A secret or an output of another stack can be inserted into a string as it
is, but changing it with a function or converting it to another type is an
error, because its value is not known until OpenTofu runs.
