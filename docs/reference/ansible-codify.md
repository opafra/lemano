# lemano ansible codify

```text
lemano ansible codify PLAYBOOK... [-i INVENTORY]... [--limit PATTERN]
                      [--only NAME]... [--skip NAME]...
                      [--out FILE | --write [--auto-approve]]
                      [--allow-unsafe-tasks] [--no-refresh] [ansible-playbook flags]
```

Proposes the edits of your roles that keep each server as it is. It runs
the same check as [`lemano ansible check`](ansible-check.md), with the
same arguments and the same safety scan, then, for each object that is
drifted, missing or forgotten, shows what changed, who changed it and
when, the content diff, and where the edit would go. The
[guide](../guides/keeping-your-roles-true-to-your-servers.md) walks
through a first run.

Use it when the server is right: a fix made by hand during an incident, a
package installed and kept, a tuned setting. When the role is right, put
the server back instead: the last line prints your own
`ansible-playbook` command for that.

## Output

Nothing is written unless you ask:

- `--out FILE` writes a patch: a unified diff with paths relative to the
  project's folder (the folder of the first playbook), under `a/` and
  `b/`. Apply it with `git apply FILE` or `patch -p1 < FILE`, or read it
  and edit by hand. The findings come first, as plain text, which both
  tools skip. An existing file is refused.
- `--write` edits the files in place after one approval: type `yes`.
  `--auto-approve` skips the question.

Before anything is written, the edits are applied to a copy of the
project and `ansible-playbook --syntax-check` must pass on it.

Lemano runs no version control command and reads no version control
state: what you do with the patch or the edited files is yours.

## Narrowing

`--only NAME` keeps only the findings named, `--skip NAME` leaves them
out. Both repeat. A name is the object's `Kind/identity`
(`Package/htop`, `File//etc/app.conf`) or its identity alone
(`htop`, `/etc/app.conf`). Findings left out are counted on one line, and the
last line says how to put the servers back for them.

## Where each edit goes

| Finding | Edit |
|---|---|
| A file task's `owner`, `group` or `mode`, written as a literal | The value in the task, at its file and line |
| The same, written as `{{ variable }}` | The variable where it is defined (see below) |
| The content of a `copy` task with `src:` | The file in the role's `files/`, replaced by the server's |
| The content of a `template` task | The template's changed lines, when they are literal text; a line `text {{ variable }} text` changes the variable |
| A missing object, on every checked host | The task is removed, or its item from the task's list of names or its `loop:` |
| A forgotten package | A task added to the role that already installs packages, else to a new role `packages` added to the first playbook |
| A forgotten file in `/etc` | A `copy` task, and the file in `files/`, added to the role that manages files in the same folder, else to a new role `files` |

A variable is looked for where Ansible would find it, from the highest
precedence down: the role's `vars/main.yml`, the project's
`host_vars/HOST.yml`, the project's `group_vars/*.yml` (`all` last), the
role's `defaults/main.yml`. With ansible-core 2.19 or later, the callback
plugin also sends where Ansible says the value came from; Lemano reads the
file at that line and uses it only when the key there holds the value the
task used. A value is changed where it is found only when that
definition holds the value the task used.

A value is set per host, in `host_vars/HOST.yml`, when:

- it differs between the checked hosts that run the task;
- it is defined nowhere Lemano looks (`set_fact`, extra vars, an
  inventory plugin), in several `group_vars` files, or the definition
  found is not the value the task used: the preview says so with a note.
  A `host_vars` value wins over role defaults, `group_vars` and inventory
  values, but not over extra vars or `set_fact`.

## Listed, not patched

These findings are shown with their diff and the reason, and nothing is
edited for them:

- the value is a Jinja expression other than one variable;
- the task belongs to a role installed outside the project's folder (from
  Galaxy or a collection): the next install would overwrite the edit;
- a literal value that differs between the hosts that run the task;
- an object missing on some of the hosts that run the task only;
- a forgotten object on some of the checked hosts only, or whose content
  differs between them;
- a template whose lines do not render one for one (control blocks,
  comments), or a changed line holding an expression;
- a file whose content Lemano does not show (see below), for a drifted
  `copy` or `template`;
- other kinds: services, users, groups, keys, sudo rules, cron entries,
  kernel settings, mounts and firewall rules are listed for an edit by
  hand.

## Editing your files

Codify replaces only the text of the value it changes, removes only the
lines of the item it removes, and adds tasks or keys after the last entry
of a list or mapping, at its indentation. It never writes a file back from
its parsed form: comments, quoting, indentation and key order stay as you
wrote them. Each edited YAML file is parsed again and must differ from the
original by the intended changes alone. Values on several lines, block
scalars and flow lists (`[a, b]`) are not edited.

## Secrets

The content rules are those of `lemano diff` (see
[security](../security.md)): the content of a file is shown, and written, only when every user on the
host can read it, it is not a file of secrets (crontabs, sudoers files,
`fstab`, authorized keys), it is text and it is stored. A forgotten file
whose content is not shown is added with its content as a variable left
undefined (`{{ undef(hint=...) }}`) in the role's `defaults/main.yml`:
set it yourself. Values Lemano holds only as keyed hashes are never
written. Nothing secret is printed, written to the patch or logged.

For a `template` task, the content Ansible would write comes from its
check-mode diff. The callback plugin keeps it only for files whose
content the rules above let Lemano show, and Lemano compares it in memory;
it is never stored.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Done (a patch written, the files edited, or the preview alone) |
| 1 | An error, including a project that fails `--syntax-check` after the edits |
| 2 | Unsafe tasks refused, a usage error, an existing `--out` file, or the edits not approved |
| 7 | A host could not be read or compared |
