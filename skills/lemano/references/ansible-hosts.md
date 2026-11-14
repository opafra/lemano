# Ansible: reaching hosts from an inventory

## Contents

- Programs and prerequisites
- The commands
- Host keys
- What each command writes
- Where to read more

## Programs and prerequisites

The Ansible integration is a program of its own, `lemano-ansible`,
installed beside `lemano` and run as `lemano ansible ...`. Write its
flags after `ansible`: `lemano --store FILE ansible ...` does not reach
it; use `LEMANO_STORE` instead. Ansible must be installed
(`ansible-inventory` for these commands; `ansible-playbook` and the
`lemano.lemano` collection for `check`, `codify` and recording).

These commands need no target file. Lemano reads the inventory with
Ansible itself (so templates and vault values are resolved by Ansible),
builds a target for each host in a private temporary folder, and runs the
matching `lemano` command on it.

## The commands

| Command | Use |
|---|---|
| `lemano ansible discover [-i INVENTORY]... [HOST]... [--limit PATTERN] [discover flags]` | Reads the hosts and records generations. `HOST` is an inventory name; `--limit` takes an Ansible host pattern (only the long form: `-l` is lemano's label selector). Without either, every host. Other flags go to `lemano discover` (`-o json`, `--detailed-exitcode`, `--parallel`, `--accept-new-host-key`). `-f` is refused. A host with no Lemano target gets one. |
| `lemano ansible revert [-i INVENTORY]... HOST --to SEQ [PATH]... [revert flags]` | `lemano revert` on one host. Its preview, question, trial, `--dry-run`, `--expect-plan`, `--auto-approve` and exit codes are exactly `lemano revert`'s: follow [revert.md](revert.md). `-f` and `--limit` are refused. |
| `lemano ansible end-trial [-i INVENTORY]... HOST --undo\|--keep [--trial ID]` | `lemano target end-trial` on one host. Writes on the host. Ask the human which of `--undo` and `--keep`. |
| `lemano ansible import [-i INVENTORY]... [--limit PATTERN] [--from-json FILE] [--out FILE] [--prune]` | Turns the inventory's hosts into target files; groups become labels `ansible.lemano.<group>`. Without `--out` it prints a preview and writes nothing. With `--out` it writes that one file (it rewrites a file it generated, and never touches one it did not). Exit 7 when some host could not be imported. |

Without `-i`, Ansible's configured inventory is used (`inventory` in
`ansible.cfg`, or `ANSIBLE_INVENTORY`).

Passwords the inventory sets are not copied: the target holds an
`ansible://` reference that Ansible answers at each connection, in
memory. Never print, copy or ask for such a password.

## Host keys

`discover`, `check`, `codify` and `export` treat a host key Lemano has
not pinned like this: it is checked against the user's `known_hosts`
files; a host that neither Lemano nor `known_hosts` has is **refused**
(reason `HostKeyUnknown`, exit 4, with the fingerprint in the error and a
hint that names `--accept-new-host-key`). The other hosts are read all
the same. When that happens:

1. Show the human the fingerprint and the host.
2. Ask them to check it against the server's own (for example
   `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub` on its console).
3. Rerun with `--accept-new-host-key` only after they confirm it.

A changed key is always refused, with exit 4, whatever the flags;
`lemano target rekey NAME --fingerprint ...` is the human's decision.

The one place Lemano pins a key nobody has checked is recording a
playbook run (`record` and the callback's passes around a playbook, see
[ansible-record.md](ansible-record.md)), because a run cannot stop to
ask; it shows the fingerprint it pinned.

## What each command writes

- `discover`, and the passes inside `check`, `codify` and `export`
  without `--no-refresh`, write generations to the local store. They
  create the store, and say where its key is, if none exists yet. They
  write nothing on the server.
- `import --out FILE` writes a local file.
- `revert` and `end-trial` write on the server, after the approval flow.

## Where to read more

Full pages (the flags and exit codes above are from them):
[discover](https://github.com/opafra/lemano/blob/main/docs/reference/ansible/discover.md),
[revert](https://github.com/opafra/lemano/blob/main/docs/reference/ansible/revert.md),
[end-trial](https://github.com/opafra/lemano/blob/main/docs/reference/ansible/end-trial.md),
[import](https://github.com/opafra/lemano/blob/main/docs/reference/ansible/import.md),
and the guide
[Importing an Ansible inventory](https://github.com/opafra/lemano/blob/main/docs/guides/ansible/importing-an-ansible-inventory.md).
