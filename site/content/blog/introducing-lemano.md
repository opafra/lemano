---
title: "Lemano 0.1.0: every server resource, under management"
date: 2026-12-08
description: "Lemano reads your Linux servers over SSH, keeps every change as a versioned, attributed generation, checks the servers against your Ansible playbooks and puts files back. Its first release."
authors:
  - name: The Lemano Authors
---

Lemano 0.1.0 is out. It reads your Linux servers over SSH, installs
nothing on them, and keeps what it finds as numbered generations: you can
see what changed, who changed it, check it against your Ansible
playbooks, and put it back.

<!--more-->

## The problem

A server collects changes that nobody wrote down: a package installed by
hand during an incident, a line of `nginx.conf` changed to test
something, a sudo rule for a colleague. Configuration management covers
what someone declared. The rest stays on the server, unrecorded, until a
rebuild loses it or an audit asks for it. Lemano starts from what is on
the server instead, so there is nothing to declare first.

## What it does

`lemano discover` reads a server in one SSH session and brings 14 kinds of
resources under management on the first read: packages, files, Git
checkouts, services, cron jobs, mounts, swap, container mounts, users,
groups, SSH authorized keys, sudo rules, firewall rules and kernel
parameters.

Each read that finds a change is kept as a numbered generation, in a
local store that is encrypted and hash-chained. From there:

- `lemano diff` and `lemano history` show what changed between two
  generations and who changed it: an Ansible run and its task, the package
  manager, or a person through sudo, with their command.
- `lemano state pull` writes a server down as a declaration you can keep
  in Git.
- `lemano revert` puts files and kernel parameters back from a plan you
  read and approve. Just before each write the server checks that the file
  still matches the plan. A revert that touches access to the server, such
  as sshd's configuration, sudoers or firewall rules, runs as a trial that
  the server undoes on its own unless you confirm after a fresh login.
- `lemano summary` reports the last day's changes across all your
  servers, for a discovery run every hour by a systemd timer or cron.

Here is a diff after someone opened a port and edited `nginx.conf` by
hand, and a root key appeared that no log explains:

```text
$ lemano diff web-01 4 5
web-01: generation 4 -> 5

Objects:
  + FirewallRule/in/tcp/8080/
  + SshAuthorizedKey/root/SHA256:acVsM21I0oI5KtQg2LJaoBAYqtF32+HK4gY1xmea8jk
  ~ File//etc/nginx/nginx.conf
      ~ content changed
        -	server_tokens off;
        +	server_tokens on;
  ...

Attribution:
  FirewallRule in/tcp/8080/: added by alice (sudo) at 23:42:24
    sudo /usr/sbin/ufw allow 8080/tcp
  SshAuthorizedKey root/SHA256:acVsM21I0oI5KtQg2LJaoBAYqtF32+HK4gY1xmea8jk: no record of who changed it
  File /etc/nginx/nginx.conf: changed by alice (sudo) at 23:42:24
    sudo /usr/bin/sed -i s/server_tokens off/server_tokens on/ /etc/nginx/nginx.conf
```

## With Ansible

If you manage your servers with Ansible, Lemano works from what you
already have: your inventory, your playbooks and your roles.

- `lemano ansible check` runs your playbook in check mode and compares
  what each task would do with what Lemano read on the host just before.
  Each object comes out in sync, drifted, missing, or forgotten: on the
  host, and managed by no role.
- A callback records each `ansible-playbook` run as a generation, with
  each change matched to its task, and what had changed by hand before
  the run.
- `lemano ansible codify` proposes the edits of your roles that keep a
  change made by hand, as a patch or written in place after you approve
  them.
- `lemano ansible export` turns a server nobody wrote down into an
  Ansible project: roles by function, an inventory, and secrets left as
  variables or put in a vault.

The [Ansible guide](../../docs/guides/ansible/) shows each one.

## How it works

Each pass sends a POSIX `sh` script on standard input and reads back what
it finds: nothing is installed on the server, and reading it changes
nothing in its configuration. Lemano is two static Go binaries, `lemano` and
`lemano-ansible`, on Linux or macOS. Host keys are pinned on first
contact, and a changed key is always refused. The store is encrypted with
a key that stays on your machine, and a file that holds a secret is not
shown unless you ask; an export leaves it as a variable or puts it in a
vault.

The [security model](../../docs/security/) says what Lemano trusts, what it
stores and what it runs.

## Tested on

Debian 12 and 13, Ubuntu 24.04 and 26.04 and Rocky Linux 9, in
containers on every change and on Debian 12 and Rocky Linux 9 virtual
machines, the latter with SELinux enforcing. The Ansible integration is
tested with ansible-core 2.20, 2.21 and 2.22.

## What it does not do yet

- `lemano revert` puts back files and kernel parameters. The other kinds
  are recorded and compared, not reverted.
- Packages are read on the Debian and Red Hat families only.
- Commands, file formats and the store layout can still change before
  version 1.0.

The [changelog](../../changelog/) has the full notes of the release.

## Try it

```sh
curl -fsSL https://lemano.dev/install.sh | sh
```

Then follow [Getting started](../../docs/getting-started/): describe one
server you know, read it, change something by hand, and read it again.

Lemano is open source under the Apache-2.0 licence. Questions and ideas
are welcome in [GitHub Discussions](https://github.com/opafra/lemano/discussions),
and bugs in the [issues](https://github.com/opafra/lemano/issues).
