# Recording Ansible runs

Every `ansible-playbook` run can write itself into Lemano's history, with
no extra command: a callback plugin has Lemano read each host before the
play's first task and again after the playbook. The generation read after
the run names the run, and each change in it is attributed to the task
that made it. You keep running Ansible as before; `lemano history`,
`lemano diff` and `lemano summary` then show what each run really changed
on each server, and what changed since.

## What you need

- `lemano` and `lemano-ansible` on the controller (the machine that runs
  `ansible-playbook`), installed side by side.
- A Lemano target for each host, discovered once so that its host key is
  pinned. [`lemano ansible import`](importing-an-ansible-inventory.md)
  makes the targets from your inventory:

  ```sh
  lemano ansible import -i inventories/prod/hosts.yml --out targets/prod.yaml
  lemano discover -f targets/ --accept-new-host-key
  ```

- The Ansible collection `lemano.lemano`, from this repository:

  ```sh
  ansible-galaxy collection build integrations/ansible/collection
  ansible-galaxy collection install lemano-lemano-0.1.0.tar.gz
  ```

## Enable it

Two lines in `ansible.cfg`:

```ini
[defaults]
callbacks_enabled = lemano.lemano.record
```

The plugin is not a stdout callback, so your output does not change and
it runs beside any stdout callback you use. Without the collection, copy
`integrations/ansible/collection/plugins/callback/record.py` alone into a
`callback_plugins/` folder next to your playbooks and enable it as
`callbacks_enabled = record`.

Its options, under `[callback_lemano]` in `ansible.cfg` or in the
environment:

| Option | Environment | Default | Meaning |
|---|---|---|---|
| `lemano` | `LEMANO_ANSIBLE_LEMANO` | `lemano` on `PATH` | The lemano command. |
| `targets` | `LEMANO_ANSIBLE_TARGETS` | the store's copies | A folder of target files. Needed for targets whose file names a password or a proxy command, which the store does not keep. |
| `baseline` | `LEMANO_ANSIBLE_BASELINE` | `true` | Move the baseline after a successful run. |
| `timeout` | `LEMANO_ANSIBLE_TIMEOUT` | `900` | Seconds one call of lemano may take. |

Lemano itself is configured as usual, through its environment
(`LEMANO_STORE`, `LEMANO_SSH_CONFIG`, `LEMANO_PASSPHRASE`).

## What a run records

For each play, before its first task, Lemano reads the play's hosts that
this playbook has not read yet (with `--limit` applied). A change that pass
finds is **drift from before the run**: a hand edit, an unattended
upgrade. It is attributed as any change Lemano finds, never to the run.

After the playbook, Lemano reads every host again. That generation has
trigger `run`; it records the run's ID, the playbook, the plays, the local
user and, when the playbook is in a git repository, its commit and
whether the tree was clean. Every change it holds is attributed to the
run, and a change to a file, package, service, sysctl setting, user or
group that a changed task names carries the task's name.

```text
$ lemano history rec
SEQ   CREATED                TRIGGER    STATUS     SUMMARY
0     2026-10-28T19:45:27Z   discover   complete   first discovery
1     2026-10-28T19:45:41Z   discover   complete   no fact changed; objects: 1 added, 0 removed, 0 changed; attributed: 0 package, 0 evidence, 1 unknown
2     2026-10-28T19:45:56Z   run        complete   ansible run site.yml by root: no fact changed; objects: 2 added, 0 removed, 3 changed; attributed to the run: 5, 4 named by it
```

Generation 1 is the pass before the run: someone had added a file by hand.
Generation 2 is what `site.yml` changed:

```text
$ lemano diff rec 1 2
rec: generation 1 -> 2

Facts: no change

Objects:
  + File//etc/lemano-e2e-record/first.conf
  + File//etc/lemano-e2e-record/second.conf
  ~ File//etc/lemano-e2e-record/app.conf
      ~ content changed
        --- /etc/lemano-e2e-record/app.conf (generation 1)
        +++ /etc/lemano-e2e-record/app.conf (generation 2)
        @@ -1 +1 @@
        -one
        +two
  ~ File//etc/sysctl.d/90-lemano-e2e-record.conf
      ~ content changed
        ...
  ~ Sysctl/net.ipv4.conf.lo.accept_redirects
      ~ status.live: "0" -> "1"
      ~ status.persisted: "0" -> "1"
      ~ status.sources.0.value: "0" -> "1"

Attribution:
  File//etc/lemano-e2e-record/first.conf: run (pass-01a1840c-...)
    ansible run site.yml: "Write one file per host"
  File//etc/lemano-e2e-record/second.conf: run (pass-01a1840c-...)
    ansible run site.yml: "Write one file per host"
  File//etc/lemano-e2e-record/app.conf: run (pass-01a1840c-...)
    ansible run site.yml: "Deploy app config"
  File//etc/sysctl.d/90-lemano-e2e-record.conf: run (pass-01a1840c-...)
    ansible run site.yml: "Set accept_redirects at boot"
  Sysctl/net.ipv4.conf.lo.accept_redirects: run (pass-01a1840c-...)
    ansible run site.yml
```

The live sysctl value was set by a `command` task, which names nothing
Lemano can match: it is attributed to the run without a task. The daily
summary groups the changes by their cause:

```text
$ lemano summary
1 server since yesterday 19:45: 1 changed.

rec: first discovered, generation 0 -> 2
  2 files added by ansible run site.yml (Write one file per host): /etc/lemano-e2e-record/first.conf, /etc/lemano-e2e-record/second.conf
  File /etc/lemano-e2e-record/hand.conf added (unknown)
  File /etc/lemano-e2e-record/app.conf changed by ansible run site.yml (Deploy app config)
  File /etc/sysctl.d/90-lemano-e2e-record.conf changed by ansible run site.yml (Set accept_redirects at boot)
  Sysctl net.ipv4.conf.lo.accept_redirects changed by ansible run site.yml
  next: lemano diff rec 0 2
```

## Drift since the last run

After a run in which no task failed on a host, the host's baseline moves
to the generation read after the run (set `baseline = false` to keep it
where it is). Every later change, a hand edit or an upgrade, then shows as
drift since that run:

```sh
lemano diff rec --baseline
```

A failed or unreachable host is recorded, but its baseline stays.

## What is not recorded

- Runs in check mode (`--check`): they change nothing.
- Hosts with no target: the plugin names them once, as a warning.
- Anything when `lemano` cannot be run: the plugin warns once and the
  play goes on.

A failure of Lemano is always a warning in the play's output and never
fails the play: a callback cannot change the outcome of a play, and
recording must never stand in the way of a deployment.

## Undoing a run

The generation before the run is what the host looked like before it:
revert the run's changes to it, for the kinds `lemano revert` covers (see
[revert](../reference/revert.md)):

```sh
lemano revert rec --to 1 /etc/lemano-e2e-record/app.conf -f targets/
```

## Cost

Two passes per host per playbook, hosts read in parallel (a pass takes
about two seconds on a small server).

## AWX and Ansible Automation Platform

Not tested. A job runs in an execution environment, a container: the
`lemano` and `lemano-ansible` binaries and a store would have to be in a
custom execution environment, and that store is lost with the job's
container. Recording AWX jobs into one lasting history needs a store that
outlives the job.

## Reference

The exchange between the plugin and `lemano-ansible` is described in
[lemano ansible record](../reference/ansible-record.md).
