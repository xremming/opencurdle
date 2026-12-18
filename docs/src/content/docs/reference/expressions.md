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

The objects of `envs`, `env`, `stack`, `stacks`, `provider`,
`required_provider` and `secret_source` are references wherever a setting
takes one, such as `needs`, `providers` or a secret's `source`. They can be
picked from lists and maps and passed through conditionals and functions,
but an object written by hand to look like one, such as
`{ id = "prod/db", env = "prod" }`, is an error there unless it equals the
reference in every attribute.

OpenTofu's own names, such as `var`, `path`, `terraform`, `each`, `count`,
`self` and `module`, only exist when OpenTofu runs, so OpenCurdle
expressions cannot use them. Using one is an error that names the
alternative, such as `params` for `var` or `needs` for `module`.

## Where names can be used

Settings are evaluated in a fixed order, and each can only use names that are
known by then:

| Where | Can use |
|---|---|
| `opentofu` and `terraform` blocks, data source `path` | nothing |
| `locals` | `local`, `data` |
| `stacks_dir`, env `name` and `description`, `required_provider` `name`, `source` and `version`, secret source `command` | `local`, `data` |
| env `after`, stack `envs` | `local`, `data`, `envs` (without `stacks`) |
| `params` | `local`, `data`, `envs`, `env`, `stack` (without `labels`), `stacks`, `provider`, `required_provider` |
| `labels` | everything `params` can use, plus `params` |
| every other layer setting: `dir`, `needs`, `providers`, `required_providers`, `parallelism`, `include_with_dependents`, `variables`, `variable`, `backend`, `app` | everything `labels` can use, plus `stack.labels` |
| app arguments | everything a layer setting can use, plus `needs` |
| provider configurations | everything a layer setting can use, plus `secret` and `needs` |
| `environment` blocks | everything a layer setting can use, plus `secret` |
| secret `source` and `key` | everything a layer setting can use, plus `secret_source` |

Using a name in the wrong place is an error that explains why it is not
available there.

Settings that decide how files are generated, such as `dir`, `parallelism` or
a required provider's `source`, must be known values, and cannot come from a
secret.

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

### Secrets and outputs

The value of a secret or of an output of another stack is not known until
OpenTofu runs. An expression can use one as it is, insert it into a string,
or put it into a list or object, and the generated files refer to it there.
Anything that would need its value is an error:

- a function that changes or inspects it, such as `lower`, `trimspace`,
  `length`, `coalesce` or `jsonencode`,
- a condition or an operator, as in
  `needs.db.name != "" ? needs.db.name : "fallback"`,
- a fallback with `try`, or a test with `can`, because whether the value
  exists is only known when OpenTofu runs,
- an index, as in `local.zones[needs.db.region]`,
- an object key, as in `{ (secret.token) = "x" }` or
  `{ for name in needs.db.names : name => 1 }`, because the key must be
  known when the files are generated. A bare name, as in `{ secret = 1 }`,
  is a key of its own and not a reference,
- using it as a collection, or looking at its type or structure, as in
  `concat(needs.db.ids, ["x"])`, `needs.db.ids[*]`,
  `[for id in needs.db.ids : id]`, `needs.db.ids[local.index]`,
  `flatten([needs.db.ids])` or `tolist([needs.db.id, "x"])`, because whether
  an output is a string, a list or an object is only known when OpenTofu
  runs. Do that in the app's module instead. A secret is always a string, so
  it cannot be used as a collection either. An index or attribute written
  out, as in `needs.db.ids[0]` or `needs.db.subnets["a"].id`, is part of the
  reference and is fine, and so is a step into a list or object that the
  expression writes out, as in `[for s in [{ id = needs.db.id }] : s.id]`.

These functions only move values around, and can take secrets and outputs in
the lists and objects that the expression writes out, as in
`concat([needs.db.id], ["x"])`: `concat`, `merge`, `coalescelist`,
`element`, `slice`, `reverse`, `chunklist`, `keys` and `values`; `lookup` as
the map; `zipmap` as the values; and `formatlist` and `join` as anything but
the format or the separator, as in `join(",", [needs.db.id, "x"])`. `format`
can also take a secret or an output itself as anything but the format string,
as in `format("Bearer %s", secret.token)`, and so can `lookup` as the default
and `try` as its last argument. `format` and `formatlist` must then have a
literal format string, in which the verbs for secrets and outputs are a plain
`%s`: padding, a precision or quoting, as in `%-30s`, `%.3s` or `%q`, would
act on a value that is not known yet, and `%v` would write a list or an
object that holds one as JSON.

Some of these functions keep track of a secret for their whole result rather
than for its elements, so an element taken out of their result, as in
`coalescelist([secret.token, "x"])[1]`, cannot be told apart from the secret
and is an error too. Take the element before calling the function instead.

Strings cannot contain the NUL character `\u0000`, which OpenCurdle uses to
stand for secrets and outputs while it evaluates expressions. Neither can the
defaults of `optional()` attributes in a variable's type, the type of a
backend, nor the labels of blocks in provider and backend configuration.

## Values in the generated files

Values that are written to the generated files, such as variables, provider
and backend arguments and app arguments, cannot be infinite numbers, such as
the result of `1 / 0`. Neither can params, which `curdle inspect` writes as
JSON, nor the defaults of `optional()` attributes in a variable's type, which
are written into the generated declaration. Local values can, as long as only
the values computed from them are written.
