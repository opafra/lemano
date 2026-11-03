---
title: Documentation
weight: 1
outputs: [html, markdown]
---

Lemano reads Linux servers over SSH, keeps what it finds as numbered,
hash-chained generations in a local encrypted store, shows what changed,
compares servers with Ansible playbooks, and reverts files and kernel
parameters.

- [Getting started](getting-started/): build Lemano, describe a server,
  run a first discovery, compare two generations and revert a file.
- [Guides](guides/): scheduling, the daily summary, SSH configuration,
  secrets, Ansible, scripts and coding agents.
- [Reference](reference/): target files, kinds, revert, exit codes, and
  one page per command.
- [Security](security/): what Lemano trusts, stores and never honours.
- [Developer guide](developer-guide/): a map of the code and its
  invariants.

Every page is also available as Markdown: add `.md` to its address, or
read [llms.txt](/llms.txt) for the list.
