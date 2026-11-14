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

The collection needs ansible-core 2.20 or later. `lemano` and
`lemano-ansible` must be installed on the controller, side by
side, with a store (`lemano init`). Nothing else is needed: Lemano reaches
each host with the settings of the run's own inventory, and a host with
no Lemano target gets one.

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
| Give a host with no target one | `create_targets` | `LEMANO_ANSIBLE_CREATE_TARGETS` | `true` |
| A folder of target files, instead of the inventory | `targets` | `LEMANO_ANSIBLE_TARGETS` | the run's inventory |
| Move the baseline after a successful run | `baseline` | `LEMANO_ANSIBLE_BASELINE` | `true` |
| Time limit of one call of lemano, in seconds | `timeout` | `LEMANO_ANSIBLE_TIMEOUT` | `900` |

## Behaviour

- Runs in check mode (`--check`) are not recorded: the plugin compares
  each host with the playbook instead and prints the comparison after the
  recap (see [Checking servers against your roles](https://github.com/opafra/lemano/blob/main/docs/guides/ansible/checking-servers-against-your-roles.md)).
- A failure of Lemano is a warning in the play's output; it never fails
  the play. At the end of the run, one or two lines say which hosts were
  recorded and which were not, and why.
- A host's key is checked against your own `known_hosts` files when they
  have it, else pinned on first sight; a key that differs from the pinned
  one is always refused.
- The plugin talks to Lemano only by running `lemano ansible record`
  with a JSON request on its standard input; no task argument is sent
  except those that name what the task manages (`path`, `dest`, `file`,
  `sysctl_file`, `name`).

See [Recording Ansible runs](https://github.com/opafra/lemano/blob/main/docs/guides/ansible/recording-ansible-runs.md).

## Licence

GPL-3.0-or-later; see `COPYING`. Lemano itself is AGPL-3.0-only.
