# Guides

Each guide takes one task from start to end. The
[Servers](servers/index.md) guides work on any Linux server Lemano
reaches over SSH; the [Ansible](ansible/index.md) guides start from your
inventory, playbooks and roles. New to Lemano? Start with
[Getting started](../../README.md#quick-start).

## Servers

- [Using your SSH config](servers/ssh-config.md): reach servers the way
  ssh already does.
- [Reading the history](servers/reading-the-history.md): what Lemano
  knows, and what changed when.
- [From a server to its declaration](servers/declaration.md): what
  defines a server, written down as one document.
- [Seeing what changed every day](servers/daily-summary.md): what changed
  since yesterday, and who did it.
- [Running discovery on a schedule](servers/scheduling.md): read every
  server from a timer or cron.
- [Storing passwords and keys](servers/secrets.md): where a target finds
  its credentials.
- [Running Lemano from scripts](servers/scripting.md): exit codes and
  JSON for scripts and jobs.
- [Using Lemano from a coding agent](servers/agents.md): the agent skill
  and the rules it follows.

## Ansible

- [Lemano and Ansible](ansible/index.md): which command fits which task.
- [Importing an Ansible inventory](ansible/importing-an-ansible-inventory.md):
  inventory hosts as targets, with no files.
- [Recording Ansible runs](ansible/recording-ansible-runs.md): every
  playbook run written into the history.
- [Checking servers against your roles](ansible/checking-servers-against-your-roles.md):
  what a playbook would change, and what it misses.
- [Keeping your roles true to your servers](ansible/keeping-your-roles-true-to-your-servers.md):
  decide which side is right, then edit.
- [Bringing servers under Ansible](ansible/bringing-servers-under-ansible.md):
  a server written out as an Ansible project.
