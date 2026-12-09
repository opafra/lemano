---
title: Documentation
description: Guides and reference for Lemano, which reads Linux servers over SSH, keeps their history, compares them with Ansible and reverts files.
weight: 1
outputs: [html, markdown]
---

Lemano reads Linux servers over SSH and keeps what it finds as numbered,
hash-chained generations in a local encrypted store. It shows what
changed, compares servers with Ansible playbooks, and reverts files and
kernel parameters.

Every page is also available as Markdown: add `.md` to its address, read
[llms.txt](../llms.txt) for the list, or [llms-full.txt](../llms-full.txt)
for all of it in one file.

## Start

- [Getting started](getting-started/)\
  A first server, a first diff, a first revert.
- [Install](../install/)\
  The install script, packages, the container image, Go or a build from source.
- [Changelog](../changelog/)\
  What each release changes.
- [Using your SSH config](guides/servers/ssh-config/)\
  Reach servers the way ssh already does.
- [Lemano and other tools](comparison/)\
  etckeeper, AIDE, osquery, Puppet, Chef and NixOS, and when each fits better.

## Daily use

- [Reading the history](guides/servers/reading-the-history/)\
  What Lemano knows, and what changed when.
- [Server declaration](guides/servers/declaration/)\
  What defines a server, written down as one document.
- [Daily summary](guides/servers/daily-summary/)\
  What changed since yesterday, and who did it.
- [Running on a schedule](guides/servers/scheduling/)\
  Read every server from a timer or cron.
- [Passwords and keys](guides/servers/secrets/)\
  Where a target finds its credentials.
- [Scripts and CI](guides/servers/scripting/)\
  Exit codes and JSON for scripts and jobs.
- [Coding agents](guides/servers/agents/)\
  The agent skill, a setup prompt and the rules it follows.

## Ansible

- [Lemano and Ansible](guides/ansible/)\
  Which command fits which task: start here.
- [Importing an inventory](guides/ansible/importing-an-ansible-inventory/)\
  Inventory hosts as targets, with no files.
- [Recording runs](guides/ansible/recording-ansible-runs/)\
  Every playbook run written into the history.
- [Checking against roles](guides/ansible/checking-servers-against-your-roles/)\
  What a playbook would change, and what it misses.
- [Codifying into roles](guides/ansible/keeping-your-roles-true-to-your-servers/)\
  Decide which side is right, then edit.
- [Exporting to Ansible](guides/ansible/bringing-servers-under-ansible/)\
  A server written out as an Ansible project.

## Reference

- [Commands](reference/cli/)\
  Every command, its flags and examples.
- [Target files](reference/lemano/targets/)\
  How a file declares a server.
- [Kinds](reference/lemano/kinds/)\
  What a pass reads, and what it keeps out.
- [Revert](reference/lemano/revert/)\
  The plan, the checks, trials and records.
- [Summary](reference/lemano/summary/)\
  The report, its periods and its formats.
- [Exit codes](reference/lemano/exit-codes/)\
  What each code means to a script.

## Ansible commands

- [lemano ansible import](reference/ansible/import/)\
  Inventory hosts as targets.
- [lemano ansible record](reference/ansible/record/)\
  What the callback plugin runs.
- [lemano ansible discover](reference/ansible/discover/)\
  Read inventory hosts, no target files.
- [lemano ansible check](reference/ansible/check/)\
  Compare hosts with a playbook.
- [lemano ansible codify](reference/ansible/codify/)\
  Propose edits of your roles.
- [lemano ansible export](reference/ansible/export/)\
  Write an Ansible project.
- [lemano ansible revert](reference/ansible/revert/)\
  Revert an inventory host.
- [lemano ansible end-trial](reference/ansible/end-trial/)\
  End a revert's unfinished trial.

## Security and code

- [Security model](security/)\
  What Lemano trusts, keeps and refuses.
- [Credential helpers](reference/lemano/credential-helpers/)\
  Programs that give passwords on demand.
- [Developer guide](developer-guide/)\
  A map of the code for contributors.
