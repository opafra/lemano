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

Linting uses [golangci-lint](https://golangci-lint.run), at the version
`GOLANGCI_LINT_VERSION` in the [Makefile](Makefile) (the one CI runs), with
the configuration in [.golangci.yml](.golangci.yml):

```sh
golangci-lint run ./...
```

### Using make

The [Makefile](Makefile) wraps the same commands. `make lint` needs
golangci-lint, and warns when the installed version is not the one CI runs.

| Target | What it does |
|---|---|
| `make deps` | Downloads the Go modules |
| `make build` | Builds the static binaries into `bin/`: `lemano` and `lemano-ansible`, which must stay in the same folder |
| `make test` | Runs the unit tests with the race detector |
| `make lint` | Runs golangci-lint |
| `make fmt-check` | Fails if a Go file is not formatted with `gofmt` |
| `make tidy-check` | Fails if `go mod tidy` would change `go.mod` or `go.sum` |
| `make verify` | Checks downloaded modules against `go.sum` |
| `make vuln` | Runs `govulncheck` at a pinned version |
| `make headers` | Checks that source files carry the licence header |
| `make docs` | Rewrites the command reference pages under `docs/reference/cli/` from the commands' help |
| `make docs-check` | Fails if those pages are out of date (part of `make check`, and of CI) |
| `make test-collection` | Runs the unit tests of the Ansible collection's plugin (needs Python 3 and ansible-core) |
| `make test-collection-docker` | Runs the same tests in a container built from `lab/images/ansible-runner`, which has both (needs Docker; what CI runs) |
| `make shellcheck` | Checks every `.sh` file with [ShellCheck](https://www.shellcheck.net) as POSIX `sh` (needs `shellcheck`; CI runs it from a pinned image) |
| `make lab-up` | Builds and starts the test lab (needs Docker) |
| `make lab-down` | Stops the lab and deletes its state |
| `make test-integration` | Runs the integration tests against the running lab |
| `make test-e2e` | Runs the fast end-to-end tests of the binary against the running lab (`go test -short`) |
| `make test-e2e-full` | Runs every end-to-end test, the slow hand-change scenarios too (what CI runs) |
| `make test-e2e-select` | Prints the end-to-end tests that your changes since `BASE` (default `main`) reach, and why |
| `make test-e2e-changed` | Runs those tests (what a pull request runs in CI) |
| `make test-e2e-shards` | Lists the shards the whole end-to-end suite is split into, and what each runs |
| `make lab-up-shard SHARD=name`, `make test-e2e-shard SHARD=name` | Start only the hosts of one shard, and run its tests (what one CI job runs) |
| `make test-e2e-docker` | Runs the end-to-end tests in a container on the lab's network |
| `make test-e2e-ansible-docker` | Runs every end-to-end test in a container on the lab's network that also has `ansible-core`, so that the tests that use a real Ansible run |
| `make check` | Runs every check except the lab and the integration tests |
| `make site` | Builds the website into `site/public` (needs Hugo extended 0.169.0 or later and Go); fails on any warning and on a link to a docs page that does not exist |
| `make site-serve` | Serves the website at `http://localhost:1313` and rebuilds it on every change |

The website's documentation pages are read from `docs/` when the site is
built: edit the files in `docs/`, never a copy. A link from one docs page
to another is a relative link to its `.md` file, as GitHub reads it.

### The test lab

The integration tests run against real Linux hosts: Debian 12 and 13, Ubuntu
24.04 and 26.04, and Rocky Linux 9, each with systemd as PID 1 and `sshd`,
plus a Debian 12 host where the `lemano` account has no `sudo`. They are
containers, started with Docker and Compose. Docker is needed only for the
lab; the unit tests and `make check` do not use it.

```sh
make lab-up              # or: sh lab/up.sh
make test-integration
make lab-down            # or: sh lab/down.sh
```

`lab/up.sh` needs only a POSIX shell and `docker`. It builds the images (this needs
network access), makes a throwaway SSH key, starts the hosts on a Docker
network that has no route to the outside and no published ports, waits for
systemd on each host, and writes one target file per host into `lab/.state/`.
The tests read those files and never pin a host key beforehand, so they
exercise the pinning. Two more hosts serve the jump host tests: a bastion,
and a host on a second internal network that only the bastion reaches;
their addresses are in `lab/.state/jump/addresses`.
The end-to-end tests that read an ssh configuration need an OpenSSH client
where they run, and are skipped without one.

The hosts run privileged, which systemd needs inside a container, and are
for the lab only. Ubuntu 26.04 (systemd 259) does not start on a Docker
daemon that uses cgroup v1; `lab/up.sh` skips it there and says so, and
the tests skip it.

On a machine with AppArmor's `unix-chkpwd` profile (Ubuntu 24.04 and
later), that profile also applies inside the lab's containers and lacks
the capability to read the RHEL hosts' `/etc/shadow`, so logins to the
Rocky hosts fail. Add it through the profile's local file:

```sh
echo "capability dac_read_search," | sudo tee /etc/apparmor.d/local/unix-chkpwd
sudo apparmor_parser -r /etc/apparmor.d/unix-chkpwd
```

The hosts are reachable by their addresses on the lab network. On Linux the
tests can run on the host as above. Where Docker runs in a virtual machine
(Docker Desktop), run them in a container joined to the network `lemano-lab`
instead, for example:

```sh
docker run --rm --network lemano-lab -v "$PWD:/src" -w /src \
  golang:1.27.5 make test-integration
```

#### Moving the lab's package snapshots

The hosts' packages are fixed, so that the golden documents in
`test/integration/testdata/golden/` describe the same hosts on every machine
and in CI, whatever the distributions publish later. Each base image is
pinned by digest, and the packages installed on top of it come from the
archive as it was on the base image's date:

| Image | Pin | Where it is set |
|-------|-----|-----------------|
| Debian 12 and 13 | `APT_SNAPSHOT`, a time on `snapshot.debian.org` | `ARG` in the image's `Dockerfile` |
| Ubuntu 24.04 and 26.04 | `APT_SNAPSHOT`, a time on `snapshot.ubuntu.com` | `ARG` in the image's `Dockerfile` |
| Rocky Linux 9 | `ROCKY_MINOR`, the minor release whose `vault` tree is used | `ARG` in `rocky-9/Dockerfile` |

`lab/images/common/apt-snapshot.sh` installs from the snapshot without
changing the image's own apt configuration. Rocky publishes no dated
snapshots, but moves a minor release to its vault once the next one is out,
and that tree no longer changes; `rocky-9/vault.repo` points dnf at it for the
build only. A snapshot or a vault tree that is missing fails the build.

To move a host forward, change its base image (tag and digest) and its pin in
one commit, rebuild the lab (`make lab-up` builds the images again), record the
golden documents again and commit them in the same change:

```sh
make lab-up
go test -count=1 -tags integration -run TestGoldenDocuments ./test/integration/ -update
git diff test/integration/testdata/golden/
```

For a Debian or Ubuntu image, `APT_SNAPSHOT` is the day of the base image's
tag as `YYYYMMDDT000000Z`. For Rocky, take the newest minor release already
listed under `https://dl.rockylinux.org/vault/rocky/`, together with the base
image of that minor. The diff of the golden documents should hold only what the
new package versions explain; CI builds the same images from the same pins, so
it sees the same documents as the local lab.

`lab/vm/seed.sh` writes the cloud-init data, a throwaway key and a target file
for a Debian 12 or a Rocky Linux 9 virtual machine into `lab/.state/vm/`
(`sh lab/vm/seed.sh 2222 rocky-9`), for the tests that containers cannot do:
a reboot (they share the host kernel's boot ID), and, on Rocky, which enforces
SELinux, the label of a file a revert writes back. The script says how to
boot the VM; run the tests against it with `LEMANO_LAB_STATE=lab/.state/vm`,
and the end-to-end tests also with `LEMANO_E2E_REBOOT=1`. The tests that
need the machine (`TestReboot`, `TestRevertTrialReboot`, `TestRevertSELinux`)
skip without that variable; the last one also skips where SELinux does not
enforce. The VM workflow (`.github/workflows/vm.yml`) boots both images; the
Rocky one runs only these tests.

### End-to-end tests

`test/integration` checks the engine's packages against the lab. The tests in
`test/e2e` check the program: they build `lemano`, run it as a user would
(`init`, `discover`, `history`, `verify`, `unlock`, and so on) and assert on
its exit codes, on its `-o json` output and on the files it writes. Human
output is matched loosely. Each test runs the binary with a home and XDG
folders of its own, so with its own store, key and `known_hosts`; the only
thing tests share is the lab's hosts. Tests run in parallel; each one takes a
lease on the hosts it uses (`test/e2e/lease_e2e_test.go`), shared when it only
reads them. A test that changes a host (its host name, its machine ID) holds
the host alone, puts it back when it ends, and a test that forgets its lease
fails.

```sh
make lab-up
make test-e2e            # the fast tests; on Linux, or anywhere the lab's network is reachable
make test-e2e-full       # every test, the slow hand-change scenarios too
make test-e2e-docker     # in a container on the lab's network (Docker Desktop)
make lab-down
```

`make test-e2e` fails with a message when the lab is not running. Calling
`go test -tags e2e ./test/e2e/...` directly skips the tests that need a host
when there is no lab state, and still runs the rest. Two variables change
what is tested: `LEMANO_BINARY` names a binary to test instead of building
one, and `LEMANO_LAB_STATE` names another folder of target files
(`lab/.state/vm` for the virtual machine). `make test-e2e-docker` runs the
`tests` service of `lab/compose.yaml`; it fetches the Go modules in a first
step and then runs the tests without a route to the outside.

#### Running only the tests a change reaches

The whole suite takes the better part of an hour, and the tests that change a
host queue for it, so run the tests your change can affect:

```sh
make test-e2e-select     # print the tests, and which changed file chose each
make test-e2e-changed    # run them (BASE=main by default; BASE=origin/main in a fork)
```

The changes are the files that differ from the merge base with `BASE`:
committed, staged, unstaged, and new files that git does not ignore. Each test
is listed in `test/e2e/selection/table.go` with the paths of the code it
exercises, and a changed file selects the tests that list it:

- a changed file that no test lists selects the whole suite, and the output
  names the file; so does a change under `lab/`, or to `go.mod` or `go.sum`;
- changes only under `docs/`, `site/`, to Markdown files, to unit tests or to
  other files that no end-to-end test depends on select nothing;
- a changed end-to-end test file selects its own tests, and the tests that use
  a function, type or variable it declares;
- the smoke tests (a few seconds each, shared hosts only) are added to every
  selection that is not empty, because they exercise what every pass uses.

The table gives each test labels: `smoke`; `slow` (minutes alone); `exclusive`
(holds a lab host to itself); `disruptive` (changes one of the lab's shared
hosts and puts it back). The pull request checks run the selection; the whole
suite runs every night and when started by hand, and should be run before a
release or when a maintainer asks for it (`make test-e2e-full`).

To add a test, add its entry to the table: its name, its file, its labels, and the
repository-relative globs of the code it runs (`**` crosses folders, `{a,b}` is either), as narrow
as is safe. The unit test in `test/e2e/selection` fails for a test that is
missing from the table, an entry that names no test, a pattern that matches no
file, and a smoke set that has grown too long. Run it with `make test`.

The tests that import an Ansible inventory and ask Ansible for passwords use a
real `ansible-inventory`, `ansible` and `ansible-vault`, and are skipped
where those are not on `PATH`, which is the case in the usual test image.
`lab/images/ansible-runner` builds an image with `ansible-core` added to the
Go toolchain's image, installed from `requirements.txt`, where every file is
pinned by hash (`pip install --require-hashes`). To run every end-to-end test
in it, on the lab's network:

```sh
make lab-up
make test-e2e-ansible-docker
```

To change the version, install the new `ansible-core` in a throwaway
container, list its dependencies, and write each package's hashes from PyPI
(`https://pypi.org/pypi/<package>/<version>/json`) into `requirements.txt`;
take releases at least a week old, and check that the build and the tests
pass. Both Ansible and the lab's hosts are needed for these tests, so they run
in CI's Lab job, in that image, and nowhere else.

#### Shards

The whole suite does not fit one standard CI runner, so CI splits it into
shards, one job each, run side by side. A shard starts only the lab hosts its tests use (`LEMANO_LAB_HOSTS`
names them for `lab/up.sh`; `make lab-up` still starts every host) and runs
only its tests. Each shard has its own copy of the hosts, so the tests of two
shards never queue for one host. The shards are in
`test/e2e/selection/shards.go`:

```sh
make test-e2e-shards                    # what each shard starts and runs
make lab-up-shard SHARD=ansible-3       # build and start its hosts
make test-e2e-shard SHARD=ansible-3     # run its tests
```

A test goes to the shard that starts the hosts it names. The tests that go
over every host with a target file (a read or a hand change of each kind on
each platform) are in `EveryHost` and run in each of the three `base-` shards,
each on its own hosts. The unit test in `test/e2e/selection` fails for a test
that is in no shard or in two, and for a test whose shard does not start a
host the test names (it reads the tests' code to find them), so a new test
cannot fall outside the shards. The shards are balanced by the time their tests
took in a recorded run: `go run ./test/e2e/selection -report LOG` reads the
output of a `go test -v` run of the whole suite and prints the work of each
shard, so a shard that has grown can lose a test.

The tests that reboot the virtual machine or need its SELinux policy run only
with `LEMANO_E2E_REBOOT=1`, against the machine's target files; containers
cannot reboot and do not enforce SELinux. They are labelled `VM` in the table
and belong to no shard.

## Continuous integration

Every pull request runs the workflows in [.github/workflows](.github/workflows):

- **CI**: build, unit tests with the race detector, golangci-lint, formatting,
  `go.mod` and `go.sum` tidiness, `go mod verify`, licence headers, static
  builds for `linux/amd64` and `linux/arm64`, and a build for macOS. Each
  job runs only when the change touches the files it checks: a change to
  the documentation alone runs the formatting, header and reference checks.
  A change to `go.mod`, `go.sum`, the `Makefile` or the workflow runs them
  all.
- **govulncheck**: known vulnerabilities in the code and its dependencies. It
  also runs every night, so a new advisory can fail a build with no code change.
- **Lab**: starts the test lab and runs the integration tests and the
  end-to-end shards (see above) that the change reaches; the whole suite runs
  every night and when started by hand. The job named `lab` stands for all of
  them.
- **CI** also builds a snapshot release with GoReleaser (the job named
  `release`) when `.goreleaser.yaml`, the release workflow, the image's
  `docker/` folder or a program under `cmd/` changes, so a broken
  configuration, package or Dockerfile fails a pull request and not a tag.
  The snapshot builds the image for both platforms and does not push it.
- **Collection**: the Ansible collection's unit tests and `ansible-test
  sanity` on ansible-core 2.20, 2.21, 2.22 and the development branch. The
  development branch may fail. It runs only when the collection changes,
  and every week.

These must pass before a pull request is merged. A separate nightly job boots
a Debian 12 and a Rocky Linux 9 virtual machine for the reboot and SELinux
tests; it does not run on pull requests. Workflows run with a read-only
token, and every action is pinned to a full commit SHA; keep it that way in
changes to the workflow files.

## Releasing

For maintainers. A release is made by pushing a version tag; the
[release workflow](.github/workflows/release.yml) does the rest.

1. Choose a commit on `main` whose CI and Lab runs passed. Tag only that
   commit. In it, `CHANGELOG.md` has the version's section: rename
   `Unreleased` to `X.Y.Z (YYYY-MM-DD)` and start a new, empty
   `Unreleased` above it. The release's notes on GitHub are that section,
   followed by the install command; a tag without it stops the release
   before anything is built.
2. Tag a release candidate first, with a signed, annotated tag:
   `git tag -s vX.Y.Z-rc.1 -m "vX.Y.Z-rc.1"`, then `git push origin vX.Y.Z-rc.1`.
   A tag with a suffix such as `-rc.1` is marked a pre-release and is not
   sent to the Homebrew tap.
3. The workflow builds the Ansible collection's tarball with the tag's
   version, then the archives for Linux and macOS and the `.deb` and
   `.rpm` packages for Linux, writes `checksums.txt` (which lists all of
   them, the tarball included), signs it, attests the files and creates a
   **draft** release whose notes are the version's section of
   `CHANGELOG.md`. The workflow also pushes the container image
   `ghcr.io/opafra/lemano` for both Linux platforms with its SBOM and
   provenance, signs it by digest and attests it. The image is pushed when
   the tag is, not when the draft is published. The job `verify` then
   checks the draft as a user would: it downloads the files, verifies them
   with the install page's commands, runs `scripts/install.sh` (the
   install script the website serves) and the archive's programs, installs
   the collection, the `.deb` and the `.rpm`, runs the image and checks
   that a release candidate left `latest` alone. Publish nothing while it
   fails. A release candidate gets the notes of the version it leads to.
4. When it is right, delete the candidate's draft; its tag stays. Then tag
   `vX.Y.Z` the same way on the same commit, wait for `verify` again and
   publish its draft; once the tap exists, the workflow also updates the
   formula in `opafra/homebrew-tap`. The image of a final tag also gets
   the tag `latest`; a release candidate never moves it.

The Homebrew tap is optional. The workflow reads its token from the
repository secret `HOMEBREW_TAP_TOKEN`, a token with write access to the
contents of `opafra/homebrew-tap` only; while the secret is empty, a
release does not touch the tap and nothing else changes. A published
release and its tag are never changed: a fix is a new version.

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

This adds a `Signed-off-by:` line with the name and email address of your
git configuration, which must match the commit author. The name can be any
known identity, such as the name you use on GitHub; anonymous contributions
cannot be accepted. The email address can be your GitHub `noreply` address.
Pull requests with commits that are not signed off cannot be merged.

## Pull requests

- One logical change per pull request. Changes that build on each other
  are submitted one after another.
- Pull requests are squash-merged, so the title becomes the commit subject
  on `main`. Write it in the commit format above.
- In the description, say what changes and why, link the issue it
  addresses (`Closes #123`), and explain how it was tested.
- Add or update tests with the code, and update the documentation in the
  same pull request.
- A change users will notice adds a line under `Unreleased` in
  [CHANGELOG.md](CHANGELOG.md): what changes for them, in their words,
  with the pull request's number. Internal changes (tests, CI,
  refactoring) add none.
- `make lint` and `make test` (or their Go equivalents) pass.

For larger changes, please open an issue or a discussion first, so the
approach can be agreed before you spend time on it.

## Licensing

By contributing, you agree that your contribution is licensed under the
licence of the files you change: `Apache-2.0`, except `GPL-3.0-or-later`
for `integrations/ansible/collection/`,
`internal/integrations/ansible/scan.py` and
`internal/integrations/ansible/evalcallback.py`. The website
in `site/` carries its fonts under the SIL Open Font License and its
search library under Apache-2.0, each with its licence file beside it.
New files start with an SPDX header, for example in Go:

```go
// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: Apache-2.0
```
