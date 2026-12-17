# Multi-env example

A realistic OpenCurdle setup for a made-up company, Acme. It is also the
generator's acceptance test: the generated files in the committed `stacks/`
folder are the expected output, and CI fails when generating them again gives
a different result.

## What it shows

- Seven envs. `global` and `tools` share one cloud project, because envs are
  deployment targets, not cloud accounts. `backups` keeps its state in a bucket
  of its own, and `local` keeps it on disk.
- `dev`, `staging` and `prod` are ordered with `after`, so every prod stack
  runs after every staging stack.
- Stacks that run in several envs, with per-env overrides: more subnets and a
  larger database in prod, and different `needs` on developer machines.
- `include_with_dependents` on the `projects` stack, which every other stack
  needs: those of the other envs through env order, and `dns`, in the same
  env, through `needs`.
- Secrets in provider configuration (`keycloak`) and in `environment` blocks
  (`dns`, `ci-runners`), read with `pass` when OpenTofu runs.
- A JSON data file, `data/tenants.json`, read once and passed to the stacks
  that need the tenants.
- A stack without an app: the resources of `backup-storage` are in a
  hand-written `main.tf` in its stack folder, which reads root variables that
  the configuration declares, such as a typed `tenants` variable.
- A provider alias: the `api` stack also uses `provider.google.shared` to
  publish DNS records in the shared project, and its app receives it.
- Two versions of one provider: the `ci-runners` stack requires
  `required_provider.github_v5`, the previous major version of the GitHub
  provider, while the configuration stays shared.
- A remote app source with a version, and literal `${...}` placeholders passed
  to a module.

## Try it

From the repository root:

```bash
go run ./cmd/curdle list --dir examples/multi-env
go run ./cmd/curdle graph --dir examples/multi-env prod/api | dot -Tsvg > graph.svg
go run ./cmd/curdle check --dir examples/multi-env
```

After an intended change to the generator or to this configuration, update the
expected output with:

```bash
go run ./cmd/curdle generate --dir examples/multi-env
```

Every folder under `stacks/` is plain OpenTofu: it works with `tofu` alone,
without OpenCurdle. `mise run lint:tofu-validate` checks that with
`tofu validate` in every folder but `tools_ci-runners`, whose app,
`acme/ci-runners/google`, is a made-up registry module that cannot be
installed.
