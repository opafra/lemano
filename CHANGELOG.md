# Changelog

The changes in each release of Lemano, newest first. The notes of each release on GitHub are its section here.

## Unreleased

## 0.1.1 (2026-12-16)

- The install script ends by pointing to `lemano --help` and the getting started guide.
- The install script adds its folder to `PATH` in your shell startup files when it is not there yet; set `LEMANO_NO_MODIFY_PATH` to leave them alone.
- A memory size that differs by less than 1% from the recorded one, as the kernel reports after some reboots, is no longer a change of the server.
- Built with Go 1.27.5, which fixes excessive memory use when decoding JSON (GO-2026-7038).
- The Ansible collection is now `opafra.lemano`: install it under that name and enable its callback as `callbacks_enabled = opafra.lemano.record`.

## 0.1.0 (2026-12-05)

The first release. Lemano reads Linux servers over SSH, installs nothing on them, and keeps each state as a numbered generation in a local, encrypted, hash-chained store, so you can see what changed, who changed it, and put it back.

### What it does

- `lemano discover` reads a server in one SSH session and brings 14 kinds of resources under management on the first read: packages, files, Git checkouts, services, cron jobs, mounts, swap, container mounts, users, groups, SSH authorized keys, sudo rules, firewall rules and kernel parameters.
- `lemano diff` and `lemano history` show what changed between two generations and who changed it: an Ansible run, the package manager, or a person through sudo, with their command.
- `lemano state list`, `state show` and `state pull` show what defines a server, and write it down as a declaration.
- `lemano baseline` accepts a generation as the expected state, and later passes report what drifted from it.
- `lemano revert` puts files and kernel parameters back from a plan you approve, after checking that the server has not changed since the plan. A trial undoes itself if you lose SSH access or the server reboots.
- `lemano summary` reports the changes of the last day across all servers, for a scheduled `lemano discover`.
- `lemano verify` checks the store's hash chain.
- `lemano ansible` imports an Ansible inventory as targets, records what each playbook run changed task by task, checks playbooks against the servers (in sync, drifted, missing, or managed by none of them), proposes role edits for changes made by hand, and exports a server as an Ansible project.
- An agent skill teaches coding agents the commands, the JSON output and the exit codes.

### Supported systems

- Lemano runs on Linux and macOS, on amd64 and arm64.
- Servers: tested on Debian 12 and 13, Ubuntu 24.04 and 26.04 and Rocky Linux 9, in containers and on Debian 12 and Rocky Linux 9 virtual machines (the latter with SELinux enforcing).
- Ansible: ansible-core 2.20, 2.21 and 2.22.

### Known limitations

- Commands, file formats and the store layout can still change before version 1.0.
- `lemano revert` covers files and kernel parameters. The other kinds are recorded and compared, not reverted.
- Packages are read on the Debian and Red Hat families only.
- The macOS binaries are not signed or notarized.
