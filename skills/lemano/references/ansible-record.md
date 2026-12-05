# Ansible: record playbook runs

## Contents

- What recording does
- Enabling it
- Host keys on a recorded run
- Reading recorded runs
- The commands behind it
- Where to read more

## What recording does

With the `lemano.lemano.record` callback plugin enabled, each
`ansible-playbook` run has Lemano read every host before the play's first
task and again after the playbook. A change found after the run is
attributed to the task that made it. Nothing else changes in how Ansible
runs, and no store or target file needs to exist first: the first
recorded run creates the store and says where its key is. Recording
writes generations to the local store; it writes nothing on the servers.

## Enabling it

Install the collection from the release whose version `lemano version`
prints, with `ansible-galaxy collection install
https://github.com/opafra/lemano/releases/download/vVERSION/lemano-lemano-VERSION.tar.gz`
(other ways: https://lemano.dev/install/#the-ansible-collection), and add
to `ansible.cfg`:

```ini
[defaults]
callbacks_enabled = lemano.lemano.record
```

This edits the human's configuration: propose it, do not make it unasked.
The plugin is not a stdout callback, so output does not change. Options
(`[callback_lemano]` or `LEMANO_ANSIBLE_*` variables) include `lemano` (the
command), `create_targets` (give a host with no target one; default
true), `targets` (use a folder of target files instead of the inventory)
and `refresh` (for check mode). `baseline` (default true) moves a host's baseline to the state read
after a run in which no task failed on it: tell the human that a
recorded run accepts its result as the new reference, and that
`baseline = false` keeps the old one. A failure to record never fails the
play: it becomes a warning, and the end-of-run line says what was and was
not recorded.

A plain `ansible-playbook --check --diff` with the plugin prints the same
report as `lemano ansible check`, after Ansible's recap, each line
starting `lemano:`. It cannot stop a `check_mode: false` task, so prefer
`lemano ansible check` when the playbook's tasks are not known to be safe
([ansible-check.md](ansible-check.md)).

## Host keys on a recorded run

A host whose key Lemano has never pinned is checked against the user's
`known_hosts` files; when they have the host, those keys are used. When
neither has it, the first key it presents is pinned, because a playbook
run cannot stop to ask. This is the one place Lemano pins a key nobody has
checked, and it shows the fingerprint: a warning when the pass takes it
(`lemano: web1: pinned its host key SHA256:... on first sight`), the line
`lemano: pinned host keys on first sight: web1 SHA256:...` at the end of
the run, and `pinnedKey` for the host in the JSON the plugin reads. Tell
the human which hosts were pinned this way and the fingerprints, and ask
them to check those against the servers. A changed key is always refused.
`discover`, `check`, `codify` and `export` refuse such a host unless given
`--accept-new-host-key` (see [ansible-hosts.md](ansible-hosts.md)).

## Reading recorded runs

Generations written after a run have `trigger: run` and a `run` object in
`history -o json` (tool `ansible`, id, title, `meta`). In `diff`
attribution and `summary` groups, a change found after a run has
`confidence: run`, with the run's title and the tasks that changed the
object. A run that changed nothing is still shown in `history`
("nothing changed"). Changes found before the run's first task are drift
from before the run, and are never attributed to it.

To undo a change on a recorded host:
`lemano ansible revert -i INVENTORY HOST --to SEQ` and the flow in
[revert.md](revert.md). Between runs, a timer runs `lemano ansible
discover` so that changes outside Ansible are seen too.

## The commands behind it

`lemano ansible record begin` and `end` (hidden) are what the plugin runs.
They read a JSON request on standard input. Do not run them by hand.

## Where to read more

[Recording Ansible runs](https://github.com/opafra/lemano/blob/main/docs/guides/ansible/recording-ansible-runs.md)
and the
[ansible-record reference](https://github.com/opafra/lemano/blob/main/docs/reference/ansible/record.md).
