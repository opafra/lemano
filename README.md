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

```sh
lemano discover web-01                             # every resource under management
lemano diff web-01 --baseline                      # what drifted from what you accepted
lemano revert web-01 --to 0 /etc/nginx/nginx.conf  # put it back, from a plan you approve
```

Lemano writes back files and kernel parameters itself; packages, services
and users go back to their accepted state through Ansible. Reading a
server changes nothing on it; only `lemano revert` writes to it.

Use Lemano to:

- Bring a server under management in one command, with no agent and
  nothing to write first
- Accept a state as the baseline, whole or change by change, and see every
  drift from it
- Know who changed what: each change attributed to the Ansible run that
  made it, the package manager, or the person through sudo with their
  command
- Put files and kernel parameters back, from a plan you approve, with a
  trial that undoes itself if you lose access or the server reboots
- Ask across all your servers at once: which ones run a package version,
  where a setting differs
- Write down what defines a server as one declaration you can keep in Git
- Check that the recorded history is intact

**With Ansible**, Lemano brings your playbooks and roles under the same
management and control: it records what every run changed, checks your
servers against your playbooks (in sync, drifted, missing, or managed by
none of them), proposes edits to your roles for changes made by hand, and
exports a server as an Ansible project that rebuilds it elsewhere. See
[Lemano and Ansible](docs/guides/ansible/index.md).

## Status

Lemano is in early development: commands, file formats and the store
layout can still change before version 1.0.

## Install

Download the archive for your platform (Linux or macOS, amd64 or arm64)
from the [releases page](https://github.com/opafra/lemano/releases). It
holds `lemano` and `lemano-ansible`, the Ansible integration, which must
stay in the same folder.

Verify the download before you run it. The checksum file is signed by the
release workflow, and the archives are attested by GitHub:

```sh
# The checksum file was signed by this repository's release workflow.
cosign verify-blob \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp '^https://github.com/opafra/lemano/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt

# The archive you downloaded matches the signed checksums.
sha256sum --check --ignore-missing checksums.txt

# The archive was built from this repository by GitHub Actions.
gh attestation verify lemano_VERSION_linux_amd64.tar.gz --owner opafra
```

Then install both programs together:

```sh
tar -xzf lemano_VERSION_linux_amd64.tar.gz lemano lemano-ansible
sudo install -m 0755 lemano lemano-ansible /usr/local/bin/
```

With Homebrew (macOS and Linux):

```sh
brew install opafra/tap/lemano
```

With Go 1.27.4 or later, `go install` puts both programs in `$GOBIN`
(`~/go/bin` by default). Name both: the second is the one that
`lemano ansible` runs.

```sh
go install github.com/opafra/lemano/cmd/lemano@latest github.com/opafra/lemano/cmd/lemano-ansible@latest
```

The macOS binaries are not signed or notarized. A file fetched with `curl`
or `brew` runs as it is; one downloaded in a browser may need
`xattr -d com.apple.quarantine lemano lemano-ansible`.

To build from source, see [Quick start](#quick-start).

## Quick start

Two words are used throughout. A *pass* is one read of a server. When a
pass finds that something changed, Lemano records a new numbered
*generation*. An *object* is one thing a pass reads: a file, a package, a
service, a user.

Build from source with Go 1.27.4 or later, or [install a release](#install):

```sh
git clone https://github.com/opafra/lemano.git
cd lemano
make build          # writes bin/lemano and bin/lemano-ansible
```

The examples below write `lemano`. Run `bin/lemano` from the repository
folder instead, or copy the two binaries, which must stay together, onto
your `PATH`: `sudo install -m 0755 bin/lemano bin/lemano-ansible
/usr/local/bin/`.

### What the server needs

Lemano logs in with an SSH key and runs its scripts as root through
`sudo`. On each server, create a login for it, give it your key and allow
that one command. First make a key on your machine (a key with a
passphrase works only through an SSH agent; see
[storing passwords and keys](docs/guides/servers/secrets.md)):

```sh
ssh-keygen -t ed25519 -N '' -f keys/web-01
```

Then, on the server, as root:

```sh
useradd --create-home --shell /bin/sh lemano
install -d -m 0700 -o lemano -g lemano /home/lemano/.ssh
echo 'ssh-ed25519 AAAA... lemano@workstation' > /home/lemano/.ssh/authorized_keys   # the line of keys/web-01.pub
chown lemano:lemano /home/lemano/.ssh/authorized_keys
chmod 0600 /home/lemano/.ssh/authorized_keys
echo 'lemano ALL=(root) NOPASSWD: /bin/sh -s' > /etc/sudoers.d/lemano
visudo -cf /etc/sudoers.d/lemano
```

The sudoers line lets the account run `sh -s`, which reads a script from
standard input, and nothing else; [the security model](docs/security.md#what-sudo-runs)
explains why, and what to do if sudo asks for a password. If you would
rather not give the account sudo at all, set `privilege: user` in the
target file below: Lemano then reads what an ordinary account can read,
and lists what only root can read as skipped. If `ssh web-01` already
works from your machine, you can use that alias as `host` instead and skip
the account; [Using your SSH config](docs/guides/servers/ssh-config.md)
shows how.

### Describe the server and read it

Describe a server in a target file. The credential names a private key
file, relative to the target file's folder (here `keys/web-01` beside the
`targets` folder); it is never copied into the store:

```yaml
# targets/web-01.yaml
apiVersion: lemano.dev/v1alpha1
kind: Target
metadata:
  name: web-01
  labels:
    env: prod
spec:
  connector:
    type: ssh
    host: 192.0.2.10
    user: lemano
    credential: file:../keys/web-01
```

Create the store and its key, then run a first discovery. The first
connection pins the server's host key; after that, a changed key is always
refused.

```sh
$ lemano init
Created the store at /home/you/.local/share/lemano/lemano.db
Created the key file at /home/you/.config/lemano/key (mode 0600)

The store is unrecoverable without this key. Back up the key file now,
and keep the copy apart from the store and its backups: a printed copy works,
as the key is one line of text with a checksum.

$ lemano discover -f targets --accept-new-host-key
TARGET   RESULT    GENERATION   PRIVILEGE   NOTE
web-01   changed   0            root        first discovery; pinned SHA256:Ax4w84I5lO17nCN4oIWc/AlyfILs0uECccTPrbBxq1Y
```

### See what changed

Later passes write a new generation only when something changed. Here the
server's host name was changed between two passes:

```sh
$ lemano discover -f targets
TARGET   RESULT      GENERATION   PRIVILEGE   NOTE
web-01   unchanged   -            root        -

$ lemano discover -f targets
TARGET   RESULT    GENERATION   PRIVILEGE   NOTE
web-01   changed   1            root        changed: hostname; objects: 0 added, 0 removed, 1 changed

$ lemano diff web-01 0 1
web-01: generation 0 -> 1

Facts:
  ~ hostname: "web-01" -> "web-01-old"

Objects:
  ~ Sysctl/kernel.hostname
      ~ status.live: "web-01" -> "web-01-old"

$ lemano verify web-01
web-01: the chain verifies: 2 generation(s), 1582 object(s), 149 blob(s); no errors were found
```

`lemano history web-01 --passes` lists every generation and every pass,
with the periods when the server was not seen; [reading the
history](docs/guides/servers/reading-the-history.md) shows its output, and
how to list the objects of a generation. Lemano has no daemon: a pass runs
only when you, a timer or Ansible start it, so
[schedule](docs/guides/servers/scheduling.md) `lemano discover` with a
systemd timer or cron.

The daily loop: the timer runs a pass every hour, then `lemano summary`,
which says in one line what changed since yesterday and, below it, which
servers need you and the command to act on each: who changed what,
grouped ("12 packages upgraded by apt (unattended-upgrade)"), servers not
read, open conditions. Keep it in a file for a dashboard, in Prometheus
form for node_exporter, or in a shell's login file: see
[seeing what changed every day](docs/guides/servers/daily-summary.md).

### Contents and secrets

A field that can hold a secret, such as a cron command or sshd's
`ForceCommand`, shows in a diff as `(sensitive value)`, never with its value
or its keyed hash.

When the content of a file changed, the diff shows the lines that changed,
read from the encrypted copies the store keeps and decrypted in memory for
the command:

```sh
$ lemano diff web-01 1 2
  ~ File//etc/hosts
      ~ content changed
        --- /etc/hosts (generation 1)
        +++ /etc/hosts (generation 2)
        @@ -1,3 +1,3 @@
         127.0.0.1 localhost
        -::1 localhost
        +::1 localhost ip6-localhost
         10.0.0.5 db
  ~ File//etc/app/secret.conf
      ~ content changed (not shown: the file may hold secrets, it is not world-readable)
```

Content is shown only for a text file that every user can read, in both
generations, that the target's `contentExcludePaths` do not name, and that
is not a file of sealed text such as a crontab, a sudoers file or sshd's
configuration, and that does not look like it holds secrets (a `.env`
file, a private key, an assigned password or token).
`--show-secrets` also shows the files that only some users can read, the
files of sealed text and the files that look like they hold secrets;
`--no-content` shows none. `-o json` and `-o yaml` carry the same content
diffs, under the same rules.

### Compare with a baseline

To compare a server with a state you have checked, accept a generation as
its baseline. Every object is then in sync, changed, added or missing
against it:

```sh
$ lemano baseline web-01 0
Baseline of web-01: generation 0 (accepted now by you)
Against it, generation 1 has 1580 in sync, 1 changed, 0 added, 0 missing; see: lemano diff web-01 --baseline
```

`lemano diff web-01 --baseline` lists the objects that are not in sync,
with their changed fields. To accept only some of them, name them:
`lemano baseline web-01 --only /etc/hosts`, or take all but a few with
`--skip`.

### Put a file back

To put files back, revert to a generation. Lemano takes the server's lock,
reads it again, shows what the revert changes and asks before it writes:

```sh
$ lemano revert web-01 --to 1 /etc/hosts
web-01: revert to generation 1 (live state read just now, generation 2)

Files:
  ~ /etc/hosts
      ~ content changes
        --- /etc/hosts (live)
        +++ /etc/hosts (generation 1)
        @@ -1,3 +1,3 @@
         127.0.0.1 localhost
        -::1 localhost ip6-localhost
        +::1 localhost
         10.0.0.5 db

Plan: 1 to revert, 0 not reverted, as root.

Do you want to revert these changes? Only 'yes' will be accepted.
  Enter a value: yes

Results:
  applied  /etc/hosts

Recorded as generation 3 (complete): reverted to 1.
Approved: yes typed at a terminal.
The pass after it recorded generation 4.
```

Right before replacing each file, the server checks that the file still
has the content the preview showed, and refuses it otherwise: a file
edited by someone else in between is reported as changed since the
preview, never overwritten. A revert of sshd's configuration, sudoers, PAM
or firewall files runs as a trial that the server undoes by itself unless
you confirm it after a fresh login. See the
[revert reference](docs/reference/lemano/revert.md).

Run `lemano --help` for every command and the exit codes.

### Next

- [Reading the history](docs/guides/servers/reading-the-history.md): the
  generations, passes and objects Lemano keeps
- [Running on a schedule](docs/guides/servers/scheduling.md) and [seeing what
  changed every day](docs/guides/servers/daily-summary.md)
- [Using your SSH config](docs/guides/servers/ssh-config.md): aliases,
  jump hosts and keys you already have
- [Reverting](docs/reference/lemano/revert.md): what a revert writes and how a
  trial protects you
- [Lemano and Ansible](docs/guides/ansible/index.md): your inventory, your
  playbooks and your roles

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

## Supported systems

Lemano runs on Linux and is tested against Debian 12 and 13, Ubuntu 24.04
and 26.04, and Rocky Linux 9. It should work on any Linux server with SSH,
a POSIX shell and the usual system tools. On a server outside the Debian and
Red Hat families, packages are not read: the `Package` kind reports that it
is not supported there, which does not make the pass partial.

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
- There are no packages or releases; build from source.
- `lemano verify` detects damage and changes inside the stored history,
  not its truncation or a full rewrite by someone who holds the store's
  key. Keep a copy of the latest generation's hash elsewhere if you need
  that guarantee.
- The store lives on one machine. The key protects a copied or stolen
  store, not a compromised workstation.

## Documentation

- [Kinds](docs/reference/lemano/kinds.md): the fourteen kinds a pass
  reads, what each reads, what it hides, and what needs root
- [Reading the history](docs/guides/servers/reading-the-history.md):
  generations, passes, objects, and how to list and compare them
- [Scripts and agents](docs/guides/servers/scripting.md): JSON output, the error
  object, exit codes, and how a revert is approved without a terminal
- [Command reference](docs/reference/cli/index.md): one page per command,
  written from the commands' own help
- [Scheduling](docs/guides/servers/scheduling.md): the account that runs
  it, the discovery interval, a systemd timer and a cron line, and blind
  windows
- [Using your SSH config](docs/guides/servers/ssh-config.md): aliases,
  jump hosts, proxy commands and keys from `~/.ssh/config`
- [Storing passwords and keys in Lemano](docs/guides/servers/secrets.md): which
  reference to use, and the encrypted secret store
- [Lemano and Ansible](docs/guides/ansible/index.md): what the integration is,
  and which command fits which task
- [Importing an Ansible inventory](docs/guides/ansible/importing-an-ansible-inventory.md):
  write the hosts of an inventory as targets, with their groups as labels
- [Recording Ansible runs](docs/guides/ansible/recording-ansible-runs.md): the
  `lemano.lemano` collection's callback records what each playbook run
  changed on each host, task by task
- [Checking servers against your roles](docs/guides/ansible/checking-servers-against-your-roles.md):
  `lemano ansible check` shows what your playbook would change and what
  is on each host that no role manages ([reference](docs/reference/ansible/check.md))
- [Keeping your roles true to your servers](docs/guides/ansible/keeping-your-roles-true-to-your-servers.md):
  `lemano ansible codify` proposes the edits of your roles that keep a
  change made on the server ([reference](docs/reference/ansible/codify.md))
- [Bringing servers under Ansible](docs/guides/ansible/bringing-servers-under-ansible.md):
  `lemano ansible export` writes what Lemano read on servers as a
  ready-to-run Ansible project ([reference](docs/reference/ansible/export.md))
- [`lemano ansible discover`](docs/reference/ansible/discover.md) and
  [`lemano ansible revert`](docs/reference/ansible/revert.md) (and
  [`end-trial`](docs/reference/ansible/end-trial.md)): discover and
  revert the hosts of an Ansible inventory, with no target file
- [Target files](docs/reference/lemano/targets.md): every field of a target file
- [`revert`](docs/reference/lemano/revert.md): what a revert writes, the
  staleness check, trials, and how a revert is recorded
- [`lemano ansible import`](docs/reference/ansible/import.md): the
  command's flags, mapping and errors. It is the Ansible integration,
  a program installed beside `lemano` and run as `lemano ansible`
- [Credential helpers](docs/reference/lemano/credential-helpers.md): how a
  password reference can name a program that gives the password
- [Security model](docs/security.md): what Lemano trusts, stores, writes on
  a server and never honours
- [Exit codes](docs/reference/lemano/exit-codes.md): what each code of `lemano`
  means
- [Architecture](docs/developer-guide/architecture.md): a map of the code
  and its invariants
- [CONTRIBUTING.md](CONTRIBUTING.md): building, testing, the test lab and
  the pull request process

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

`lemano-ansible` includes one script under `GPL-3.0-or-later`,
`internal/integrations/ansible/scan.py`, because it uses Ansible's own
playbook loader.

Every source file names its licence in an SPDX header.
