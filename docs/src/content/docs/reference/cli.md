---
title: Command line
description: Every OpenCurdle command, its flags and its exit codes.
---

```text
curdle <command> [filters] [flags]
```

Running `curdle` without a command, or `curdle help`, prints the list
of commands. `curdle <command> --help`, or `curdle help <command>`, describes
one command, and `curdle help filters` describes filters. A usage error, such
as an unknown command, flag or help topic, names the help of the command
that failed.

`curdle --version`, or `curdle -v`, prints the version of OpenCurdle. It
takes no command.

## Global flags

| Flag | Default | Description |
|---|---|---|
| `-d`, `--dir <path>` | found by searching | The folder with the configuration. Every `.hcl` file directly in it is read, except those whose name starts with a dot; subfolders are not. |

## Finding the configuration

The configuration folder is, in this order:

1. the `--dir` flag;
2. the `CURDLE_DIR` environment variable;
3. the first folder found by searching upwards from the current folder.

The search looks at the current folder and then at each parent folder, and
stops at the first one that has one of these:

- **`curdle.hcl`**: the folder is the configuration. The other `.hcl`
  files next to it belong to the configuration too.

- **`.curdle`** or **`.config/curdle.hcl`**: a pointer to the
  configuration, usually at the root of a repository whose configuration is
  in a subfolder:

  ```hcl
  dir = "infra"
  ```

  `dir` is a literal path, relative to the folder that holds `.curdle` or
  the `.config` folder. It must lead to a folder with `curdle.hcl`. A
  folder can have only one of the two pointer files.

The search stops at the root of the repository, the first folder with a
`.git` entry, and at the root of the filesystem. With a pointer at the
repository root, OpenCurdle works from every folder of the repository,
including the generated stack folders. Shell completion uses the same search.

The current folder is always searched, since you chose to run OpenCurdle
there. Above it, the search could reach folders that other people control,
and a configuration's secret sources run commands. So it never looks in a
folder that other users can add files to, such as `/tmp`: one that every
user can write to, unless it is your own and has no sticky bit. Your own
folders stay searchable even when every user can write to them, as on
Windows drives under WSL. Outside a repository, it also never looks in your
home folder, where `.config/curdle.hcl` would be your own settings rather
than a pointer, or in the folders above it. Inside a repository it does, so
a container whose home folder is the checkout or a folder inside it, as with
`-w /work -e HOME=/work`, finds the configuration. When the search skips a
folder that has `curdle.hcl` or a pointer, the error names the folder and
says why. Use `--dir` for a configuration in a folder that the search skips.

Paths in the output, such as file names in errors, are relative to the
current folder when they are inside it or inside the same repository.

## Diagnostics

Errors in the configuration are printed as diagnostics, each with a summary,
an explanation and the place in the configuration it refers to. Other
commands print them as text; [`validate`](#validate) and [`fmt`](#fmt) take
`--diagnostics <format>` to print them for tools instead:

| Format | Output |
|---|---|
| `text` | Blocks with the source line, for people. Printed to standard error. |
| `compact` | One line per diagnostic, `file:line:column: error: summary: detail`, the format compilers use. Printed to standard error. |
| `json` | One JSON object per line, with `severity`, `summary`, `detail` and a `range` of `filename`, `start` and `end`. The shape matches the diagnostics of `tofu validate -json`. Printed to standard error. |
| `github` | GitHub Actions [workflow commands](https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-commands), which show each diagnostic as an annotation on its file and line. Printed to standard output, because the runner only reads them there. |

`compact` is what editor linters and problem matchers usually expect, such as
Vim's quickfix list, nvim-lint or a VS Code task. Run [`curdle
validate`](#validate) from the editor when a file is saved. File names are
relative to the current folder. In the `github` format they are relative to
the repository root instead, or to `GITHUB_WORKSPACE` outside a repository,
since that is where GitHub looks for the files of annotations, so a job can
run OpenCurdle from any folder.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Success. |
| 1 | The command failed: an invalid configuration, a filter that matches nothing, files that `check` found out of date or that `fmt --check` found unformatted, or a failed OpenTofu run. Usage errors, such as an unknown command or flag, or arguments to a command that takes none, also exit with 1, as with OpenTofu, and so does a crash, which is a bug in OpenCurdle. |
| 2 | Only with [`plan --detailed-exitcode`](#plan-summary): every plan succeeded and at least one has changes, as with `tofu plan -detailed-exitcode`. |

## Filters

The commands `graph`, `list`, `init`, `plan`, `apply` and `providers lock`
take filters that select stack instances. Without filters, every instance is
selected. `curdle help filters` prints a summary of this section.

| Filter | Selects |
|---|---|
| `prod/` | every stack instance in the `prod` env |
| `/api` | the `api` stack in every env it is deployed to |
| `prod/api` | the single instance `prod/api` |
| `'!prod/api'` | everything except `prod/api`; `!` works before any of the above |

Several filters select the union of what each selects. A filter starting
with `!` excludes what it matches instead, whatever the order of the
filters; with only such filters, every other instance is selected. A filter
that matches no instance is an error, and so are an empty filter, as from a
shell variable that is not set, and a set of filters that excludes
everything it selects. Everything after `--` is treated as a filter.

Quote a filter starting with `!`, as in `'!prod/api'`: bash and zsh
otherwise read it as history expansion. Or use `--exclude FILTER` (`-x`),
which every command that takes filters accepts: `--exclude prod/api` is the
same as `'!prod/api'`. Repeat it, or separate filters with commas.

```bash
curdle plan prod/ '!prod/legacy'
curdle plan prod/ --exclude prod/legacy
curdle apply -x dev/,local/
```

By default, the dependencies of the selected instances are not selected,
except those whose stack sets `include_with_dependents = true`. The
`--with-deps` flag selects every dependency, direct or indirect. An
excluded instance is never selected, not even as a dependency. See
[Selecting instances](/concepts/dependencies/#selecting-instances).

Shell completion, set up with `curdle completion <shell>`, completes
filters from the configuration. For `explain`, `console` and `force-unlock`,
which take one stack instance, it completes instance IDs, and for `explain`,
the path of a setting.

## generate

```text
curdle generate
```

Writes the [generated files](/reference/generated-files/) of every stack
instance into the stacks folder. Files whose content did not change are left
untouched, so their modification times stay the same.

`generate` only replaces files that OpenCurdle generated. When a stack folder
already holds a `config.tf.json` without OpenCurdle's comment, or a
`variables.auto.tfvars.json` that is not next to a generated
`config.tf.json`, it lists them and writes nothing. Rename or remove them and
run it again. `plan` and `apply` write the files of the stacks they run in
the same way.

`generate` warns about folders that OpenCurdle generated earlier but that no
stack instance matches any more. It never deletes them, because they may
still describe real infrastructure.

On file systems that ignore case, such as the default ones of macOS and
Windows, a folder whose name differs from the configured one only in case is
that folder, as after renaming an env from `Prod` to `prod`. `generate`
writes into it and warns that its name needs to change, since where case
matters, such as in a checkout on Linux, the configured folder is missing and
the old one is a leftover. The warning suggests renaming it in two steps
through another name, because a rename that changes only case does nothing
on such file systems:

```text
Warning: stacks/Prod is the folder stacks/prod under a name that differs only in case. OpenCurdle writes into it, but where case matters, such as in a checkout on Linux, stacks/prod is missing and stacks/Prod is a leftover. Rename it in two steps, since file systems that ignore case cannot rename it in one: git mv stacks/Prod stacks/Prod.rename && git mv stacks/Prod.rename stacks/prod
```

## check

```text
curdle check
```

Compares what `generate` would write with the stacks folder, without writing
anything. Prints a unified diff for every missing or different file, and lists
the files that `generate` would refuse to replace and leftover folders. Exits
with status 1 if anything differs. A folder whose name differs only in case
gets the same warning as from `generate`, but does not make `check` fail,
since the files in it are up to date. See [Continuous
integration](/guides/continuous-integration/).

## validate

```text
curdle validate [--diagnostics <format>]
```

Loads the configuration, builds the dependency graph and generates every
stack instance in memory, without writing anything. Exits with status 1 if
any step finds an error. It catches everything `generate`, `list` and `plan`
would report about the configuration, such as cycles between stack
instances, so it suits editors, git hooks and CI.

## fmt

```text
curdle fmt [--check] [--diagnostics <format>]
```

Rewrites the configuration's `.hcl` files, the ones OpenCurdle reads, in the
canonical HCL style, the style `tofu fmt` uses for `.tf` files: two-space
indentation and aligned `=` signs. Files with syntax errors are reported and
left alone, and so are dotfiles such as `.tflint.hcl`.

With `--check`, nothing is written. Every file that is not formatted is
printed with a diff, and the exit status is 1 if there are any. With
`--diagnostics` other than `text`, each such file is also reported as a "File
is not formatted" error on its first unformatted line, so that it shows up as
an annotation in CI. Files that cannot be read or written are reported as
diagnostics in every format.

## list

```text
curdle list [filters] [--with-deps] [--json]
```

Prints the selected stack instances one per line, in the order `init`, `plan`
and `apply` would run them.

With `--json`, it prints the same instances as an array, in the same order,
as described in [JSON output](#output-of-list):

```bash
stacks_dir=$(curdle inspect | jq -r '.stacks_dir')
for dir in $(curdle list --json prod/ | jq -r '.[].dir'); do
  tofu -chdir="$stacks_dir/$dir" fmt -check
done
```

## graph

```text
curdle graph [filters] [--with-deps] [--json]
```

Prints the dependency graph in [Graphviz](https://graphviz.org)'s DOT
language. Each env is a cluster, `needs` are solid arrows, env order is a
dashed arrow between clusters, and stacks with `include_with_dependents` have
a double border. With filters, the instances that the filters select are
filled, the dependencies that run along with them, through
`include_with_dependents` or `--with-deps`, have a lighter fill and a dashed
border, and the others are grey.

```bash
curdle graph prod/api | dot -Tsvg > graph.svg
```

With `--json`, it prints the same graph as nodes and edges, as described in
[JSON output](#output-of-graph). Unlike the DOT output, which draws env
order once between clusters, the JSON has an edge for every dependency, so
that a program can find every dependent of an instance:

```bash
curdle graph --json | jq -r '.edges[] | select(.from == "prod/database") | .to'
```

## init, plan and apply

```text
curdle init  [filters] [--with-deps] [--backend=false] [--upgrade]
             [--reconfigure | --migrate-state [--force-copy]] [--lockfile=readonly]
curdle plan  [filters] [--with-deps] [--summary FORMAT] [--fail-on-destroy]
             [--detailed-exitcode] [--lock-timeout DURATION] [--lockfile=readonly]
curdle apply [filters] [--with-deps] [--auto-approve] [--lock-timeout DURATION]
             [--lockfile=readonly]
```

These commands run OpenTofu, or Terraform with a [`terraform`
block](/reference/configuration/#terraform), in the folders of the selected
stack instances:

1. The generated files of the selected instances are written, so OpenTofu
   always runs the current configuration.

2. The secrets the command needs are read: every secret of the selected
   instances for `plan` and `apply`, and only those of `environment` blocks
   for `init`. If one cannot be read, nothing runs. See [When secrets are
   read](/concepts/providers-and-secrets/#when-secrets-are-read).

3. The instances run one at a time, in run order:

   | Command | Runs in each stack folder |
   |---|---|
   | `init` | `tofu init -input=false`, plus the flags of the [init flags](#init-flags) |
   | `plan` | `tofu init -input=false`, then `tofu plan -input=false -out=<file>` and `tofu show -json <file>`, and, with `--summary markdown`, `tofu show -no-color <file>` for a plan with changes |
   | `apply` | `tofu init -input=false`, then `tofu apply` |

   With a `terraform` block, every command runs `terraform` instead of
   `tofu`.

4. `apply` stops at the first command that fails, since later instances
   may build on what the failed one should have applied, and so does `init`
   with `--migrate-state` or `--force-copy`, which move state. `plan` and
   any other `init` change no state, so they go on with the next instance,
   to show every failure in one run. Either way, OpenCurdle exits with
   status 1 when a command failed.

When `init`, `apply` or [`providers lock`](#providers-lock) fails or is
[stopped by a signal](#signals) in a run of more than one instance, it ends
with a summary of how far it got with each instance, in run order, since
after a partial apply which stacks were applied matters as much as the
error:

```text
Summary of "apply" for 3 stack instances:

  dev/network   completed
  dev/database  failed: tofu apply: exit status 1
  dev/app       not run
```

An instance that the run stopped between its `init` and its `apply` is
listed as "stopped before completing". [`plan`](#plan-summary) has a summary
of its own.

### Init flags

`init` takes flags of its own, which it passes to `tofu init` in every
selected stack. `plan` and `apply` run their `init` without them, except
for `--lockfile=readonly`, which they take too, so that CI can plan with
the committed lock files in a single run.

| Flag | Effect |
|---|---|
| `--backend=false` | Passes `-backend=false`, so `init` installs providers and modules without configuring the state backend, and reads no secrets at all. Environment variables that use secrets are left out, with a note naming them. For jobs that only need providers, such as before `tflint` or `tofu validate`; see [Continuous integration](/guides/continuous-integration/#installing-providers-for-static-checks). |
| `--upgrade` | Passes `-upgrade`, so every selected stack takes the newest providers and modules its version constraints allow, and updates its `.terraform.lock.hcl`. It cannot be combined with `--lockfile=readonly`, which forbids that update. |
| `--lockfile=readonly` | Passes `-lockfile=readonly`, so `init` fails when a stack's `.terraform.lock.hcl` misses a provider or a checksum, instead of changing it. For CI, where the committed lock files must be complete; see [Lock files](#lock-files). |
| `--reconfigure` | Passes `-reconfigure`, so `init` configures the backend afresh, ignoring the saved backend configuration and any existing state. |
| `--migrate-state` | Passes `-migrate-state`, so `init` copies the existing state into a changed backend. OpenTofu asks before copying in every stack, so `init` runs without `-input=false`. |
| `--force-copy` | Passes `-migrate-state -force-copy`, which copies the state without asking. |

A change to a backend in the configuration reaches every stack that uses it
at once, and `tofu init` refuses to go on in those stacks until it is told
what to do with their state: `--migrate-state` to take it along, or
`--reconfigure` to leave it behind. `--reconfigure` cannot be combined with
the other two, and none of the three with `--backend=false`.

Without `--auto-approve`, `apply` runs interactively and OpenTofu asks for
approval in every stack. With `--auto-approve`, it runs `tofu apply
-input=false -auto-approve`.

Stacks with `parallelism = false` get `-parallelism=1` for `plan` and `apply`.

`--lock-timeout` passes `-lock-timeout` to `plan` and `apply`, so that they
wait up to the given duration, such as `30s` or `5m`, for a state lock held
by another run instead of failing at once. Use it in CI, where pipelines
can overlap. A lock that a killed run left behind is not released by
waiting; see [force-unlock](#force-unlock).

When `plan` covers a stack instance that [reads
outputs](/concepts/dependencies/#reading-outputs-of-other-stacks) of a needed
instance in the same run, it first prints a note: the reading instance's plan
is based on the other instance's current state, so it does not show the
changes planned for it. The [summary](#plan-summary) marks such plans.

OpenTofu is the `CURDLE_TOFU` environment variable if it is set, and
`tofu` from `PATH` otherwise. Terraform is `CURDLE_TERRAFORM` or
`terraform` from `PATH`.

### Signals

Pressing Ctrl-C lets the current OpenTofu command handle the interruption as
usual and then stops the run before the next OpenTofu command, including the
next command of the same instance. A `SIGTERM` is passed on to the running
OpenTofu process. When OpenCurdle does not run in the foreground of a
terminal, as in CI or in the background, a `SIGINT` is passed on too, since
it was sent to OpenCurdle alone, for example by `kill -INT` or a CI runner
cancelling the job. A run that receives either signal always fails, even
when the OpenTofu command it interrupted was the last one and finished.

A signal that arrives while secrets are read stops the run at once: the
running secret command is sent `SIGTERM`, and killed if it has not ended
five seconds later, and no further secret is read.

### Plan summary

`plan` ends with a summary of every plan, in run order:

```text
Plan summary for 5 stack instances:

  dev/broken    failed: see the output above
  dev/legacy    1 to destroy (terraform_data.old)
  dev/network   1 to replace (terraform_data.network), 1 output to change
  dev/quiet     no changes
  dev/database  1 to add
                may change once dev/network is applied

Found 1 destroy and 1 replacement in 2 stack instances.
1 plan may change once the stack instances it needs are applied: OpenTofu plans each stack against the current state of the stacks it needs, which does not include their planned changes yet. Apply them first and plan again to see the final changes.
```

- Destroyed, replaced and forgotten resources are named, since they are what
  a reviewer has to look at. Imports, resources that move to a new address,
  and changed root module outputs are counted too. A move counts as a
  change even when nothing else about the resource changes, since applying
  it rewrites the state. An action that OpenCurdle does not know, from a
  newer version of a tool, counts as a change, so that it is not hidden.
- A stack that failed is listed as failed, and one the run did not reach,
  or whose plan it did not read, because it was interrupted, as not
  planned. When OpenTofu failed, its output above the summary says why.
  Other failures, such as a plan whose JSON OpenCurdle cannot read, give
  their cause in the summary, in the Markdown summary too.

#### Plans that may still change

A plan is only final once everything it depends on is applied. OpenTofu plans
each stack against the current state of the stacks it needs, so when a needed
stack in the same run has changes of its own, the dependent's plan does not
show their effect yet. Its plan may change, or fail, once the other stack is
applied. Typical causes are an output it [reads](/concepts/dependencies/#reading-outputs-of-other-stacks)
that changes, and a data source that looks up a resource the other stack is
still to create.

The summary marks a plan as one that "may change once X is applied" when an
instance in its `needs`, planned in the same run, changes resources or
outputs, failed, or was not planned. The mark carries over: a stack whose
needed stack is marked is marked too, even when that stack's own plan has no
changes. Env order from `after` does not mark a plan, since it orders
rollouts rather than passing data. Instances outside the run are not
considered, because their pending changes are unknown.

A marked plan is not wrong, only incomplete. To see the final changes, apply
the needed stacks first, with `curdle apply` in run order, and plan again.
`apply` is not affected, because it applies each stack before it plans the
next.

#### Summary formats

`--summary` picks the format:

| Format | Output |
|---|---|
| `text` | The summary above, after the output of the run. |
| `json` | The summary as JSON, for scripts and agents. See [JSON output](#output-of-plan). |
| `markdown` | A table to post as a pull request comment, with the full plan of every stack with changes in a collapsed section. See [Markdown summary](#markdown-summary). |

With `json` and `markdown`, the summary is the only output on stdout, and
the output of the run goes to stderr, so `curdle plan --summary markdown >
plan.md` writes just the comment. Every plan that starts writes a summary,
even one of a configuration without stack instances, but a plan that stops
before it starts, such as when a secret cannot be read, writes only its
error.

#### Markdown summary

The Markdown summary has a table with a row per instance, the replaced and
destroyed resources, one per line, and the full plans in collapsed sections.
It always fits in a GitHub comment: whatever would make it too long is left
out, with a note that the job's log has it. Rows of the table come first,
then the lines about replaced and destroyed resources, and then the plans.
Each instance lists at most 10 replaced and 10 destroyed resources, and
counts the rest, so that one stack that replaces many resources does not
crowd out the others. Without stack instances, a note that none were
planned takes the place of the table.

`--fail-on-destroy` makes `plan` exit with status 1 when any plan destroys
or replaces a resource, for CI that should not let such changes through
unnoticed.

`--detailed-exitcode` makes `plan` exit with status 2 when every plan
succeeded and any of them has changes, including moves or changes to
outputs only, as `tofu plan -detailed-exitcode` does for one stack. A failed
plan still exits with 1, and so do a plan that `--fail-on-destroy` rejects
and a usage error, so 2 always means changes. Status 0 means that nothing
changes.

The plans are saved in a temporary folder that only the user can read, since
plan files can hold secrets, and removed when the run ends. OpenTofu's
message about applying the saved plan refers to that file; `curdle apply`
plans again instead. The Markdown summary includes the plans as OpenTofu
shows them, which hides values marked as sensitive but not others, so check
what a plan may contain before posting it where others can read it.

Steps of a GitHub Actions job that comments the summary on a pull request,
which needs the `pull-requests: write` permission. Planning runs code from
the pull request with the job's credentials; [Planning pull
requests](/guides/continuous-integration/#planning-pull-requests) has the
whole job and what to look out for.

```yaml
- name: Plan
  run: curdle plan --summary markdown > plan.md

- name: Comment the plan
  if: ${{ !cancelled() }}
  env:
    GH_TOKEN: ${{ github.token }}
    PR: ${{ github.event.pull_request.number }}
  run: |
    if [ -s plan.md ]; then
      gh pr comment "$PR" --body-file plan.md
    fi
```

### Provider plugin cache

By default, `tofu init` downloads every provider into the stack folder's own
`.terraform` folder, so stacks that use the same provider each download it
again. OpenCurdle therefore runs OpenTofu with `TF_PLUGIN_CACHE_DIR` set to a
cache shared by all stacks, `.terraform/plugin-cache` in the stacks folder,
and creates that folder first. Set
[`plugin_cache_dir`](/reference/configuration/#opentofu) in the `opentofu`
block to use another folder or to turn the cache off.

A cache you set up yourself is never replaced. OpenCurdle leaves the
variable alone when it is already set, when a CLI configuration file sets
`plugin_cache_dir`, and for stack instances whose `environment` block sets
`TF_PLUGIN_CACHE_DIR`, or points `TF_CLI_CONFIG_FILE` at a file that sets
`plugin_cache_dir`.

A run uses the cache for one stack at a time, but two OpenCurdle commands
run at once in the same checkout, such as in two terminals or in CI jobs
that share a workspace, use it together. OpenTofu locks the files of the
cache to make that safe, but Terraform does not promise that its cache is
safe for concurrent use. With Terraform, run one command at a time in a
checkout, or turn the cache off with `plugin_cache_dir = ""`.

OpenTofu takes a provider from the cache only when it matches a checksum in
the stack's `.terraform.lock.hcl`. Without a lock file, the first `init` of
each stack still downloads the provider to record its checksums, so commit
the lock files. The cache never changes what a stack does: running the
folder with plain `tofu` and no cache gives the same result.

## force-unlock

```text
curdle force-unlock <instance> <lock-id> [--force]
```

Releases a state lock of one stack instance, such as one left behind by a
run that was killed or lost its connection. Only release a lock when you are
sure that no run still holds it.

The lock ID is in the error of the run that met the lock, along with who
holds the lock and since when:

```text
Error: Error acquiring the state lock
...
Lock Info:
  ID:        6e1a0b55-3f0c-2d4e-9a8b-71c2d3e4f5a6
  Path:      acme-state/prod/api/terraform.tfstate
  Operation: OperationTypeApply
  Who:       runner@ci-42
  Created:   2026-12-16 09:12:03 +0000 UTC
```

In the stack folder, it runs `tofu init -input=false` and then `tofu
force-unlock <lock-id>`, with the environment variables and secrets that
[`init`](#init-plan-and-apply) passes, since backend credentials can come
from secrets. OpenTofu asks before releasing the lock unless `--force` is
given, which passes `-force`.

The stack's files are not generated first, unlike with `init`, `plan` and
`apply`: the lock lives in the backend of the stack's last run, and
generating a changed backend would make `init` refuse to go on. Local
state cannot be unlocked this way; neither OpenTofu nor Terraform releases
a lock that another process holds on a local state file.

## providers lock

```text
curdle providers lock [filters] [--with-deps] [--platform PLATFORM]...
```

Records the checksums of each selected stack's providers in its
`.terraform.lock.hcl` for every platform that runs the stack. `tofu init`
records checksums for the platform it runs on only, so a lock file written
on a Mac is incomplete for a Linux CI runner: `init` there adds checksums,
leaving the checkout changed, or fails with
[`--lockfile=readonly`](#init-flags).

In each stack folder, after writing the generated files, it runs:

1. `tofu init -input=false -backend=false`, since OpenTofu locks providers
   only once modules are installed. Like `init --backend=false`, this reads
   no secrets.
2. `tofu providers lock` with `-platform=<platform>` for each platform.

The platforms are the `--platform` flags, which may also be separated by
commas, or else [`lock_platforms`](/reference/configuration/#opentofu) in
the `opentofu` or `terraform` block. Without either, OpenTofu records the
current platform only. Like `init`, the run goes on after a stack that
fails, and then ends with a [summary](#init-plan-and-apply) of every stack.

### Lock files

Commit the lock files with the stack folders, so that every machine uses
the same provider versions, and the [plugin cache](#provider-plugin-cache)
can serve them. After adding or upgrading a provider:

```bash
curdle init --upgrade
curdle providers lock
```

In CI, `curdle init --lockfile=readonly` then fails when a lock file is not
complete for the runner's platform. So does
`curdle plan --lockfile=readonly`, whose `init` otherwise completes the lock
files quietly.

## explain

```text
curdle explain <instance> [path] [--json]
```

Prints every setting of one stack instance with its value, the layer that set
it and the lower layers it replaced, following the
[merge rules](/concepts/layers/#merge-rules):

```text
prod/database

dir                     = "prod_database"        defaults (curdle.hcl:11)
parallelism             = false                  override "prod" (stacks.hcl:17), replaces defaults (curdle.hcl:12)
include_with_dependents = false                  built-in default
labels
  criticality           = "high"                 env "prod" (envs.hcl:5)
  managed-by            = "opencurdle"           defaults (curdle.hcl:15)
  team                  = "data"                 stack "database" (stacks.hcl:5), replaces defaults (curdle.hcl:16)
environment
  API_TOKEN             = "${secret.api_token}"  stack "database" (stacks.hcl:9)
backend "s3"                                     stack "database" (stacks.hcl:12), replaces backend "local" in defaults (curdle.hcl:19)
  bucket                = "acme-state"           stack "database" (stacks.hcl:13)
```

- Blocks such as `params`, `labels`, `app` and `backend` list one line per
  argument, so that a partial override is visible. A block that replaced
  lower blocks instead of merging with them, such as a backend of another
  type, has its own line.
- Variables are listed as `variable "<name>"` blocks, whichever form set
  them: an attribute of a `variables` block is the `value` of its variable.
  A path such as `variables.region` therefore matches nothing, and the error
  names the path to use instead, `variable.region.value`.
- `dir`, `parallelism` and `include_with_dependents` are listed even when no
  layer sets them, as built-in defaults.
- Values from secrets appear as `${secret.<name>}`, as in
  [inspect](#inspect). A setting whose value the instance does not keep,
  such as the source of an app, appears as written. A variable's type
  appears as in the generated files, with its defaults.

A path limits the output to one block or setting, with block labels as
separate parts: `labels`, `labels.team`, `variable.region.type` or
`backend.s3.bucket`. A block that a layer repeats has its index on its last
part, as in the output: `backend.s3.assume_role[1].role_arn`.

`--json` prints the same settings for scripts and agents, as described in
[JSON output](#output-of-explain). A setting's `path`, joined with `.`, is
a path that `explain` accepts:

```bash
curdle explain prod/database --json | jq -r '.settings[] | select(.replaced) | .path | join(".")'
```

## console

```text
curdle console [instance]
```

Reads [expressions](/reference/expressions/) from standard input, one per
line, and prints the value of each as HCL, the way `tofu console` does. With
a stack instance, expressions see what that instance's own configuration
sees: `env`, `stack`, `stacks`, `params`, `needs`, `secret` and the global
names. Without one, they see only the global names: `local`, `data`, `envs`,
`provider`, `required_provider` and `secret_source`.

```text
$ curdle console prod/api
> params.domain
"example.com"
> [for tenant in data.json.tenants.tenants : tenant.id]
[
  "acme",
  "globex",
]
> "Bearer ${secret.api_token}"
"Bearer ${secret.api_token}"
> needs.dns.zone
"${needs["global/dns"].zone}"
```

- The configuration is loaded once, and must be valid.
- Lists, sets and maps are shown wrapped in `tolist`, `toset` and `tomap`,
  and strings with several lines as heredocs.
- Secrets and outputs of needed stacks are only known when OpenTofu runs, so
  they are shown as the references they stand for, such as
  `${secret.api_token}`. No secret source runs and no state is read.
- A mistake shows the same [diagnostic](#diagnostics) that it would in the
  configuration, pointing at `<console-input>`. Every line is evaluated, and
  the exit status is 1 if any of them failed.
- The prompt is only shown on a terminal, and goes to standard error. Type
  `exit` or press Ctrl-D to leave.

Scripts and agents can pipe expressions in. Wrapping a value in `jsonencode`
prints it on one line:

```bash
echo 'params.domain' | curdle console prod/api
```

## inspect

```text
curdle inspect
```

Prints the evaluated configuration as JSON, as described in [JSON
output](#output-of-inspect). Useful for finding out why a generated file looks
the way it does, and for scripts:

```bash
curdle inspect | jq '.instances[] | select(.id == "prod/api") | .app'
```

## JSON output

`list --json`, `graph --json`, `plan --summary json`, `explain --json` and
`inspect` print JSON for scripts, CI jobs and agents. Their shapes are a
contract, documented field by field below:

- Fields are only added. Removing or renaming a field is called out in the
  [upgrade notes](https://github.com/xremming/opencurdle/blob/main/CHANGELOG.md)
  of the release.
- Empty lists are `[]`, not `null`.
- Secrets appear only as references, never resolved.
- Numbers in values are exact, with every digit the generated files have,
  as in `0.1234567890123456789` or `1.5e-400`. A JSON reader that reads
  them as 64-bit floats may round them.
- Errors still go to stderr as diagnostics, and the exit status is the same
  as without `--json`, so nothing but the JSON reaches stdout.

### Shared fields

The outputs name the same things alike, with the same meaning. Where an
output describes a stack instance, it uses these fields, and the section of
each output lists which of them it has:

| Field | Meaning |
|---|---|
| `id` | The instance ID, `<env>/<stack>`. |
| `env` | The ID of the instance's env. |
| `stack` | The name of the instance's stack. |
| `dir` | The instance's folder, relative to the stacks folder, with forward slashes on every platform: the value of its [`dir`](/reference/configuration/#dir) setting. It is the same whatever the working folder; join it to the `stacks_dir` of `inspect` for a path to pass to `cd` or `tofu -chdir`. |
| `needs` | The IDs of the instances in the instance's `needs`. Env order is not included; `graph --json` has every dependency in its `edges`. |

`tool`, the tool that runs the stacks, is an object with:

| Field | Meaning |
|---|---|
| `name` | `opentofu` or `terraform`. |
| `version` | The version constraint, or `""` without one. |
| `plugin_cache_dir` | The absolute path of the [provider plugin cache](#provider-plugin-cache), or `""` when it is turned off. |
| `lock_platforms` | The platforms that [`providers lock`](#providers-lock) records checksums for. |

### Output of list

`list --json` prints an array of the selected instances, in run order:

```json
[
  {
    "id": "prod/database",
    "env": "prod",
    "stack": "database",
    "dir": "prod/database",
    "selected": true,
    "needs": ["prod/network"]
  }
]
```

| Field | Meaning |
|---|---|
| `id`, `env`, `stack`, `dir`, `needs` | As in [Shared fields](#shared-fields). |
| `selected` | `false` for an instance that only runs as a dependency of a selected one, through `include_with_dependents` or `--with-deps`. Without filters, every instance is selected. |

### Output of graph

`graph --json` prints an object with the `nodes` and `edges` of the
dependency graph:

```json
{
  "nodes": [
    {
      "id": "prod/database",
      "env": "prod",
      "stack": "database",
      "dir": "prod/database",
      "selected": true,
      "included": true,
      "include_with_dependents": false
    }
  ],
  "edges": [{ "from": "prod/network", "to": "prod/database", "reason": "needs" }]
}
```

- `nodes` holds every instance in run order, with the same `id`, `env`,
  `stack`, `dir` and `selected` as `list --json`. `included` is `true` for the
  instances that `list`, `plan` and `apply` would run with the same filters,
  and `include_with_dependents` is the stack's setting.
- `edges` holds every dependency: `from` runs before `to`. `reason` is `needs`
  for an entry in `needs`, or `after` for env order. Env order has an edge
  for every pair of instances.

### Output of plan

`plan --summary json` prints an object with the `tool`, as in [Shared
fields](#shared-fields), and one entry per instance in `instances`, in run
order:

| Field | Meaning |
|---|---|
| `id`, `env`, `stack`, `dir` | As in [Shared fields](#shared-fields). |
| `status` | `planned`, `failed` or `not_planned`. |
| `changes` | Counts of `add`, `change`, `replace`, `destroy`, `forget`, `import`, `move` and changed `outputs`. |
| `replaced`, `destroyed`, `forgotten` | The addresses of those resources. |
| `waits_for` | The needed instances whose changes the plan does not include yet. Empty when the plan is final. |
| `error` | Why the instance failed. |

`totals` sums up the `changes`, and counts the `instances`, those that
`changed`, `failed`, were `not_planned` and are `waiting`.

### Output of explain

`explain --json` prints an object with the instance's `id`, as in [Shared
fields](#shared-fields), and its `settings`. Each setting has its `path` in
the parts that the [path argument](#explain) takes, with block labels as
separate parts, such as `["labels", "team"]` or `["backend", "s3", "bucket"]`,
so that joining them with `.` gives a path that `explain` accepts. Its
`hcl_path` is the same path with each block's header as one part, as written
in the configuration, such as `["backend \"s3\"", "bucket"]`, which tells
labels apart from argument names. A setting has its `value` when the instance
keeps one, a `definition` with the `layer`, the source `range` and the
`expression` as written, and the `replaced` definitions from the highest
layer down. A whole block has `"block": true`, and a block's definitions have
its `header`, such as `backend "s3"`, which tells a replaced block of another
type apart. A built-in default has `"builtin": true` instead of a layer.

### Output of inspect

`inspect` prints an object with the evaluated configuration:

| Field | Meaning |
|---|---|
| `stacks_dir` | The absolute path of the stacks folder. |
| `tool` | The tool, as in [Shared fields](#shared-fields). |
| `envs` | Every env with its `id`, `name`, `description` and `after` (env IDs). |
| `instances` | Every stack instance, in the order the stacks are declared. |

Each instance has:

| Field | Meaning |
|---|---|
| `id`, `env`, `stack`, `dir`, `needs` | As in [Shared fields](#shared-fields). |
| `reads` | The instances whose outputs it reads. |
| `parallelism`, `include_with_dependents` | The settings of the same name. |
| `params`, `labels`, `environment` | Maps of the merged blocks of the same name. |
| `variables` | Every root module variable by name, with its `value`, its `type`, `description` and `sensitive` when set, and `"nullable": false` when it is not nullable. |
| `providers` | The provider configurations, each with `name`, `alias`, `address` and its `config` as attributes, where nested blocks are lists keyed by their header. |
| `required_providers` | Each with its `id` (the block label), local `name`, `source` and `version`. |
| `backend` | `type` and `config`. Missing when no layer sets a backend. |
| `app` | `source` (absolute for local sources), `local`, `version`, `arguments`, `providers` (`null` when the app inherits the default provider configurations) and `outputs`, each with its `description` and `sensitive` when set. Missing for a stack without an app. |
| `secrets` | The secrets the instance uses, with their `name`, `source` and `key`. |

Values from secrets appear as `${secret.<name>}`, and outputs of other stacks
as `${needs["<id>"].<output>}`. A string that contains such a reference is
shown as a template, in which a literal `${` or `%{` is escaped as `$${` or
`%%{`, so that references can be told apart from text. Any other string is
shown as it is.

## Environment variables

| Variable | Used by | Description |
|---|---|---|
| `CURDLE_DIR` | every command | The configuration folder, when `--dir` is not given. See [Finding the configuration](#finding-the-configuration). |
| `CURDLE_TOFU` | `init`, `plan`, `apply`, `force-unlock`, `providers lock` | The OpenTofu executable, as a name to look up in `PATH` or a path. |
| `CURDLE_TERRAFORM` | `init`, `plan`, `apply`, `force-unlock`, `providers lock` | The Terraform executable, used instead with a [`terraform` block](/reference/configuration/#terraform). |
| `TF_PLUGIN_CACHE_DIR` | `init`, `plan`, `apply`, `force-unlock`, `providers lock` | When set, even to an empty value, OpenTofu uses it and OpenCurdle does not set up its [provider plugin cache](#provider-plugin-cache). |
| `TF_DATA_DIR` | `init`, `plan`, `apply`, `force-unlock`, `providers lock` | Passed on to OpenTofu, relative to each stack folder. A value that would make stack instances of one run share a data folder, such as an absolute path, fails the run before anything runs, and before any secret is read unless the value uses one, since each `init` would replace the backend configuration and modules of the last stack. Separate runs share such a folder too, so use a path inside each stack folder, such as `.terraform-ci`, or run the instances in separate jobs, each with its own `TF_DATA_DIR`. The error names the `environment` block that sets the value, if one does. |
| `TF_WORKSPACE` | `init`, `plan`, `apply`, `force-unlock`, `providers lock` | Must be unset or `default`, or the run fails before reading secrets: every stack instance uses only the default workspace. See [Envs, not workspaces](/concepts/envs-and-stacks/#envs-not-workspaces). |
| `TF_VAR_<secret>` | `init`, `plan`, `apply`, `force-unlock` | A value for a secret, used wherever the secret appears in provider configuration or an `environment` block; when set, the secret is not read. |
