# Ansible: check servers against playbooks

## Contents

- The command
- The safety scan
- The states
- Reading the report
- Runs that select tasks
- Exit codes
- Where to read more

## The command

```sh
lemano ansible check site.yml -i inventory/ --limit web -o json
```

Lemano reads each host, then runs `ansible-playbook --check --diff` with
the `lemano.lemano.record` callback, which collects what each task would
do, and compares it with what Lemano read. Needs `ansible-playbook` and
the `lemano.lemano` collection of the same version as `lemano`
(https://lemano.dev/install/#the-ansible-collection). Results are printed,
never stored.

Give every playbook that manages the hosts, or the site playbook:
`lemano ansible check site.yml users.yml -i inventory`. An object is
"forgotten" only when none of the given playbooks manages it; the report
names its scope (`forgotten: managed by none of ...`, and `playbooks` in
JSON). Say which playbooks the scope covers.

| Flag | Meaning |
|---|---|
| `-i`, `--inventory` | An inventory (repeatable). |
| `--limit PATTERN` | The hosts to check, as `ansible-playbook --limit`. |
| `--allow-unsafe-tasks` | Run the playbook although the scan found tasks that run for real in check mode. Only after the human has read them. |
| `--no-refresh` | Compare with each host's latest generation, without a new pass. Then nothing can be explained as part of the system image. |
| `--detailed-exitcode` | Exit 8 when something is drifted, missing or forgotten. |
| `--accept-new-host-key` | Pin the key of a host that has none pinned and is not in `known_hosts` (such a host is refused without it, exit 4). Only after the human has checked the fingerprint. |
| `--all-files` | List each file of a forgotten folder, not one entry. |
| `-o json\|yaml` | Machine-readable report. |

Every other flag goes to `ansible-playbook` (`-e`,
`--vault-password-file`, `-u`, `--tags`). Ansible's own output goes to
stderr; stdout holds Lemano's report alone. Ansible prints each task's
diff there unless the task has `diff: false` or `no_log: true`; that is
Ansible's own behaviour, and Lemano does not change it.

## The safety scan

Before anything runs, the playbooks are loaded with Ansible's own loader.
A task with `check_mode: false`, or an `include_tasks`/`include_role`
whose file name is templated, would run for real in check mode or cannot
be inspected. Lemano names each one with its file and line, runs
nothing, and exits 2. Show those tasks to the human; add
`--allow-unsafe-tasks` only if they say to run the playbook anyway.

## The states

| State | Meaning |
|---|---|
| in sync | A task manages it and would not change it. |
| drifted | A task would change it. Changed fields are shown, with who changed them when the host's logs say. |
| missing | A task wants it and the host does not have it. |
| forgotten | On the host, meaningful, and in no task. |

A file managed by `lineinfile`, `blockinfile`, `ini_file` or `replace` is
managed in part: the managed lines are in sync, drifted or missing, and
the rest of the file is neither drifted nor forgotten.

## Reading the report

- "Not tracked" tasks (`shell`, `command`, `raw`, `script`, modules with
  no mapping, skipped or failed in check mode) are listed with the
  reason. They are not clean: say so.
- Coverage is per host (the share of meaningful objects a task manages)
  and per role (the share of its tasks that map to objects).
- Only meaningful objects are listed as forgotten; the rest are counted
  on a `not listed` line by kind and reason (as the package ships it,
  part of the system image, made by a package's scripts, a library). Do
  not describe counted objects as absent or fine; give the counts.
- A folder of at least 10 files owned by no package is one forgotten
  entry with its file count (`forgottenFolders` in JSON).
- A package that came with the system image is counted, not listed, when
  the host's first boot is known. With `--no-refresh` an object stays
  listed with "could not be explained".
- Drifted file content is shown under the same rules as `lemano diff`;
  otherwise "content changed (not shown: reason)".

## Runs that select tasks

A run with `--tags`, `--skip-tags` or `--start-at-task` never sees the
tasks it did not select. In sync, drifted and missing are shown as usual;
objects no selected task names are only counted ("this run selected tasks
by tag"), coverage is not computed, and the JSON carries `selection`. Do
not report forgotten objects for such a run.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | The check ran. |
| 8 | With `--detailed-exitcode`: something is drifted, missing or forgotten. |
| 2 | Unsafe tasks refused, or a usage error. |
| 7 | A host could not be read or compared, or no task ran on it. Name those hosts. |
| 3, 4, 5 | A host unreachable (3), a host key not pinned or changed (4), a host locked (5). Each is the code of the failure itself; the highest code of the hosts is returned. |
| 1 | Any other failure. |

## Where to read more

[ansible-check reference](https://github.com/opafra/lemano/blob/main/docs/reference/ansible/check.md)
(which modules map to which objects, the list of what counts as
forgotten, running check mode yourself with the callback) and the guide
[Checking servers against your roles](https://github.com/opafra/lemano/blob/main/docs/guides/ansible/checking-servers-against-your-roles.md).
