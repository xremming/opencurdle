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

[tofu] curdle plan
[tofu] stdout 'terraform_data.app will be created'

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
| `tofu args...`, `terraform args...` | Runs OpenTofu or Terraform. Guard the line with `[tofu]` or `[terraform]`. |
| `status N` | Checks the exit status of the last `curdle`, `tofu` or `terraform` command. |

`curdle apply` is refused, and so are the tools' commands that change state,
such as `apply`, `destroy` and `import`, including when curdle runs them.

## Conditions

`[tofu]` and `[terraform]` are true when the tool is enabled with
`CURDLE_E2E_TOOLS=tofu,terraform`, as `mise run test:e2e` and CI do. Without
it, those lines are skipped, so `go test ./...` needs neither tool nor the
network. `CURDLE_E2E_TOFU` and `CURDLE_E2E_TERRAFORM` name the binaries when
they are not the ones in `PATH`.

Use only providers that touch nothing outside the work folder, such as the
built-in `terraform_data`, `local`, `random`, `null` or `tls`, and the `local`
backend, or `-backend=false`.

## Expected output

`cmp` compares output or a file with a file of the case. Leave the expected
file empty and run `go test ./e2e -update` to fill it in, and review the
result like any other change. Short checks read better as patterns:
`stdout 'regexp'`.
