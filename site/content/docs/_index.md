---
title: Documentation
weight: 1
outputs: [html, markdown]
---

Lemano reads Linux servers over SSH and keeps what it finds as numbered,
hash-chained generations in a local encrypted store. It shows what
changed, compares servers with Ansible playbooks, and reverts files and
kernel parameters.

Every page is also available as Markdown: add `.md` to its address, or
read [llms.txt](../llms.txt) for the list.

## Start

- [Getting started](getting-started/)\
  A first server, a first diff, a first revert.
- [Install](../install/)\
  Build Lemano from source.
- [Using your SSH config](guides/ssh-config/)\
  Reach servers the way ssh already does.

## Daily use

- [Reading the history](guides/reading-the-history/)\
  What Lemano knows, and what changed when.
- [Daily summary](guides/daily-summary/)\
  What changed since yesterday, and who did it.
- [Running on a schedule](guides/scheduling/)\
  Read every server from a timer or cron.
- [Passwords and keys](guides/secrets/)\
  Where a target finds its credentials.
- [Scripts and CI](guides/scripting/)\
  Exit codes and JSON for scripts and jobs.
- [Coding agents](guides/agents/)\
  The agent skill and the rules it follows.

## Ansible

- [Lemano and Ansible](guides/ansible/)\
  Which command fits which task: start here.
- [Importing an inventory](guides/importing-an-ansible-inventory/)\
  Inventory hosts as targets, with no files.
- [Recording runs](guides/recording-ansible-runs/)\
  Every playbook run written into the history.
- [Checking against roles](guides/checking-servers-against-your-roles/)\
  What a playbook would change, and what it misses.
- [Codifying into roles](guides/keeping-your-roles-true-to-your-servers/)\
  Decide which side is right, then edit.
- [Exporting to Ansible](guides/bringing-servers-under-ansible/)\
  A server written out as an Ansible project.

## Reference

- [Commands](reference/cli/)\
  Every command, its flags and examples.
- [Target files](reference/targets/)\
  How a file declares a server.
- [Kinds](reference/kinds/)\
  What a pass reads, and what it keeps out.
- [Revert](reference/revert/)\
  The plan, the checks, trials and records.
- [Summary](reference/summary/)\
  The report, its periods and its formats.
- [Exit codes](reference/exit-codes/)\
  What each code means to a script.

## Ansible commands

- [lemano ansible import](reference/ansible-import/)\
  Inventory hosts as targets.
- [lemano ansible record](reference/ansible-record/)\
  What the callback plugin runs.
- [lemano ansible discover](reference/ansible-discover/)\
  Read inventory hosts, no target files.
- [lemano ansible check](reference/ansible-check/)\
  Compare hosts with a playbook.
- [lemano ansible codify](reference/ansible-codify/)\
  Propose edits of your roles.
- [lemano ansible export](reference/ansible-export/)\
  Write an Ansible project.
- [lemano ansible revert](reference/ansible-revert/)\
  Revert an inventory host.
- [lemano ansible end-trial](reference/ansible-end-trial/)\
  End a revert's unfinished trial.

## Security and code

- [Security model](security/)\
  What Lemano trusts, keeps and refuses.
- [Credential helpers](reference/credential-helpers/)\
  Programs that give passwords on demand.
- [Developer guide](developer-guide/)\
  A map of the code for contributors.
