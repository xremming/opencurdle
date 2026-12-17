# Contributing to OpenCurdle

## Tools

Every tool the project uses is pinned in [`mise.toml`](mise.toml): Go,
Node.js for the documentation site, OpenTofu, the linters and the git hook
runner. CI installs the same versions. With [mise](https://mise.jdx.dev)
installed, run this in the repository:

```bash
mise install
```

[Dependabot](.github/dependabot.yml) opens a pull request each week for the
Go modules, the GitHub Actions and the documentation site's npm packages. It
does not read `mise.toml`, so update the tools there by hand: this lists the
newer releases, and `mise upgrade --bump` writes them to `mise.toml`.

```bash
mise outdated --bump
```

## Checks

Each check is a mise task, and CI runs the same tasks:

| Task | What it does |
|---|---|
| `mise run lint:go` | golangci-lint: linters from [`.golangci.yml`](.golangci.yml), and gofumpt and goimports formatting. |
| `mise run lint:actions` | actionlint and zizmor on the GitHub Actions workflows, and zizmor on the Dependabot configuration. |
| `mise run lint:markdown` | rumdl on every Markdown file, with [`.rumdl.toml`](.rumdl.toml). |
| `mise run lint:typos` | typos on code and documentation, with [`_typos.toml`](_typos.toml) for accepted words. |
| `mise run lint:tofu-fmt` | `tofu fmt -check` on the example's OpenTofu files. |
| `mise run lint:tofu-validate` | `tofu validate` on the example's apps and on its stacks, with plain `tofu`. |
| `mise run lint:hcl` | `curdle fmt --check` on the example's configuration. |
| `mise run release:check` | `goreleaser check` on [`.goreleaser.yaml`](.goreleaser.yaml). |
| `mise run lint` | Every check above. |
| `mise run test` | The Go tests with the race detector, including the end-to-end scripts without OpenTofu and Terraform. |
| `mise run test:e2e` | The [end-to-end scripts](#end-to-end-tests) with the pinned OpenTofu and Terraform. |
| `mise run test:cover` | The Go tests and the end-to-end scripts, with [coverage](#coverage) of both. |
| `mise run check:example` | Checks that the example's committed generated files are up to date. |
| `mise run docs:build` | Builds the documentation site, which also checks its internal links. |
| `mise run ci` | Everything CI runs. |

`mise run fmt` formats Go code, and the example's OpenTofu files and
configuration.

## Git hooks

[lefthook](https://lefthook.dev) runs the checks before commits and pushes.
Install the hooks once per clone:

```bash
lefthook install
```

- **pre-commit** runs the linters that match the staged files, the typo
  check, and the example check when Go code or the example changes.
- **pre-push** runs the tests, validates the example's apps and stacks,
  builds the documentation site when it changed, and checks the GoReleaser
  configuration when it changed.

The hooks run the same mise tasks as CI, but only some of them, and some
only when the files they look at changed, so a commit that passes the hooks
can still fail in CI. Only CI runs `mise run test:e2e`: pre-push runs the
end-to-end scripts without OpenTofu and Terraform, since running them with
the tools takes minutes and downloads providers. To run everything the CI
workflow runs, use `mise run ci`. To skip the hooks once, for example for a
work-in-progress commit, use `git commit --no-verify`.

## The example

[`examples/multi-env`](examples/multi-env) is the generator's golden test:
the generated files in its `stacks` folder are committed output. After an
intended change to the generator or to the example's configuration,
regenerate them and review the diff:

```bash
go run ./cmd/curdle generate --dir examples/multi-env
```

Two more sets of golden files are rewritten by the tests themselves:

- The output of `curdle list`, `graph` and `explain` for the example, and the
  plan summaries of a made-up run, in
  [`cmd/curdle/testdata`](cmd/curdle/testdata).
- The files generated for the configuration in
  [`internal/config/testdata/acme`](internal/config/testdata/acme), the
  fixture that many unit tests load, in
  [`internal/render/testdata/golden`](internal/render/testdata/golden).

After an intended change to the output, or to either configuration, rewrite
them and review the diff:

```bash
go test ./cmd/curdle ./internal/render -update
```

The list of functions in the
[expressions reference](docs/src/content/docs/reference/expressions.md) is
checked against the functions that expressions can call, so a function added
or removed needs a change to it too.

## End-to-end tests

The tests in [`e2e`](e2e) build the `curdle` binary and run the scripts in
[`e2e/testdata`](e2e/testdata) against it, the way people use it. Each script
is a single file that holds a configuration and the commands to run, with
their expected output. Adding a case needs only a new file;
[`e2e/testdata/README.md`](e2e/testdata/README.md) describes the format.

`go test ./...` runs the scripts without OpenTofu and Terraform, so it stays
fast and offline. `mise run test:e2e` also runs the scripts that need them,
once with each of the versions pinned in `mise.toml`, and CI does the same.
Other versions are tool variants listed in `CURDLE_E2E_TOOLS`; mise installs
them as needed:

```bash
CURDLE_E2E_TOOLS=tofu@1.11,terraform@1.15 mise run test:e2e
```

The [e2e-versions workflow](.github/workflows/e2e-versions.yml) runs the
latest patch of the three newest minor versions of each tool. It also runs
the newest prerelease of each, when one is out, which reports what it breaks
without failing CI. No run ever applies: the tools are run through
wrappers that let through only commands that leave state alone, such as
`init`, `plan` and `validate`, and refuse every other one.

After an intended change to the output, update the expected output in the
scripts and review the diff:

```bash
go test ./e2e -update
```

## Documentation

The site in [`docs`](docs) is built from the pages in
[`docs/src/content/docs`](docs/src/content/docs). Tests in
[`cmd/curdle/docs_test.go`](cmd/curdle/docs_test.go) check their examples:

- Every `hcl` code block must be valid HCL, even one that shows only part of
  a configuration.
- On a page that walks through a whole configuration, such as Getting
  started, every file is a code block with a `title` attribute, its path
  from the root of a made-up repository, which the site shows as the file's
  name. The tests write the `hcl` files, run the `curdle` commands of the
  `console` blocks in the folder of the last `curdle.hcl` and compare their
  output, and compare a titled block in another language, such as a
  generated `json` file, with the file. The configuration must then pass
  `curdle validate`.
- The sample plan summary in the [CLI reference](docs/src/content/docs/reference/cli.md)
  must be what OpenCurdle writes for a made-up run with the same results,
  which the test builds.

Give a block a `title` only on such a page, since its files are written to
one folder. On such a page, a `console` block may only run `curdle`
commands that succeed.

## Coverage

The end-to-end scripts run a binary built on its own, so `go test -cover`
does not count the code they run, and reports code that only they reach,
such as most of the plan summary, as untested. `mise run test:cover` counts
both: it runs every test with coverage, builds the binary for the scripts
with coverage too, and merges the counters. It prints the coverage of each
package and writes `coverage/cover.out`, which you can browse with:

```bash
go tool cover -html=coverage/cover.out
```

The e2e tests build the binary that way when `CURDLE_E2E_COVERDIR` names the
folder for its counters.

## Releases

[`CHANGELOG.md`](CHANGELOG.md) holds the upgrade notes of each release. A
change that rejects a configuration that used to be valid, changes the
generated files, changes an exit status, removes or renames a field of a
JSON output, or otherwise makes a setup that worked fail or behave
differently adds a note under `## Unreleased` in the same commit: in a
sentence or two, what changes for users and what they have to do about it.

Before tagging a release, such as 0.1.0:

1. Move the notes under `## Unreleased` into a new section `## 0.1.0` below
   it, and leave `## Unreleased` empty.
2. Bump the pin in the
   [CI guide](docs/src/content/docs/guides/continuous-integration.md) to
   `"github:xremming/opencurdle" = "0.1.0"`, since the guide uses flags that
   older releases lack. Between releases, `go test ./...` checks that it pins
   the latest release in the changelog.
3. Run `mise run release:notes v0.1.0`, which fails if a step above was
   missed and otherwise prints the notes as the release will show them.
4. Commit the changes.

The release workflow runs the same check on the tag and publishes nothing if
it fails. The notes head the GitHub release, above the list of commits since
the previous tag.

Pushing a tag such as `v0.1.0` runs the
[release workflow](.github/workflows/release.yml), which publishes a GitHub
release with binaries for Linux, macOS and Windows, built by GoReleaser from
[`.goreleaser.yaml`](.goreleaser.yaml), and then the documentation site. It
first runs every check of the [CI workflow](.github/workflows/ci.yml) on the
tagged commit and checks that the commit is on `main`, and publishes nothing
if either fails. Tag a commit on `main`:

```bash
git tag v0.1.0
```

```bash
git push origin v0.1.0
```

A tag with a prerelease part, such as `v0.2.0-rc.1`, publishes a GitHub
prerelease, which is never marked as the latest release, and leaves the
documentation site as it is.

The release notes list the commits since the previous tag. When a release
removes or renames a field of a JSON output, edit the notes on GitHub after
the workflow has published them to call it out, as the
[CLI reference](docs/src/content/docs/reference/cli.md#json-output) promises.

Every release after v0.0.3 has a build provenance attestation for its
archives and `checksums.txt`, which shows that they were built by the release
workflow from the tagged commit. To check an archive:

```bash
gh attestation verify curdle_0.1.0_linux_amd64.tar.gz --repo xremming/opencurdle
```

To see what a release would contain without publishing it,
`mise run release:snapshot` builds the same archives into `dist/`.

Versions follow [semantic versioning](https://semver.org). Until 1.0, a minor
version may change the configuration language or the JSON outputs.

## Architecture

The packages form a pipeline, and each imports only the ones before it:

1. [`internal/config`](internal/config) loads a configuration folder into a
   `config.Config`: every env, and every stack instance with its layers
   merged and its expressions evaluated. It also resolves the dependencies
   between instances and rejects cycles. It imports no other package of the
   project, and it is the only one that reports mistakes in a
   configuration; see [Errors and diagnostics](#errors-and-diagnostics).
2. [`internal/graph`](internal/graph) orders the instances by their
   dependencies and selects the ones a command runs on, from filters,
   `--with-deps` and `include_with_dependents`.
3. [`internal/render`](internal/render) turns instances into the generated
   files of their stack folders, and compares them with, or writes them to,
   the stacks folder.
4. [`internal/runner`](internal/runner) runs OpenTofu or Terraform in the
   stack folders, with the secrets and the plugin cache that each needs, and
   reads the results of plans.
5. [`cmd/curdle`](cmd/curdle) is the command line: it parses flags, runs the
   packages above for each command, and prints diagnostics, diffs and the
   JSON outputs.

Every generated stack folder must work with plain `tofu`, without OpenCurdle
and without the configuration. What OpenCurdle adds when it runs OpenTofu,
such as secrets and the plugin cache, has to be something a user can provide
by hand, such as environment variables, and must not change what a stack
does. The end-to-end tests check this by running the stacks with plain
OpenTofu and Terraform.

A new setting of a layer goes into `layerSchema` in
`internal/config/schema.go`, is evaluated into a field of `Instance` in
`instance.go` and `types.go`, and is shown by `curdle explain`
(`settings.go`) and `curdle inspect` (`cmd/curdle/inspect.go`), besides the
package that uses it. Document it in the configuration reference; the tests
in `cmd/curdle/jsondocs_test.go` fail while a field of the JSON outputs is
missing from the CLI reference.

## Errors and diagnostics

Mistakes in a configuration are `hcl.Diagnostics` produced in
`internal/config`, with a `Subject` that points at what to fix. That way
`--diagnostics` can show them to editors and CI, identical diagnostics of
several stack instances are reported once, and `curdle validate` rejects
everything that generating or running would. The renderer and the runner
return plain errors only for I/O, the environment, such as a secret command
that fails, and broken internal invariants, which start with
`internal error:`.

A configuration that loads without errors guarantees, for every value that
an expression evaluates to, every default of an `optional()` attribute in a
type and every value such a default fills in:

- Every string parses with `config.ParseTemplate`.
- Every secret or output placeholder in a string is backed by a `SecretRef`
  or `OutputRef` mark on the value or on a collection that contains it.
- No map or object key contains a NUL character.
- A value marked as a secret or an output on itself still contains a
  reference to it.
- The values written to the generated files are known and finite.

No backend type, and no label of a block in a provider or backend body,
contains a NUL character either.

Code outside `internal/config` reads placeholders only through
`config.Template`, and does not check them again.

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
