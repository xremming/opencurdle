# Changelog

Upgrade notes for each release of OpenCurdle: what to do when you upgrade,
and every change that can make a setup that worked with the previous release
fail or behave differently. Most of them fix bugs, but you may have to change
your configuration, scripts or CI jobs. The GitHub release of each version
starts with its notes and also lists its commits.

## Unreleased

## 0.0.4

After upgrading, run `curdle generate` and commit the result. Several
generated files change, as listed below, so `curdle check` fails in CI until
the stack folders are regenerated with the new version.

### Generated files

- The variable that a stack declares for a secret used in provider
  configuration has a new description, which names `TF_VAR_<name>` instead of
  OpenTofu.
- Variable types that OpenCurdle infers from values change where OpenTofu or
  Terraform rejected the old type: a list or map whose elements have no common
  type becomes a tuple type or `any`, an object whose keys are not names
  becomes a map, and an attribute named `for` is written so that the tools can
  read it.
- A stack that reads the outputs of a stack with `backend "local" {}` and no
  `path`, or with `path = null`, now reads that stack's state. It used to read
  `terraform.tfstate` in its own folder, so plans may now see other values.
- A run of `$` signs directly before a reference to a secret or an output is
  now written correctly. It used to change the value passed to OpenTofu.
- `generate`, `plan` and `apply` refuse to replace a `config.tf.json` that
  OpenCurdle did not generate, or a `variables.auto.tfvars.json` that is not
  next to a generated `config.tf.json`, and `check` reports such files. Rename
  or remove them.
- Generated files are replaced through a temporary file. A symbolic link at
  the place of a generated file is replaced by the file instead of being
  followed.
- A stack folder whose name differs from its stack's only in case, as after
  renaming an env from `Prod` to `prod` on macOS or Windows, now counts as
  that stack's folder. `generate` and `check` warn about it, and `check` no
  longer fails for it.

### Configuration

- A variable set in a `variables` block in one layer and in a `variable`
  block in another is one setting: the higher layer overrides the value, and
  type and description layer as for `variable` blocks. Such a configuration
  used to be an error. Setting one name in both forms in the same layer is
  still an error, now reported at the `variables` attribute.
- Expressions may no longer act on secrets or on outputs of other stacks,
  since their values are not known when the files are generated. Functions
  other than those that only move values, such as `format`, `join` and
  `merge`, are errors, and so are conditions, operators, `try` and `can`
  fallbacks, computed indexes, splats, `for` expressions over an output and
  object keys. The expressions reference lists what is allowed.
- `flatten`, `tolist`, `tomap` and `tostring` no longer take a secret or an
  output, and collection functions such as `concat` take one only inside a
  list or an object written out in the expression.
- `format` and `formatlist` take a secret or an output only with a literal
  format string, and only through a plain `%s`, without flags, width or
  precision.
- Values written to the generated files must be known and finite.
  `validate` used to accept `1 / 0` in `params`, for example.
- Inside a local value, `local` must be followed by a name, as in
  `local.name`. Using `local` as a whole there is an error.
- `version` on an app with a local source is an error, since OpenTofu accepts
  none there. Set `version = null` in the layer that switches to the local
  source.
- `unset` is now a reserved name in the `app` block, for dropping arguments
  and outputs of lower layers. An argument of that name is no longer passed
  to the app.
- An object written by hand that looks like a reference, such as one with the
  `id` and `env` of a stack in `needs`, is an error. Use the reference itself.
- A dependency cycle between stack instances is an error in every command.
  `generate` and `check` used to accept one.
- A stack whose outputs another stack reads may not have a `backend` or
  `cloud` block in a hand-written file of its folder, including an override
  file such as `backend_override.tf`. Such a block is an error at the
  reference that reads the outputs; set the backend in OpenCurdle instead.
- `${` and `%{` in backend settings are errors, since Terraform and OpenTofu
  would read the escaped value differently.
- `dir` must give each instance a folder of its own inside the stacks folder:
  `"."`, a folder name starting with a dot, backslashes, names that Windows
  cannot hold and a folder inside another instance's folder are errors. So
  are two folders that differ only in case.
- `stacks_dir` and the paths of data sources may no longer leave the
  repository through `..`.
- JSON data sources may not contain NUL characters.
- `TF_VAR_<secret>` for a secret of provider configuration is an error in an
  environment block even when the shell also exports the variable, whose
  value used to win.
- A secret source command with a path, such as `./get-secret.sh`, now runs
  relative to the file that declares it rather than the working directory. A
  leading `~/` stands for the home folder, `~user` is an error, and so is an
  empty program.
- A leading `~` in `plugin_cache_dir` stands for the home folder. It used to
  make a folder named `~` next to the configuration.

### Finding the configuration

- Outside a git repository, the search for `curdle.hcl` or a `.curdle`
  pointer no longer goes into the home folder or the folders above it. Inside
  a repository or not, it skips folders above the current one that other
  users can add files to, such as `/tmp`. Use `--dir` or `CURDLE_DIR` for a
  configuration there.
- A folder named `curdle.hcl` or `.curdle` no longer counts as a
  configuration or a pointer.

### Running stacks

- `init`, `plan` and `apply` refuse to run a stack in a workspace other than
  `default`, selected in its folder or through `TF_WORKSPACE`, since outputs
  are always read from the default workspace. `init` with `--reconfigure`,
  `--migrate-state`, `--force-copy` or `--backend=false`, `providers lock`
  and stacks whose backend is set in a hand-written file still run. An
  environment block cannot set `TF_WORKSPACE`.
- A run refuses to start when two of its stack instances would share a data
  folder through `TF_DATA_DIR`, as with an absolute path. Use a path inside
  each stack folder, such as `.terraform-ci`, or separate jobs.
- `init` and `providers lock` go on with the next stack after one fails, as
  `plan` does, and fail at the end. `apply`, and `init` with
  `--migrate-state` or `--force-copy`, still stop at the first failure. A
  failed `init`, `apply` or `providers lock` of several stacks ends with a
  summary of how far each got.
- A run that receives a signal always fails, even after its last step, and
  stops reading secrets at once. When `curdle` is not in the foreground of a
  terminal, as in CI, it passes `SIGINT` on to OpenTofu.
- A run warns on standard error about each variable that the environment
  takes over from an environment block or a secret.
- An instance whose environment block points `TF_CLI_CONFIG_FILE` at a CLI
  configuration with `plugin_cache_dir` keeps that cache instead of getting
  OpenCurdle's.

### Plan summaries

- A resource that only moves to a new address counts as a change, so
  `--detailed-exitcode` exits with 2 for a plan of moves, and the summaries
  show "to move". So does a change with an action OpenCurdle does not know.
- The Markdown summary stays within the size of a pull request comment: it
  lists at most 10 replaced and 10 destroyed resources per stack, and leaves
  out what does not fit, with a note.
- A plan of a configuration without stack instances writes a summary, with no
  instances, instead of nothing.

### Command line and exit status

- `explain` lists a variable set in a `variables` block as the `value` of
  its `variable` block, so the path `variables.replicas` becomes
  `variable.replicas.value`. The old path matches nothing and its error names
  the new one.
- Usage errors, such as an unknown flag, exit with 1 instead of 2, so that 2
  only ever means a plan with changes under `--detailed-exitcode`. A crash
  exits with 1 too.
- An unknown help topic, arguments after a help topic, and an unknown
  subcommand of `completion` are usage errors. They used to print help and
  exit with 0.
- An empty `--exclude` value, as from an unset shell variable, is an error.
  It used to be ignored, and the run went on with every instance.
- `fmt` reports read and write failures as diagnostics. With `--check` and
  `--diagnostics` other than `text`, each unformatted file is an error
  diagnostic instead of a summary.
- `--diagnostics github` names files relative to the root of the repository,
  so that annotations land on the right lines in a job that runs in a
  subfolder.

### JSON output

- inspect names an instance's stack `stack` instead of `name`, and
  `explain --json` names the instance ID `id` instead of `instance`.
- `tool` in `plan --summary json` is an object, as in inspect, instead of the
  tool's name. Read `.tool.name`.
- `dir` in every JSON output is the instance's folder relative to the stacks
  folder, with forward slashes. Join it to inspect's `stacks_dir` before
  passing it to `cd` or `tofu -chdir`.
- `path` in `explain --json` has the parts the path argument of `explain`
  takes, as in `["backend", "s3", "bucket"]`. The block header form moved to
  `hcl_path`.
- inspect writes each app output as an object with its `description`, and
  `sensitive` when set, instead of the description alone.
- inspect and explain show a string that references a secret or an output
  as template source, with a literal `${` or `%{` escaped, and numbers with
  every digit they have.
- Every JSON output, and the text output of `explain`, writes `<`, `>` and
  `&` as they are instead of as `\u003c`, `\u003e` and `\u0026`, so that a
  version constraint such as `~> 4.0` reads as written.

### CI guide

- If you copied the workflows of the
  [CI guide](https://opencurdle.remming.fi/guides/continuous-integration/),
  compare them with the current guide. Its lint loop now finds stack folders
  with the default `dir`, and its plan job posts a comment only when there is
  a summary.

## 0.0.3

Notes in this file start with the release after 0.0.3. The GitHub releases of
0.0.3 and earlier list their commits.
