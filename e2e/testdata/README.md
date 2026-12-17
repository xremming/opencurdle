# End-to-end scripts

Every `.txtar` file here is one end-to-end case. It is a
[testscript](https://pkg.go.dev/github.com/rogpeppe/go-internal/testscript)
script: commands first, then the files of the case, each after a
`-- path --` line. The files are written to a fresh work folder, which is
where the commands run.

```text
# What the case checks, as a comment.

curdle generate
cmp stacks/dev_app/config.tf.json want/config.tf.json

[tool] curdle plan
[tool] stdout 'terraform_data.app will be created'

-- curdle.hcl --
env "dev" {}
...
-- want/config.tf.json --
```

## Commands

On top of [testscript's own commands](https://pkg.go.dev/github.com/rogpeppe/go-internal/testscript#hdr-Script_language)
such as `cmp`, `stdout`, `stderr`, `exists`, `cd` and `env`:

| Command | What it does |
|---|---|
| `curdle args...` | Runs the built binary. It must succeed; `! curdle` must fail. |
| `tf args...` | Runs the OpenTofu or Terraform of the current variant. Guard the line with a tool condition. |
| `status N` | Checks the exit status of the last `curdle` or `tf` command. |

`curdle apply` is refused. The tools run only commands that leave state
alone, such as `init`, `plan`, `validate`, `show` and `console`, including
when curdle runs them; any other, such as `apply`, `destroy`, `refresh` or
`test`, is refused. The list is `safeCommands` in
[`variants_test.go`](../variants_test.go).

## Tool variants

A script that uses a tool runs once per tool variant, as subtests such as
`minimal/tofu-1.13.11` and `minimal/terraform-1.17.3`. A script uses a tool
when a line runs `tf` or has a tool condition. Other scripts run once.

`CURDLE_E2E_TOOLS` lists the variants, separated by commas:

| Entry | Binary |
|---|---|
| `tofu`, `terraform` | The one in `PATH`. A mise shim is resolved to the version that `mise.toml` pins. |
| `tofu@1.11`, `terraform@1.16.7` | The release that mise resolves the version to. mise installs it if needed. |
| `tofu=/path/to/tofu` | The given binary, such as a local build. |

`mise run test:e2e` runs the pinned OpenTofu and Terraform, and so does the
CI workflow. The e2e-versions workflow runs the three newest minor versions
of each tool, and the newest prerelease of each, when one is out, without
failing CI. Without any variant, the lines with tool conditions are skipped,
so `go test ./...` needs neither tool nor the network.

In a variant, `curdle` runs the variant's binary for a configuration without
a `terraform` block, since the generated files must work with both tools. A
configuration with a `terraform` block runs only in Terraform variants: in an
OpenTofu variant, Terraform is a stub that fails, so guard such lines with
`[terraform]`.

## Conditions

| Condition | True when |
|---|---|
| `[tool]` | The script runs in any variant. |
| `[tofu]`, `[terraform]` | The variant is that tool. |
| `[tofu:>=1.13]`, `[terraform:<1.16]` | The variant is that tool, in a version from 1.13 on, or before 1.16. |

Use a version condition for a step that needs a feature some versions lack.
Prereleases and development builds count as the release they lead to, so
`1.14.0-beta1` and `1.14.0-dev` satisfy `[tofu:>=1.14]`. Negate a condition
with `!`, as in `[!terraform]`.

Use only providers that touch nothing outside the work folder, such as the
built-in `terraform_data`, `local`, `random`, `null` or `tls`, and the `local`
backend, or `-backend=false`.

## Expected output

`cmp` compares output or a file with a file of the case. Leave the expected
file empty and run `go test ./e2e -update` to fill it in, and review the
result like any other change. Every variant must produce the same output, so
the first variant updates the script, and output that differs between tools
is better checked with patterns: `stdout 'regexp'`.
