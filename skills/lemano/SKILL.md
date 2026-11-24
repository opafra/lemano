---
name: lemano
description: Operates the Lemano CLI, which reads Linux servers over SSH without an agent, keeps their state as numbered hash-chained generations, shows what changed and when, compares servers with Ansible playbooks, and reverts files and kernel parameters. Use when the user asks what changed on a server, why a file or package changed, whether servers match their Ansible roles, what is on a server that no playbook manages, or to put a file back to an earlier state; or when the user mentions lemano, generations, discover, drift or a server's history.
license: Apache-2.0
compatibility: Needs the lemano binary on PATH and a Lemano store. The Ansible commands also need ansible-playbook and the lemano.lemano collection.
metadata:
  author: lemano
  version: "0.1"
---

# Lemano

Lemano connects to a server over SSH, installs nothing on it, and records
what it finds as numbered generations in a local encrypted store.

Use `lemano COMMAND --help` for any flag not listed in this skill. Never
guess a flag or a command.

## What writes where

- **On a server:** only `lemano revert` (and `lemano ansible revert`),
  plus finishing a revert's trial with `lemano target end-trial`. No
  other command writes on a server. (On Red Hat family servers a read also
  keeps a small dnf cache folder of its own in `/var/tmp`.)
- **In the local store:** `lemano discover` and every pass (also the ones
  inside `lemano ansible discover`, `check`, `codify`, `export` without
  `--no-refresh`, `revert`, and recorded Ansible runs) write generations;
  `init`, `baseline`, `target rekey`, `target confirm-identity`, `unlock`
  and `secret set|delete` change the store. They are local, but they are
  not reads: say so when you run them.
- **In local files:** `summary --out FILE`, `lemano ansible codify --out
  FILE` (a patch) and `--write` (the human's role files, in place),
  `lemano ansible export --out DIR`, and `lemano ansible import --out
  FILE`.
- **Read only:** `history`, `diff`, `target list`, `target show`, `state`, `verify`,
  `version`, `secret list`, and `summary` without `--out`. They read the store and
  connect to nothing.

## Rules that always apply

1. Before any revert, read [references/revert.md](references/revert.md)
   and follow it: show the human the plan, ask, and run it only after a
   clear yes.
2. Approve a revert only with `--expect-plan DIGEST` (the digest of the
   plan you showed), after the human said yes to that plan. If it fails
   with exit 9 and a new plan, show the new plan and ask again. Never pass
   `--auto-approve` unless the human asks for it, and never `--auto-confirm`
   or `--no-trial` unless the human has just said yes to the exact plan you
   showed.
3. Never pass `--show-secrets` unless the human asks for it by name. Use
   `--no-content` when a diff may reach a log or a shared transcript.
4. Never change a pinned host key yourself. `--accept-new-host-key`
   (accepted by `discover` and by `lemano ansible discover`, `check`,
   `codify` and `export`) only after you have shown the human the
   fingerprint from the error and they have checked it against the
   server's own. Only recording a playbook run pins an unseen key without
   it, and it prints the fingerprint: pass it on to the human.
5. Never print, copy or commit the store's key file or the value of
   `LEMANO_PASSPHRASE`. Never put a password in a target file or on a
   command line.
6. Report what the output says. Do not claim a result the output does not
   show, and do not describe a server as safe, clean or in order: say
   what was compared and what was not read.

## Stop and ask the human first

These change a pin, a lock or the history's reference point. Run them
only when the human asks, or after showing the output that calls for them:

- `lemano target rekey NAME --fingerprint SHA256:...` (new host key)
- `lemano target confirm-identity NAME` (the machine was replaced)
- `lemano unlock NAME --force` (only after checking that no `lemano`
  process holds the lock)
- `lemano baseline NAME [SEQ]` (accepts a generation as the reference)
- `lemano target end-trial NAME --undo|--keep`
- `lemano secret set|delete`, `lemano init`

## First look at a server

A target file names the server (every field is in
[targets.md](https://github.com/opafra/lemano/blob/main/docs/reference/lemano/targets.md)).
With a store (`lemano init`) and a target file:

```sh
lemano discover web-01 -f targets/ -o json
```

- It reads the server and records a generation in the local store only
  when something counted changed (every pass is logged there). It writes
  nothing on the server.
- Exit 4 with `HostKeyUnknown`: show the human the fingerprint from the
  error. Rerun with `--accept-new-host-key` only after they confirm it.
- Exit 7: the pass is partial; some kinds could not be read (usually for
  lack of root). Say which, from `errors` and `coverage`.
- Exit 3: the server could not be reached.

With no target file but an Ansible inventory, `lemano ansible discover
-i INVENTORY HOST` does the same (see
[references/ansible-hosts.md](references/ansible-hosts.md)).

## Reading what changed

| Question | Command |
|---|---|
| What changed on my servers since yesterday? | `lemano summary -o json` (`--since 168h` for a week) |
| What generations does this server have? | `lemano history NAME -o json` (`--passes` adds passes and blind windows) |
| What changed between two generations? | `lemano diff NAME SEQ_A SEQ_B -o json` |
| What differs from the accepted baseline? | `lemano diff NAME --baseline -o json` |
| Which servers does the store know? | `lemano target list -o json` (`-l env=prod` selects by label) |
| What objects does a server have? | `lemano state list NAME --kind Package -o json` (lists what defines the server and counts the rest, each kind with its rule, in `summary`; `--all` lists every object) |
| What is one object's attributes? | `lemano state show NAME Package/nginx -o json` |
| Give me the state of a server | `lemano state pull NAME -o json` (a declaration of the server: a `Spec` with one group for each kind, each with `defaults`, `names` and `items`; it is read-only, nothing reads it back; YAML without `-o` has comments that say what was counted or left out and why; `--out FILE` writes a file, `--out-dir DIR` also the content of its files; `--all` gives every object as recorded, in a StateList) |
| Is the history intact? | `lemano verify NAME` (exit 6 when it is not) |

`summary` reads the store only and connects to nothing: run `discover`
first if the data may be old. Check `lastCompletePass` per target.

In `diff` output, `objects.added`, `removed` and `changed` list
`Kind/identity` strings; `objects.fields[id]` lists `{path, op, from,
to}`; a field marked `"sensitive": true` has no values on purpose. The
`attribution` array says who or what changed an object, with a
`confidence` of `package`, `evidence` or `unknown`: quote the confidence
with the claim, and say "unknown" when it is. A sudo evidence has its
command in `commandLine` unless it looked like it held a secret, when
`sensitive` names `command`; never guess the command.

Answering "why did this change?": find the generation with `history`, read
the `diff` for the object, then its attribution. If attribution is
`unknown`, say the logs recorded no cause.

## JSON, errors and exit codes

Pass `-o json` when you parse the output. Every document opens with
`formatVersion`; check its major number (`"1"`) and stop if it differs.
With `-o json`, a failure prints one JSON object on one line on stderr,
and it is always the **last line** of stderr (log lines come before it):

```json
{"formatVersion":"1.0","error":{"reason":"LockHeld","exitCode":5,"message":"...","hint":"...","target":"web1"}}
```

`hint` and `target` may be absent. Act on `reason` and `exitCode`, not on
the message text. Exit 9 (`ConfirmationRequired`) means a revert printed
its plan and wrote nothing, because nobody approved it or because the plan
is no longer the one that was approved: see
[references/revert.md](references/revert.md).
`lemano ansible` uses the same codes and error object. All codes and reasons are in
[references/json-and-exit-codes.md](references/json-and-exit-codes.md).
Treat a code you do not know as a failure. Never retry a failure in a loop.

## Working with Ansible

`lemano ansible ...` is the Ansible integration. Read only the file for
the task at hand, and read it before the first command of that kind:

| Task | Read |
|---|---|
| "Do my servers match my playbooks? What is on a server that no role manages?" (`lemano ansible check`: in sync, drifted, missing, forgotten, coverage) | [references/ansible-check.md](references/ansible-check.md) |
| "Update my roles to match what is on the server" (`lemano ansible codify`, incl. `lineinfile` and `blockinfile` edits) | [references/ansible-codify.md](references/ansible-codify.md) (read ansible-check.md too) |
| "Write an Ansible project from these servers" (`lemano ansible export`) | [references/ansible-export.md](references/ansible-export.md) |
| "Record what each playbook run changed" (the `lemano.lemano.record` callback) | [references/ansible-record.md](references/ansible-record.md) |
| Read, revert or import the hosts of an inventory (`lemano ansible discover`, `revert`, `end-trial`, `import`) | [references/ansible-hosts.md](references/ansible-hosts.md) |

Run `check` and `codify` without `--allow-unsafe-tasks` unless the human
has read the tasks the scan names. Use `codify --out`, not `--write`,
unless the human asks to edit the files in place.

## More

- [references/commands.md](references/commands.md): every command and
  flag this skill uses, and what each connects to or writes.
- [references/gotchas.md](references/gotchas.md): partial passes, blind
  windows, content rules, locks, the store location.
- [references/revert.md](references/revert.md): the revert flow.
- The five `references/ansible-*.md` files above.
- Documentation for people: the
  [reference](https://github.com/opafra/lemano/tree/main/docs/reference)
  and [guides](https://github.com/opafra/lemano/tree/main/docs/guides)
  folders, and
  [generated command pages](https://github.com/opafra/lemano/tree/main/docs/reference/cli).
