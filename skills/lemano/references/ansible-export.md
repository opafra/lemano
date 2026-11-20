# Ansible: export a project from servers

## Contents

- The command
- What the project holds
- What is exported
- Several hosts
- Secrets
- Exit codes
- Where to read more

## The command

```sh
lemano ansible export --out ./exported -i inventory/ --limit web01 -o json
```

Writes a ready-to-run Ansible project into `--out DIR` from each host's
latest generation. `DIR` must be new or empty: nothing is overwritten.
This writes local files only; nothing is written on a server.

| Flag | Meaning |
|---|---|
| `--out DIR` | Required. A new or empty folder. |
| `-i`, `--inventory` | An inventory (repeatable). Without it, Ansible's configured inventory. |
| `--limit PATTERN` | The hosts to export, as `ansible-playbook --limit`. |
| `--all` | Export every object, not only what matters on each host. |
| `--pin-versions` | Pin each package to its installed version. |
| `--accept-new-host-key` | Pin the key of a host that has none pinned and is not in `known_hosts` (refused without it, exit 4). Only after the human has checked the fingerprint. |
| `--no-refresh` | Export the latest generation without reading the host first. Nothing is then taken for part of the system image. |
| `--with-secrets` | Write content that may hold secrets as Ansible Vault values. |
| `--vault-password-file FILE` | With `--with-secrets`, the file holding the vault password. |
| `-o json\|yaml` | The summary as data (`out`, `summary`, `notRead`). |

A host must have been read before (`lemano ansible discover`). A host
with no target is named and left out (exit 7). Unless `--no-refresh` is
given, export reads each host first, which writes a generation to the
local store.

## What the project holds

`README.md`, `site.yml`, `inventory.yml`, `group_vars/all.yml`,
`host_vars/HOST.yml`, `host_files/HOST/`, and `roles/`, in the order they
run: `package_sources` (sources, keys, package manager settings; refreshes
the cache), `packages` (installed by hand), `users` (accounts, groups,
authorized keys, sudo rules), `checkouts` (a git checkout is one `git` task,
never its files), `files` (other configuration files), one role per service
whose unit or drop-in was written on the host, `system` (kernel settings,
cron files, network mounts, swap files), `ssh_server` (the SSH server's configuration),
`firewall` (rules, policies, enabled last). Files are plain `copy` tasks,
never templates.
`requirements.yml` lists `community.general` and `ansible.posix` when
ufw, firewalld or mounts need them. Account passwords are never exported.

After exporting, tell the human to run the project in check mode first:
`ansible-playbook -i DIR/inventory.yml DIR/site.yml --check`, and read the
README for what was left out. On a new machine, failures in check mode that
come from what an earlier task would have done are counted as ignored; a real
run stops at any failure. When the exported SSH port is not the one the
machine listens on, the README says what to change after the first run.

## What is exported

By default, what `lemano ansible check` would list as forgotten if no task
managed it, chosen the same way (system-image objects, files made by
package scripts and files used by containers are counted, not exported).
`--all` exports every object except files the system writes for itself.

Not exported, and listed in the project's README: packages installed from
a local file; files whose content Lemano does not keep (too large, binary,
excluded); firewall rules other than ufw's plain rules and firewalld's
services, ports and rich rules; mounts whose options hold a password; mounts
of a local disk; swap partitions, and swaps that fstab does not turn on; a program a written unit starts that cannot be read, with
the service named; symbolic links; a folder of 10 or more files no package
owns (copy by hand). ufw's own state files are never exported: their rules
are tasks.

## Several hosts

Roles are shared. What is identical on every host stays in the role; a
list item only some hosts have, or a value that differs, goes to
`host_vars/HOST.yml`; a file that differs goes to `host_files/HOST/`.
Files that describe one machine (`/etc/hostname`, `/etc/hosts`,
`/etc/fstab`, network configuration) always stay per host.

## Secrets

The content of a file that may hold secrets is never written in plain
text. By default the task reads it from a variable that the role defines
with `undef()` and a hint, so the play stops there until the human defines
it; the README lists each variable. With `--with-secrets` it is written in
`host_vars/HOST.yml` as a Vault value, encrypted with the password from
`--vault-password-file` or asked twice without echo. **Do not pass
`--with-secrets` unless the human asks**, and never put the vault password
on a command line.

When the human's goal is moving a server, tell them that the files left as
variables include real configuration such as firewall and SSH files, and that
`--with-secrets` gives a faithful copy; let them decide.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | The project was written. |
| 1 | An error, such as a store that cannot be opened. |
| 2 | A usage error, such as an `--out` folder that is not empty. |
| 7 | A host could not be exported; the others were. |
| 3, 4, 5 | By the reason the host's fresh reading failed: unreachable, key not pinned or changed, locked; the highest code of the hosts is returned. |

## Where to read more

[ansible-export reference](https://github.com/opafra/lemano/blob/main/docs/reference/ansible/export.md)
(the task each object becomes) and the guide
[Bringing servers under Ansible](https://github.com/opafra/lemano/blob/main/docs/guides/ansible/bringing-servers-under-ansible.md).
