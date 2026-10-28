# lemano.lemano

The Ansible collection of [Lemano](https://github.com/opafra/lemano). It
holds one callback plugin, `lemano.lemano.record`, which records every
playbook run in Lemano's history of your servers: Lemano reads each host
before the play's first task and again after the playbook, and the
generation written after the run names the run and attributes each change
to the task that made it.

## Install

The collection is not on Galaxy yet. Build it from this folder and install
the tarball:

```sh
ansible-galaxy collection build integrations/ansible/collection
ansible-galaxy collection install lemano-lemano-0.1.0.tar.gz
```

`lemano` and `lemano-ansible` must be installed on the controller, side by
side, and each host must have a Lemano target that was discovered once
(`lemano discover`). `lemano ansible import` makes the targets from your
inventory.

## Enable

In `ansible.cfg`:

```ini
[defaults]
callbacks_enabled = lemano.lemano.record
```

It is not a stdout callback: it runs beside the one you use.

Without the collection, copy `plugins/callback/record.py` alone into a
`callback_plugins/` folder next to your playbooks and enable it as
`callbacks_enabled = record`.

## Options

| Option | `ansible.cfg` (`[callback_lemano]`) | Environment | Default |
|---|---|---|---|
| The lemano command | `lemano` | `LEMANO_ANSIBLE_LEMANO` | `lemano` on `PATH` |
| A folder of target files | `targets` | `LEMANO_ANSIBLE_TARGETS` | the copies the store keeps |
| Move the baseline after a successful run | `baseline` | `LEMANO_ANSIBLE_BASELINE` | `true` |
| Time limit of one call of lemano, in seconds | `timeout` | `LEMANO_ANSIBLE_TIMEOUT` | `900` |

## Behaviour

- Runs in check mode (`--check`) are not recorded.
- A failure of Lemano is a warning in the play's output; it never fails
  the play.
- A host with no target is named once and not recorded.
- The plugin talks to Lemano only by running `lemano ansible record`
  with a JSON request on its standard input; no task argument is sent
  except those that name what the task manages (`path`, `dest`, `file`,
  `sysctl_file`, `name`).

See [Recording Ansible runs](https://github.com/opafra/lemano/blob/main/docs/guides/recording-ansible-runs.md).

## Licence

GPL-3.0-or-later; see `LICENSE`. Lemano itself is AGPL-3.0-only.
