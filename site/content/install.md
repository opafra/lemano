---
title: Install
url: /install/
weight: 15
outputs: [html, markdown]
---

Lemano has no release yet, so there are no binaries or packages to
download: build it from source, as below. Release binaries will be listed
on this page with the first release.

## Before you start

You need, on the machine you will run Lemano from:

- Go 1.27.4 or later;
- Git;
- `make`.

Nothing is installed on the servers Lemano reads, but each needs a login
for it: see [what the servers need](#what-the-servers-need).

## Build from source

```sh
git clone https://github.com/opafra/lemano.git
cd lemano
make build
```

`make build` writes two static binaries to `bin/`:

- `bin/lemano`, the command itself;
- `bin/lemano-ansible`, the Ansible integration, which `lemano ansible`
  runs. Keep it in the same folder as `lemano`.

## Check the build

```console
$ bin/lemano version
lemano dev
...
```

The first line names the version, `dev` for a build from source; the
lines after it give the versions of the wire format, the identity script,
the store schema and the generation format, and the Go version it was
built with.

Run `bin/lemano --help` for the list of commands.

## Put it on your PATH

Copy both binaries to the same folder on your `PATH`, or run them from
`bin/`. The scheduling examples in the documentation use
`/usr/local/bin`:

```sh
sudo install -m 0755 bin/lemano bin/lemano-ansible /usr/local/bin/
```

## What the servers need

Lemano reaches a server with an SSH key and runs its scripts as root
through `sudo`. On each server, as root, create the login, put your
public key in its `authorized_keys`, and allow the one command it runs:

```sh
useradd --create-home --shell /bin/sh lemano
install -d -m 0700 -o lemano -g lemano /home/lemano/.ssh
# put your public key line in /home/lemano/.ssh/authorized_keys,
# owned by lemano, mode 0600
echo 'lemano ALL=(root) NOPASSWD: /bin/sh -s' > /etc/sudoers.d/lemano
visudo -cf /etc/sudoers.d/lemano
```

Without sudo, set `privilege: user` in the target file: Lemano then reads
what an ordinary account can read and lists what only root can read as
skipped. If `ssh web-01` already works from your machine, name that alias
as the target's `host` and skip the account. The
[security model](../docs/security/#what-sudo-runs) says why the sudoers
line is safe to give, and what a sudo password changes;
[Getting started](../docs/getting-started/) shows the whole sequence.

## The Ansible collection

Only if you use Ansible and want every playbook run recorded, or want to
check servers against your playbooks: the `lemano.lemano` collection
holds the `record` callback that `lemano ansible check` and
`lemano ansible codify` rely on. It asks for ansible-core 2.16 or later
and is tested with 2.21. Build and install it from the repository
folder:

```sh
ansible-galaxy collection build integrations/ansible/collection
ansible-galaxy collection install lemano-lemano-0.1.0.tar.gz
```

When the collection is published on Galaxy, `ansible-galaxy collection
install lemano.lemano` installs it. [Recording Ansible
runs](../docs/guides/ansible/recording-ansible-runs/) shows how to enable it in
`ansible.cfg`. The other `lemano ansible` commands (`import`, `discover`,
`revert`, `export`) need only `lemano-ansible` and Ansible itself; see
[Lemano and Ansible](../docs/guides/ansible/).

## Supported systems

Lemano runs on Linux and is tested on Debian 12 and 13, Ubuntu 24.04 and
26.04 and Rocky Linux 9 in containers, and is also checked by hand on real
Ubuntu 24.04 and 26.04 servers. It should work on any Linux server with SSH,
a POSIX shell and the usual system tools. On a server outside the Debian and Red Hat
families, packages are not read: the `Package` kind says it is not
supported there.

## What runs where

Lemano runs on the machine you work from, or on an always-on machine that
reaches your servers if you schedule it. Each pass opens one SSH session
and sends a POSIX `sh` script on standard input; nothing is installed on
the server. Reading a server changes nothing in its configuration; only
`lemano revert` writes.

## Next

[Getting started](../docs/getting-started/): describe a server in a target
file, create the store and its key, and read the server a first time.
