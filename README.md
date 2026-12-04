# Lemano

[![CI](https://github.com/opafra/lemano/actions/workflows/ci.yml/badge.svg)](https://github.com/opafra/lemano/actions/workflows/ci.yml)
[![Lab](https://github.com/opafra/lemano/actions/workflows/lab.yml/badge.svg)](https://github.com/opafra/lemano/actions/workflows/lab.yml)
[![License: AGPL-3.0-only](https://img.shields.io/badge/license-AGPL--3.0--only-blue)](LICENSE)

Lemano is a tool for managing Linux servers from what is already on them.
It reads each server over SSH, installs nothing on it, and brings every
package, file, service, user, key, firewall rule, mount and scheduled task
under management on the first read, with nothing to declare first. Each
state is kept as a numbered generation in a local, encrypted,
hash-chained store, so you can see what changed, who changed it, and put
it back.

![A terminal session on web-01: lemano discover lists the servers, state list shows the resources that define web-01, diff shows a new root key, a new firewall port and nginx.conf changed by alice, and revert puts all three back as a trial, kept after a fresh login.](docs/demo/lemano.gif)

Use Lemano to:

- Know what is on a server: every resource, read in one command, with no
  agent and nothing to write first
- See every change and who made it: an Ansible run, the package manager,
  or a person through sudo, with their command
- Put files and kernel parameters back, from a plan you approve, with a
  trial that undoes itself if you lose access or the server reboots
- Check your servers against your Ansible playbooks: in sync, drifted,
  missing, or managed by none of them

## Status

Lemano is in early development: commands, file formats and the store
layout can still change before version 1.0. There is no release yet:
until the first one, build from source as
[getting started](docs/getting-started.md#install) shows.

## Install

```sh
curl -fsSL https://github.com/opafra/lemano/releases/latest/download/install.sh | sh
```

The script installs `lemano` and `lemano-ansible`, the Ansible
integration, in `~/.local/bin` after checking the archive's SHA-256,
without `sudo`. The [install page](site/content/install.md) has the
`.deb` and `.rpm` packages, the container image `ghcr.io/opafra/lemano`,
`go install`, and how to read the script or verify a download first.

## Quick start

If `ssh web-01` already works from your machine, describe the server in a
target file:

```yaml
# targets/web-01.yaml
apiVersion: lemano.dev/v1alpha1
kind: Target
metadata:
  name: web-01
spec:
  connector:
    type: ssh
    host: web-01
    user: you        # leave out if your ssh config sets User for web-01
```

Create the store, then read the server:

```sh
$ lemano init
$ lemano discover -f targets --accept-new-host-key
TARGET   RESULT    GENERATION   PRIVILEGE   NOTE
web-01   changed   0            root        first discovery; pinned SHA256:Ax4w84I5lO17nCN4oIWc/AlyfILs0uECccTPrbBxq1Y

$ lemano state list web-01       # what defines the server
$ lemano discover -f targets     # later: a new generation only if something changed
$ lemano diff web-01 0 1         # what changed, and who changed it
```

Lemano reads as root through `sudo -n`; when sudo asks your account for a
password, the pass reads what the account can and lists the rest as not
read. Reading changes nothing on the server; only `lemano revert` writes
to it.
[Getting started](docs/getting-started.md) sets up an account of its own
that may run one command only, reads without root, and walks through
diffs, baselines and putting a file back.

## With Ansible

```sh
$ lemano ansible discover -i inventory.yml --accept-new-host-key   # every host, as Ansible reaches it
$ lemano ansible check site.yml -i inventory.yml                  # your playbook against the servers
...
web-01: 3 in sync, 1 drifted, 1 missing, 4 forgotten, 1 not tracked (coverage 42%)
```

Lemano also records what every playbook run changed, task by task,
proposes edits to your roles for changes made by hand, and exports a
server as an Ansible project that rebuilds it elsewhere. See
[Lemano and Ansible](docs/guides/ansible/index.md).

## Use with a coding agent

An agent skill in [`skills/lemano`](skills/lemano) teaches a coding agent
the commands, the JSON output and the exit codes of Lemano, and the rules
for using them: it records servers freely, and asks you before it writes
on one. [Using Lemano from a coding agent](docs/guides/servers/agents.md)
has the install commands for Claude Code, Codex and other agents, a prompt
to paste, and questions to start with.

## How it works

- **Agentless.** Each pass opens one SSH session and sends a POSIX `sh`
  script on standard input. It runs under `sudo -n` when the account may,
  and as the login user otherwise, or always when the target file says
  `privilege: user`. A pass writes no files on the server, with one
  exception: on Red Hat family servers the pending updates are counted by
  `dnf -C` run as an ordinary account, which keeps a small folder of its
  own in `/var/tmp` (about 13 KB, plus under 1 KB of log per pass). Only
  `lemano revert` writes: the files and kernel parameters it reverts, and
  for a trial a root-only folder under `/var/lib/lemano` and, with
  systemd, a unit that undoes the trial at boot before SSH starts; both
  are removed when the trial ends.
- **Host keys are pinned.** An unknown key is refused unless you accept it
  with `--accept-new-host-key`; a changed key is always refused and flagged
  on the target until you re-pin it with `lemano target rekey`.
- **Generations, not snapshots.** A generation is written only when
  something counted changes. Reboots and unreachable hosts are recorded on
  the pass, and `history --passes` shows the periods when a server could
  not be seen.
- **An encrypted, verifiable store.** One SQLite file holds the history.
  Content is encrypted with keys sealed by your key file or passphrase, and
  each generation records the hash of the one before it, so
  `lemano verify` finds a generation, object or blob that was changed,
  damaged or removed from inside the stored history. It cannot see the
  newest generations being removed, or a store rewritten by someone who
  holds its key; see [the security model](docs/security.md#what-verify-proves).
- **Secrets stay out.** Credentials are references, never values. The
  server's raw machine ID and boot ID are never stored.

## Limitations

- On Red Hat family servers, the pending updates are counted from dnf's
  cache, which Lemano never refreshes: without a cache they are reported
  as `NoDnfCache`, and so is the candidate version of each package.
- On a server read without sudo, what only root can read is skipped and
  listed as such. If a server is read with sudo in one pass and without it
  in the next, `lemano diff` names the kinds that were skipped instead of
  listing their objects as removed. A file that only root can read from
  one pass on keeps the objects read from it before, marked not read; a
  file that can be listed but not read keeps its content fields.
- `lemano verify` detects damage and changes inside the stored history,
  not its truncation or a full rewrite by someone who holds the store's
  key. Keep a copy of the latest generation's hash elsewhere if you need
  that guarantee.
- The store lives on one machine. The key protects a copied or stolen
  store, not a compromised workstation.

## Documentation

- [Getting started](docs/getting-started.md): a server's account, the
  first read, diffs, baselines and putting a file back
- [Guides](docs/guides/index.md): one task each, for any server and with
  Ansible
- [Reference](docs/reference/index.md): target files, kinds, every
  command and the exit codes
- [Install](site/content/install.md): every way to install, and the
  systems Lemano is tested on
- [Security model](docs/security.md): what Lemano trusts, stores, writes on
  a server and never honours
- [Architecture](docs/developer-guide/architecture.md) and
  [CONTRIBUTING.md](CONTRIBUTING.md): the code, building and testing

## Contributing

Contributions are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md) for how
to build, test and submit changes. Every commit is signed off under the
[Developer Certificate of Origin](https://developercertificate.org/).

## Security

Please report security issues privately, as described in
[SECURITY.md](SECURITY.md).

## License

The Lemano engine and command-line tool are licensed under the
[GNU Affero General Public License v3.0 only](LICENSE) (`AGPL-3.0-only`).
Three parts are licensed differently, each with the licence file in its
folder:

- the JSON Schemas in `schemas/` and the kind scripts in `kinds/`:
  [Apache License 2.0](schemas/LICENSE) (`Apache-2.0`), so that other
  tools can use them freely;
- the agent skill in `skills/`: [Apache License 2.0](skills/LICENSE)
  (`Apache-2.0`), so that it can be copied into your own projects;
- the Ansible collection in `integrations/ansible/collection/`:
  [GNU General Public License v3.0 or later](integrations/ansible/collection/COPYING)
  (`GPL-3.0-or-later`), the licence Ansible's collection rules ask of
  plugins.

The website in `site/` uses IBM Plex fonts under the SIL Open Font License
and the FlexSearch library under Apache-2.0, with their licence files
beside them.

`lemano-ansible` includes two scripts under `GPL-3.0-or-later`,
`internal/integrations/ansible/scan.py` and
`internal/integrations/ansible/evalcallback.py`, because they use
Ansible's own playbook loader and plugin interface.

Every source file names its licence in an SPDX header.
