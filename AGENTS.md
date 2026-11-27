# Instructions for coding agents

This file tells automated coding agents how to work in this repository.
Human contributors should read [CONTRIBUTING.md](CONTRIBUTING.md), which
this file follows.

## Build, test, lint

Use the `make` targets:

```sh
make deps        # download modules (needs network)
make build       # static binaries in bin/ (lemano and lemano-ansible)
make test        # unit tests with the race detector
make lint        # golangci-lint with .golangci.yml
make check       # every check, including fmt-check, tidy-check, verify, vuln, headers, docs-check
make docs        # rewrite docs/reference/cli/ after changing a command or its help
make shellcheck  # every .sh file, as POSIX sh (needs shellcheck)
make test-collection         # unit tests of the Ansible collection (needs python3 and ansible-core)
make test-collection-docker  # the same tests in a container (needs Docker)
make lab-up      # start the Docker test lab and write lab/.state/ (needs Docker)
make test-integration   # integration tests against the running lab
make test-e2e           # fast end-to-end tests of the lemano binary against the running lab (-short)
make test-e2e-full      # every end-to-end test, the slow hand-change scenarios too
make test-e2e-select    # print the end-to-end tests the changes since BASE (default main) reach
make test-e2e-changed   # run those tests
make lab-down    # stop the lab
```

They need Go at the version in `go.mod`, a C compiler for the race
detector and golangci-lint at the version in the Makefile
(`GOLANGCI_LINT_VERSION`). A change is ready when `make check` passes.

## Commits and pull requests

- Conventional Commits with the Go package as the scope:
  `fix(ssh): refuse changed host keys`. Lowercase subject, no trailing
  period, under about 72 characters. A short body only when the reason is
  not obvious.
- Every commit is signed off (`git commit -s`, the Developer Certificate of
  Origin).
- Do not add `Co-authored-by` or tool attribution trailers.
- One logical change per pull request; pull requests are squash-merged.
  The description says what changes and why, links the issue and says how
  it was tested.
- Tests and documentation change in the same pull request as the code.

## Go conventions

- Packages are named for the concept they provide (`store`, `wire`,
  `targets`), never `util`, `common` or `helpers`. Each package has a
  package comment.
- Code outside `api/` and `client/` lives under `internal/`.
- Errors are returned, never ignored, and wrapped with context:
  `fmt.Errorf("open store %s: %w", path, err)`. Error strings are lowercase
  without trailing punctuation. No `panic` for normal errors.
- Functions that do I/O take a `context.Context` as the first parameter.
- No global mutable state and no `init()` with side effects.
- Tests sit beside the code, are table-driven, and compare values with
  `github.com/google/go-cmp`. Parsers of outside input have fuzz tests.
  Integration tests carry the `integration` build tag, end-to-end tests the
  `e2e` tag.
- Exported names have doc comments. `gofmt` output only.

## Architecture rules

See [docs/developer-guide/architecture.md](docs/developer-guide/architecture.md).
The rules that must never be broken:

- `cmd/` and `internal/cli` reach the engine only through `api/` and
  `client/`. They never import `internal/engine`, `internal/store` or other
  engine packages. golangci-lint's `depguard` enforces this.
- Secrets never appear in plaintext in the store, in logs, in error
  messages, in test fixtures or on command lines. Credentials are
  references (`agent`, `file:`, `env:`), never values.
- SSH host keys are pinned. An unknown key is refused unless the operator
  accepts it explicitly; a changed key is always refused.
- A host's raw machine ID and boot ID are never stored or logged.
- Nothing is installed on a managed server. Reads write nothing to its
  disk; only `lemano revert` writes, and on Red Hat family servers the
  package read leaves dnf's own cache folder in `/var/tmp`.
- Scripts sent to servers are POSIX `sh` and pass ShellCheck in POSIX
  mode. A kind's step never aborts the pass: what it cannot read becomes
  an error record.
- File content is stored only encrypted; object records hold keyed hashes,
  never a plain hash of content.

## Dependencies

- Do not add a module without a stated reason. Direct requirements use
  tagged releases at least seven days old, never pseudo-versions. An
  untagged indirect requirement needs a reason in the pull request. No
  `replace` directives.
- Never set `GOSUMDB=off`, `GONOSUMDB`, `GOINSECURE` or `GOFLAGS=-insecure`,
  and do not commit a `go.work` file.
- Go tools are run at pinned versions (for example
  `go run golang.org/x/vuln/cmd/govulncheck@v1.9.0`), never `@latest`.

## Licensing

Every new source file (Go, shell, YAML, SQL, Dockerfile, Makefile) starts
with an SPDX header:

```go
// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only
```

Files under `schemas/`, `kinds/` and `skills/` use `Apache-2.0` instead;
files under `integrations/ansible/` and
`internal/integrations/ansible/scan.py` and
`internal/integrations/ansible/evalcallback.py` use `GPL-3.0-or-later`.
Documentation and test data carry no header; the licence file of their
directory applies.
`make headers` checks this.
