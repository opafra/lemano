# Guides for every server

These guides work on any Linux server Lemano reaches over SSH, whether
or not you use Ansible. They assume a first discovery is done, as in
[Getting started](../../../README.md#quick-start).

- [Using your SSH config](ssh-config.md): reach servers the way ssh
  already does, with host aliases, keys and jump hosts.
- [Reading the history](reading-the-history.md): what Lemano knows about
  a server, and what changed when.
- [From a server to its declaration](declaration.md): what defines a
  server, written down as one document you can keep in Git.
- [Seeing what changed every day](daily-summary.md): what changed since
  yesterday, and who did it.
- [Running discovery on a schedule](scheduling.md): read every server
  from a systemd timer or cron.
- [Storing passwords and keys](secrets.md): where a target finds its
  credentials, and Lemano's own encrypted store for them.
- [Running Lemano from scripts](scripting.md): exit codes and JSON for
  scripts and CI jobs.
- [Using Lemano from a coding agent](agents.md): the agent skill and the
  rules it follows.
