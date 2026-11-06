---
title: Documentation
weight: 1
outputs: [html, markdown]
---

Lemano reads Linux servers over SSH, keeps what it finds as numbered,
hash-chained generations in a local encrypted store, shows what changed,
compares servers with Ansible playbooks, and reverts files and kernel
parameters. Every page is also available as Markdown: add `.md` to its
address, or read [llms.txt](/llms.txt) for the list.

## Start

- [Getting started](getting-started/)\
  Build Lemano, describe a server, run a first discovery, compare two
  generations and revert a file.
- [Install](/install/)\
  There is no release yet: build Lemano from source with Go, Git and
  `make`.
- [Using your SSH config](guides/ssh-config/)\
  If `ssh web-07` already works from your machine, a target file can be a
  few lines long.

## Daily use

- [Seeing what changed every day](guides/daily-summary/)\
  `lemano summary`: what changed since yesterday, who did it, and the
  command to act on each server.
- [Running discovery on a schedule](guides/scheduling/)\
  A systemd timer or cron runs `lemano discover`; Lemano runs no
  background process.
- [Storing passwords and keys](guides/secrets/)\
  A target file never holds a password or a key: it names where to find
  one.
- [Running Lemano from scripts and agents](guides/scripting/)\
  Exit codes and JSON for scripts, CI jobs and coding agents.
- [Using Lemano from a coding agent](guides/agents/)\
  The agent skill: the commands, the JSON fields, the exit codes and the
  rules an agent follows.

## Ansible

- [Lemano and Ansible](guides/ansible/)\
  What the integration is, and which command fits which task: start
  here.
- [Importing an Ansible inventory](guides/importing-an-ansible-inventory/)\
  Turn the hosts of an inventory into targets, without writing a target
  file for each.
- [Recording Ansible runs](guides/recording-ansible-runs/)\
  Every `ansible-playbook` run written into the history by a callback
  plugin, with no extra command.
- [Checking servers against your roles](guides/checking-servers-against-your-roles/)\
  What a playbook would change, and what is on the server that no role
  knows about.
- [Keeping your roles true to your servers](guides/keeping-your-roles-true-to-your-servers/)\
  Where a server and your roles disagree, decide which side is right.
- [Bringing servers under Ansible](guides/bringing-servers-under-ansible/)\
  Write what Lemano last read on a server as an Ansible project.

## Reference

- [Commands](reference/cli/)\
  One page per command, with its flags and examples.
- [Target files](reference/targets/)\
  How a target file declares a server: host, user, credentials, labels.
- [Kinds](reference/kinds/)\
  The kinds of objects a pass reads, how each is named and what is kept
  out.
- [Exit codes](reference/exit-codes/)\
  What each code means, so a script can tell an unreachable host from a
  held lock.
- [Revert](reference/revert/)\
  The plan, the check before each write, trials and how a revert is
  recorded.

## Security and code

- [Security](security/)\
  What Lemano trusts, what it keeps and what it refuses.
- [Developer guide](developer-guide/)\
  A map of the code for contributors, and the rules that hold everywhere.
