---
title: Install
outputs: [html, markdown]
---

Lemano has no release yet: build it from source. Packages and release
binaries will be listed here with the first release.

## Build from source

You need Go 1.27.3 or later, Git and `make`.

```sh
git clone https://github.com/opafra/lemano.git
cd lemano
make build
```

This writes two static binaries to `bin/`:

- `lemano`, the command itself;
- `lemano-ansible`, the Ansible integration, which `lemano ansible` runs.
  Keep it in the same folder as `lemano`.

Copy both to a folder on your `PATH`, or run them from `bin/`.

## What runs where

Lemano runs on the machine you work from, or on an always-on machine that
reaches your servers if you schedule it. Nothing is installed on the
servers: each pass opens one SSH session and sends a POSIX `sh` script on
standard input.

Reading a server changes nothing in its configuration; only
`lemano revert` writes.

Lemano is tested on Debian 12 and 13, Ubuntu 24.04 and 26.04 and Rocky
Linux 9 in containers, and on real Ubuntu 24.04 and 26.04 servers. It
should work on any Linux server with SSH, a POSIX shell
and the usual system tools.

## Next

- [Getting started](/docs/getting-started/): describe a server, create
  the store and run a first discovery.
- [Using Lemano from a coding agent](/docs/guides/agents/): install the
  agent skill.
