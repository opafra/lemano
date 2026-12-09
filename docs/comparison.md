# Lemano compared with etckeeper, AIDE, osquery, Puppet, Chef and NixOS

Several tools track what changes on a Linux server: etckeeper, AIDE,
osquery, the reports of Puppet and Chef, and NixOS, which builds the
whole system from a declaration. This page says what each one does, how
it differs from Lemano, and when it is the better choice. Most of them
can run alongside Lemano.

## At a glance

| | What it covers | On the server | History | Who made a change | Putting a change back |
|---|---|---|---|---|---|
| Lemano | Packages, files, services, users, keys, sudo rules, firewall rules, cron jobs, mounts, kernel parameters and more: 14 kinds | Nothing installed: read over SSH | Numbered generations in an encrypted, hash-chained store on your machine | An Ansible run and its task, the package manager, a user through sudo with the command, or `auditd` when it has rules | Files and kernel parameters, from a plan you approve |
| etckeeper | Files in `/etc` | Installed on the server | A Git repository in `/etc` | The user who ran the commit through sudo | With Git |
| AIDE | Files and folders chosen by rules | Installed on the server | A database of file attributes and digests | — | — |
| osquery | The operating system's state as SQL tables, and file events on chosen paths | `osqueryd` on each host | Query results sent to your logs | The process and user of a file event, with the Audit-based table | — |
| Puppet, Chef | The resources their code declares | An agent on each node | A report per run | The run | Each run brings resources back to the declared state |
| NixOS | The whole system, built from its configuration | It is the operating system | A numbered system configuration per build | — | Roll back to an earlier configuration |

A dash means the tool does not set out to do it.

## etckeeper

etckeeper keeps `/etc` in a Git repository on the server (Mercurial,
Bazaar and Darcs also work). Hooks in apt and similar package managers
commit the changes around each package install or upgrade, and a daily
cron job commits any others. Owners and permissions, which Git does not
track, are stored in `/etc/.etckeeper`. A commit made through sudo has the
user who ran sudo as its author. You review and revert with Git commands.

Lemano reads more than `/etc`: packages, services, users, firewall rules
and the other kinds, and the package files the package manager reports
as changed. It keeps the history on your machine rather than on the
server, and attributes each change from the package manager's log and
sudo's records, whether anyone committed it or not.

**When to choose etckeeper:** you want the history of `/etc` on the
server itself, in Git, to browse with Git tools or push elsewhere.

## AIDE

AIDE is a file and directory integrity checker. It builds a database from
the rules in its configuration: which files and folders to watch, and
which attributes to keep, such as permissions, owner, size, times, inode
and digests (SHA-256, SHA-512 and others), and ACLs, SELinux labels and
extended attributes when it is built with them. A check compares the
files with the database and reports what differs.

Lemano keeps the content, owner, group and mode of the files it reads,
and adds the other kinds of resources, a generation for every change it
reads, who made the change, and a revert.

**When to choose AIDE:** you need an integrity check that runs on the
host itself, over the files and attributes you choose, including ACLs,
SELinux labels and extended attributes, which Lemano does not record.

## osquery

osquery exposes the operating system as a relational database: running
processes, packages, users, open connections, file hashes and more, as
SQL tables. Its daemon, `osqueryd`, runs on each host, runs scheduled
queries and logs the changes in their results. Its file integrity tables
record events on the paths you choose as they happen, through inotify, or
through the Audit subsystem with the process and user behind each event.
It runs on Linux, macOS and Windows.

Lemano runs nothing on the server between reads. It reads at each pass
(every hour by default, from a timer or cron), so a change made and
undone between two passes leaves no trace. It keeps each read that finds
a change as a generation you can compare with any other, and can put
files back.

**When to choose osquery:** you want to query many hosts in SQL, see
events as they happen, or use one tool across Linux, macOS and Windows
machines.

## Puppet and Chef

Puppet and Chef run an agent on each node that brings the resources
declared in their code to the declared state and reports what each run
changed. Puppet's no-op mode and Chef's why-run mode show what a run
would change without changing it. Their reports cover the resources
their code declares.

Lemano reads every resource of the kinds it knows, whether or not code
declares it, and keeps the history between runs. Its integration today
is with Ansible.

**When to choose them:** you describe your servers in Puppet or Chef code
and want an agent to keep them in that state.

## NixOS

NixOS builds the whole system from a declaration,
`/etc/nixos/configuration.nix`: packages, services, users, and much of
`/etc`. `nixos-rebuild switch` builds the configuration and switches the
running system to it. Each build is kept as a numbered system
configuration: the boot menu lists the earlier ones, and
`nixos-rebuild switch --rollback` returns to the previous one. Some state
can still be changed by hand, such as users and groups unless
`users.mutableUsers` is false.

On NixOS the declaration is the record of the system. Lemano is for
servers that were not built from a declaration: it keeps a record of
what is on them. Lemano is tested on Debian, Ubuntu and Rocky Linux, not
on NixOS.

**When to choose NixOS:** you can build your servers from a declaration,
and rebuild them from it; rollback comes with the operating system.

## Ansible

Ansible is not an alternative to Lemano: Lemano works with it. Ansible's
check mode reports what each task of a playbook would change. Lemano
compares that with what it read on the host, records each playbook run
as a generation, and lists what is on the host that no role manages.
[Lemano and Ansible](guides/ansible/index.md) shows each command.

## What Lemano is not

- **Not a backup.** It keeps the content of the files it reads, encrypted,
  to show diffs and put files back. It does not copy databases, container
  volumes or users' data.
- **Not real-time detection.** It sees a server at each pass. A change
  made and undone between two passes leaves no trace in the history.
- **Not monitoring.** It collects no metrics and sends no alerts itself;
  `lemano summary` and the [exit codes](reference/lemano/exit-codes.md)
  feed the alerting you already have.
- **Revert covers files and kernel parameters.** The other kinds are
  recorded and compared, not reverted ([Revert](reference/lemano/revert.md)).
