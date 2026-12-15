# Contributing to OpenCurdle

## Tools

Every tool the project uses is pinned in [`mise.toml`](mise.toml): Go,
Node.js for the documentation site, OpenTofu, the linters and the git hook
runner. CI installs the same versions. With [mise](https://mise.jdx.dev)
installed, run this in the repository:

```bash
mise install
```

## Checks

Each check is a mise task, and CI runs the same tasks:

| Task | What it does |
|---|---|
| `mise run lint:go` | golangci-lint: linters from [`.golangci.yml`](.golangci.yml), and gofumpt and goimports formatting. |
| `mise run lint:actions` | actionlint and zizmor on the GitHub Actions workflows. |
| `mise run lint:markdown` | rumdl on every Markdown file, with [`.rumdl.toml`](.rumdl.toml). |
| `mise run lint:typos` | typos on code and documentation, with [`_typos.toml`](_typos.toml) for accepted words. |
| `mise run lint:tofu` | `tofu fmt -check` and `tofu validate` on the example's apps. |
| `mise run lint` | Every linter above. |
| `mise run test` | The Go tests with the race detector. |
| `mise run check:example` | Checks that the example's committed generated files are up to date. |
| `mise run docs:build` | Builds the documentation site, which also checks its internal links. |
| `mise run ci` | Everything CI runs. |

`mise run fmt` formats Go code and the example's OpenTofu files.

## Git hooks

[lefthook](https://lefthook.dev) runs the checks before commits and pushes.
Install the hooks once per clone:

```bash
lefthook install
```

- **pre-commit** runs the linters that match the staged files, the typo
  check, and the example check when Go code or the example changes.
- **pre-push** runs the tests, validates the example's apps, and builds the
  documentation site when it changed.

The hooks run the mise tasks, so a check that fails in CI fails in the hooks
too. To skip them once, for example for a work-in-progress commit, use
`git commit --no-verify`.

## The example

[`examples/multi-env`](examples/multi-env) is the generator's golden test:
its `stacks` folder is committed output. After an intended change to the
generator or to the example's configuration, regenerate it and review the
diff:

```bash
go run ./cmd/curdle generate --dir examples/multi-env
```

## Style

- The project is OpenCurdle and the command is `curdle`, as with OpenTofu and
  `tofu`. Prose, comments and messages say OpenCurdle; `curdle` appears only
  where it is typed, such as in commands and file names like `curdle.hcl`.
- Comments, log messages and documentation use full sentences with capital
  letters and periods. Comments explain why, not what.
- Error messages follow Go's style: lowercase, without a trailing period.
  User-facing diagnostics are full sentences.
- Commit summaries are at most 72 characters, in the imperative mood, without
  a trailing period.
