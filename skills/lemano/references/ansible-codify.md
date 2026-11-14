# Ansible: propose edits to roles (codify)

## Contents

- The command
- Output: nothing is written unless asked
- Where each edit goes
- Line and block edits
- Listed, not patched
- Secrets
- Exit codes
- Where to read more

## The command

```sh
lemano ansible codify site.yml -i inventory/ --out roles.patch
```

Runs the check of [ansible-check.md](ansible-check.md) (same arguments,
same safety scan), then, for each drifted, missing or forgotten object,
shows what changed, who changed it and when, the content diff, and where
the edit would go. Use it when the server is right (a hand fix during an
incident, a package kept). When the role is right, the last line prints
the `ansible-playbook` command that puts the server back, and for hosts
with a recorded Ansible run, `lemano revert TARGET --to N`.

| Flag | Meaning |
|---|---|
| `--out FILE` | Write the edits as a patch. The file must not exist. |
| `--write` | Edit the files in place after one approval (the human types `yes`). |
| `--auto-approve` | With `--write`, skip the question. |
| `--only NAME`, `--skip NAME` | Keep or leave out findings, by `Kind/identity` or identity alone (`Package/htop`, `/etc/app.conf`). Repeatable. |
| `--with-secrets` | Write content Lemano does not show as Ansible Vault values. |
| `--allow-unsafe-tasks`, `--no-refresh`, `--accept-new-host-key`, `-i`, `--limit` | As for `check`. |

Other flags go to `ansible-playbook`.

## Output: nothing is written unless asked

- Without `--out` or `--write`, codify prints the findings and writes
  nothing.
- **Use `--out`.** It writes one local patch file, which the human
  reviews and applies with `git apply FILE` or `patch -p1 < FILE`.
  Paths in it are relative to the folder of the first playbook.
- `--write` edits the human's role files in place. Use it only when the
  human asks, and never add `--auto-approve` unless they confirm after
  reading the preview.
- Before anything is written, the edits are applied to a copy and
  `ansible-playbook --syntax-check` must pass. A failure exits 1.
- Lemano runs no version-control command. What happens to the patch or the
  files is the human's.
- A comment next to an edited value keeps its old words: tell the human to
  review comments next to changed values.

A change made on a server is not always one to keep. Say what each edit
would make permanent and let the human choose.

## Where each edit goes

| Finding | Edit |
|---|---|
| A literal task argument (owner, group, mode, service state, shell, sysctl value, ...) | The value in the task, at its file and line. |
| The same, written as `{{ variable }}` | The variable where Ansible defines it (role `vars/main.yml`, `host_vars`, `group_vars`, role `defaults/main.yml`; with ansible-core 2.19+ the callback reports where). |
| A pinned package version | The pin, set to the installed version. |
| `copy` with `src:` | The file in the role's `files/`. |
| `template` | The template's changed lines, when literal text. |
| A missing object on every checked host | The task, or its item, is removed. |
| A forgotten package, file, service, account, key, sudo rule, cron entry, kernel setting, mount, firewall rule | Tasks added to the role that already manages that kind of object, else a new role. |

A value is set per host in `host_vars/HOST.yml` when it differs between
the checked hosts, when hosts outside the check also run the task (for
example with `--limit`: the preview names them, "also used by web2: not
changed there"), or when it is defined nowhere Lemano looks.

## Line and block edits

For tasks that manage part of a file:

- **`lineinfile`, state present**: the task's `line:` is set to the line
  the task's `regexp` matches on the server (the line itself when there is
  no `regexp`), where `line` is defined: in the task, or the variable it
  names.
- **`lineinfile`, `state: absent`, with the line on the server**: becomes
  `state: present` and the server's line; the preview offers removing the
  task as the alternative.
- **`blockinfile`**: the task's `block:` is set to the lines between the
  markers on the server (`marker`, `marker_begin`, `marker_end`, with
  Ansible's defaults), in its own block scalar or in the variable it
  names. When hosts hold different blocks, or hosts outside the check run
  the task, each checked host's block goes to its `host_vars/HOST.yml` as
  a literal block scalar.
- Lines of the file that no task manages are neither compared nor
  reported.

Listed, with the diff and the reason, and no edit made:

- a `lineinfile` whose `regexp` matches no line of the server's file any
  more, or several lines, or that uses `backrefs`;
- a `blockinfile` whose markers are not on the server exactly once each,
  whose block is empty on the server, or whose block is a literal of the
  task that differs between hosts (make it a variable, then run codify
  again);
- a `regexp`, marker or `line` that is an expression other than one
  variable;
- a `host_vars` file that already sets the variable as a one-line value,
  or holds no YAML mapping to add to;
- lines of a file whose content is not shown ("the file may hold
  secrets: change it by hand"); with `--with-secrets` the value is written
  as an Ansible Vault value instead, in the task or the variable it names,
  and per host in `host_vars` when the hosts hold different values.

## Listed, not patched

Besides the line cases above, these are shown and left for the human: a
value that is a Jinja expression other than one variable; a task in a role
installed outside the project (Galaxy or a collection); a literal value
that differs between hosts; an object missing on only some hosts; a
forgotten object when hosts outside the check also run the role's plays,
or on only some checked hosts; a template whose lines do not render one
for one; a drifted cron entry or mount, a package version given by a
`version` argument, and arguments not listed above. Cron commands and
mount options can hold secrets that Lemano keeps only as keyed hashes.

Edits change only the text of the value: comments, quoting, indentation
and key order stay, and each edited YAML file is parsed again and must
differ by the intended changes alone. Flow lists (`[a, b]`) and block
scalars with an indentation indicator are not edited.

## Secrets

The content rules are those of `lemano diff`: a file's content is shown,
and written, only when every user can read it, it is not a file of
secrets, it is text and it is stored. Otherwise the finding says "content
changed (not shown: ...)" or "content not compared". A forgotten file
whose content is not shown is added with its content as a variable left
undefined (`{{ undef(hint=...) }}`) for the human to set. With
`--with-secrets` it becomes a Vault value; the Vault password is the one
given to ansible-playbook with `--vault-password-file`, else asked twice
without echo. **Do not pass `--with-secrets` unless the human asks.**
Values Lemano holds only as keyed hashes are never written. Ansible's own
`--diff` output is Ansible's: tasks that write secrets should have
`diff: false`.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Done: a patch written, files edited, or the preview alone. |
| 1 | An error, including a project that fails `--syntax-check` after the edits. |
| 2 | Unsafe tasks refused, a usage error, an existing `--out` file, or the edits not approved. |
| 7 | A host could not be read or compared. |
| 3, 4, 5 | A host unreachable, its key not pinned (see `--accept-new-host-key`) or changed, or locked; the highest code of the hosts is returned. |

## Where to read more

[ansible-codify reference](https://github.com/opafra/lemano/blob/main/docs/reference/ansible/codify.md)
and the guide
[Keeping your roles true to your servers](https://github.com/opafra/lemano/blob/main/docs/guides/ansible/keeping-your-roles-true-to-your-servers.md).
