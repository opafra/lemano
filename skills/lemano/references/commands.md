# Commands

## Contents

- Global flags
- Commands that read the store only
- Commands that connect to a server
- Commands that write on a server
- Commands that change the store, a pin or a lock
- Selecting targets
- Where to read more

## Global flags

These go before or after the command, except for `lemano ansible`,
which takes its own flags after `ansible`.

| Flag | Meaning |
|---|---|
| `--store PATH` | The store file. Default: `$LEMANO_STORE`, else `$XDG_DATA_HOME/lemano/lemano.db`. |
| `--log-level LEVEL` | `debug`, `info`, `warn` (default) or `error`, on stderr. |
| `--ssh-config FILE` | The ssh configuration to read settings from, or `none`. |
| `--password-prompt`, `--sudo-password-prompt` | Ask on a terminal. Do not use without a terminal. |
| `--no-color` | Never colour the text. Colour is only written to a terminal, so a script, an agent or a pipe never gets it; `NO_COLOR` does the same, and `-o json`, `-o yaml` and files written with `--out` never hold any. |

`-o json` (or `-o yaml`) is on every command that prints a document. The
default is a table or text for people. `summary` also takes `-o text` and
`-o prometheus`.

## Commands that read the store only (no connection, nothing written but `--out`)

| Command | Use |
|---|---|
| `lemano summary [NAME...] [-l SELECTOR] [--since 24h\|baseline] [-o json] [--out FILE] [--detailed-exitcode]` | What changed, who changed it, what needs attention. |
| `lemano history NAME [--passes] [-o json]` | Generations, passes, blind windows. |
| `lemano diff NAME SEQ_A SEQ_B [--no-content] [-o json]` | Field-level changes between two generations, with attribution. |
| `lemano diff NAME --baseline [SEQ] [-o json]` | Each object as in sync, changed, added or missing against the baseline. |
| `lemano target list [-l SELECTOR] [-o json]` | Targets and their last pass. |
| `lemano target show NAME [-o json]` | One target, with conditions and schedule. |
| `lemano state list NAME [--kind KIND] [--generation N] [--flagged] [--all] [-o json]` | The objects of a generation that define the server; the others are counted below the table. `--all` lists every object. |
| `lemano state list -A [-l SELECTOR] [--kind KIND] [--flagged] [--all] [-o json]` | The same for the latest generation of every target, each with its target. |
| `lemano state show NAME KIND/IDENTITY [--generation N] [-o json]` | One object's attributes, sensitive fields hidden; `~` marks fields that differ from the baseline. |
| `lemano state pull NAME [--all] [--generation N] [-o json] [--out FILE \| --out-dir DIR] [--inline-limit BYTES]` | The declaration of a server from a generation: a `Spec` whose `spec.resources` has one group for each kind: `defaults` the kind's fixed conventional values that a resource has (a file's `owner: root`, a service's `state: running`), `names` of those that match them exactly, and `items` (`name`, `spec`) for the others, with a `null` that removes a default. It holds the fields each kind declares, sensitive values left out. It is read-only: nothing reads it back. YAML has comments (what changed since the baseline and by whom, what is left out and why); JSON has the same data. File content is inline for small text files, or below `DIR/files` with `--out-dir`. `--all` gives every object and field as recorded (`StateList`, conditions in `status.conditions`). `--out` writes atomically, mode 0600. |
| `lemano baseline NAME --show` | Show the baseline without changing it. |
| `lemano verify NAME [-o json]` | Walk the hash chain. Exit 6 on a break. |
| `lemano version [-o json]` | Versions of Lemano and its formats. |
| `lemano secret list [-o json]` | Names of stored secrets, never values. |

`diff` shows what changed in a file only when the file is a text file every
user can read and does not look like it holds secrets. `--no-content`
shows none. `--show-secrets` widens it: see the rules in SKILL.md.

## Commands that connect to a server (write the local store, never the server)

| Command | Use |
|---|---|
| `lemano discover [NAME...] [-l SELECTOR] [-f PATH] [--accept-new-host-key] [--full-package-check] [--parallel N] [--detailed-exitcode] [-o json]` | Read the servers and record a generation when something counted changed. Names and `-l` cannot be combined. `-f` is a target file or a folder of them (default the current folder). |
| `lemano ansible discover [-i INVENTORY]... [HOST]... [--limit PATTERN] [--accept-new-host-key] [discover flags]` | The same for the hosts of an Ansible inventory. |
| `lemano ansible check PLAYBOOK... [-i INVENTORY]... [--limit PATTERN] [--no-refresh] [--allow-unsafe-tasks] [--accept-new-host-key] [--detailed-exitcode] [--all-files] [-o json]` | Reads the hosts, then runs the playbook in check mode. |
| `lemano ansible codify PLAYBOOK... [--only NAME] [--skip NAME] [--out FILE] [--no-refresh] [--accept-new-host-key] ...` | Proposes edits to the roles. Writes only with `--out` (a patch file) or `--write` (in place). |
| `lemano ansible export --out DIR [-i INVENTORY]... [--limit PATTERN] [--all] [--pin-versions] [--no-refresh] [--accept-new-host-key] [-o json]` | Writes an Ansible project into a new or empty folder. |

`--detailed-exitcode` makes exit 8 mean "something changed" or "needs
attention". Without it, 0 is returned whatever was found.

## Commands that write on a server

| Command | Use |
|---|---|
| `lemano revert NAME --to SEQ [PATH...] [--sysctl KEY]... [--delete-added] [--dry-run] [--expect-plan DIGEST] [--reload NAME]... [-o json]` | Puts files and kernel parameters back. `--dry-run` prints the plan and its `planDigest`; `--expect-plan` approves that plan. Read [revert.md](revert.md) first. |
| `lemano ansible revert [-i INVENTORY]... HOST --to SEQ ...` | The same, for a host of an Ansible inventory; every flag goes to `lemano revert`. |

## Commands that change the store, a pin or a lock

All of them need the human's request or approval (see SKILL.md).

| Command | Effect |
|---|---|
| `lemano init` | Creates the store and its key file. Never replaces either. |
| `lemano baseline NAME [SEQ]` | Sets the baseline. |
| `lemano baseline NAME [SEQ] --only ID...` or `--skip ID...` | Takes the chosen objects of generation SEQ into the baseline, each as it is there, and leaves the baseline's generation for the rest. |
| `lemano target rekey NAME --fingerprint SHA256:... [--jump host:port]` | Pins a new host key. |
| `lemano target confirm-identity NAME` | Accepts a new machine identity. |
| `lemano target end-trial NAME --undo\|--keep [--trial ID]` | Finishes a trial left on a host (writes on the host). |
| `lemano unlock NAME --force` | Releases a lock. |
| `lemano secret set NAME [--from-stdin]`, `lemano secret delete NAME` | Stores or removes a secret. |

## Selecting targets

A name selects one target. `-l key=value,key2=value2` selects by label; all
pairs must match. Labels include `os`, `os.version`, `family` and `arch`,
set from what Lemano read. Names and `-l` are never combined.

## Where to read more

Every command has a generated page with all its flags, in
[docs/reference/cli](https://github.com/opafra/lemano/tree/main/docs/reference/cli):
[discover](https://github.com/opafra/lemano/blob/main/docs/reference/cli/lemano_discover.md),
[summary](https://github.com/opafra/lemano/blob/main/docs/reference/cli/lemano_summary.md),
[diff](https://github.com/opafra/lemano/blob/main/docs/reference/cli/lemano_diff.md),
[history](https://github.com/opafra/lemano/blob/main/docs/reference/cli/lemano_history.md),
[get](https://github.com/opafra/lemano/blob/main/docs/reference/cli/lemano_get.md),
[revert](https://github.com/opafra/lemano/blob/main/docs/reference/cli/lemano_revert.md),
[ansible check](https://github.com/opafra/lemano/blob/main/docs/reference/cli/lemano_ansible_check.md),
[ansible codify](https://github.com/opafra/lemano/blob/main/docs/reference/cli/lemano_ansible_codify.md)
and the
[index](https://github.com/opafra/lemano/blob/main/docs/reference/cli/index.md).
