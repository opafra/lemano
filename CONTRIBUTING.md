<!--
SPDX-FileCopyrightText: The Lemano Authors
SPDX-License-Identifier: AGPL-3.0-only
-->

# Contributing to Lemano

Thank you for your interest in Lemano. This page explains how to build and
test the code and how to submit a change.

## Building and testing

You need Go at the version named in [go.mod](go.mod) and git. With the
standard Go toolchain:

```sh
go build ./...
go test -race ./...        # the race detector needs cgo and a C compiler
go vet ./...
gofmt -l .                 # prints nothing when everything is formatted
go mod tidy -diff          # prints nothing when go.mod and go.sum are tidy
go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...
```

Linting uses [golangci-lint](https://golangci-lint.run) v2 with the
configuration in [.golangci.yml](.golangci.yml):

```sh
golangci-lint run ./...
```

### Using make

The [Makefile](Makefile) wraps the same commands. `make lint` needs
golangci-lint and `make reuse` needs the [REUSE tool](https://reuse.software).

| Target | What it does |
|---|---|
| `make deps` | Downloads the Go modules |
| `make build` | Builds a static binary into `bin/lemano` |
| `make test` | Runs the unit tests with the race detector |
| `make lint` | Runs golangci-lint |
| `make fmt-check` | Fails if a Go file is not formatted with `gofmt` |
| `make tidy-check` | Fails if `go mod tidy` would change `go.mod` or `go.sum` |
| `make verify` | Checks downloaded modules against `go.sum` |
| `make vuln` | Runs `govulncheck` at a pinned version |
| `make reuse` | Checks licence and copyright headers with the REUSE tool |
| `make check` | Runs all of the above |

Integration tests that run Lemano against containerised Linux hosts will
also use Docker. They are not part of the repository yet.

## Dependencies

Lemano holds SSH access to servers, so new dependencies are added with
care. A pull request that adds a module explains why it is needed. Require
tagged releases that are at least seven days old, never pseudo-versions, and
no `replace` directives. An untagged module that a dependency itself requires
is accepted only with a reason in the pull request. Do not disable the Go
checksum database.

## Commit messages

Commits follow [Conventional Commits](https://www.conventionalcommits.org/),
with the Go package as the scope:

```
feat(store): add hash chain verification
fix(ssh): refuse changed host keys
docs: describe the key backup procedure
```

- Types: `feat`, `fix`, `docs`, `test`, `refactor`, `perf`, `build`, `ci`,
  `chore`. Mark a breaking change with `!` after the type or a
  `BREAKING CHANGE:` footer.
- The subject is lowercase after the colon, has no trailing period, and
  stays under about 72 characters.
- Add a body only when the reason for the change is not obvious from the
  subject: a few lines wrapped at 72 characters, then `Fixes #123` if it
  closes an issue.

## Developer Certificate of Origin

Every commit must be signed off under the
[Developer Certificate of Origin](https://developercertificate.org/), which
certifies that you wrote the change or otherwise have the right to submit
it under the project's licence. Sign off with:

```sh
git commit -s
```

This adds a `Signed-off-by:` line with your name and email address, which
must match the commit author. Pull requests with commits that are not
signed off cannot be merged.

## Pull requests

- One logical change per pull request. Changes that build on each other
  are submitted one after another.
- Pull requests are squash-merged, so the title becomes the commit subject
  on `main`. Write it in the commit format above.
- In the description, say what changes and why, link the issue it
  addresses (`Closes #123`), and explain how it was tested.
- Add or update tests with the code, and update the documentation in the
  same pull request.
- `make lint` and `make test` (or their Go equivalents) pass.

For larger changes, please open an issue or a discussion first, so the
approach can be agreed before you spend time on it.

## Licensing

By contributing, you agree that your contribution is licensed under the
licence of the files you change: `AGPL-3.0-only` for the engine and the
command-line tool, `Apache-2.0` for `schemas/`. New files start with an
SPDX header, for example in Go:

```go
// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only
```
