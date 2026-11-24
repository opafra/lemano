# JSON output, errors and exit codes

## Contents

- Format version
- Errors with -o json
- Exit codes
- Reasons
- Fields the skill reads
- Where to read more

## Format version

Every command that prints a document takes `-o json` (and `-o yaml`):
`target list`, `target show`, `state list`, `state show`, `state pull`,
`diff`, `history`, `discover`, `baseline`, `verify`, `summary`,
`secret list`, `version`, `revert`, and `lemano ansible check`, `import`
and `export`. The document is one JSON object on stdout whose first key is
`formatVersion` (`"1.0"`), except the declaration of `state pull` (a `Spec`),
whose `apiVersion` is its version. The minor number grows when fields are added;
the major number changes when a field is removed or changes meaning.
Check the major number (`"1"`), ignore fields you do not know, and stop
and tell the human if the major number is not `1`.

## Errors with -o json

A failure prints one JSON object on stderr, on one line, and none of the
`error:` and `hint:` lines:

```json
{"formatVersion":"1.0","error":{"reason":"LockHeld","exitCode":5,"message":"...","hint":"...","target":"web-07"}}
```

`hint` and `target` are left out when there is none. A wrong command line
is an error object too (`reason` `Invalid`, exit 2), even when it fails
before the command runs.

**Read the last line of stderr.** Log lines (for example a warning about an
ssh configuration) go to stderr before the failure; the error object is
always the last line. When `discover` reports each target in its own
document (`results[].error`), stderr holds one object for the whole run:
the error of the target that failed, or a count when several did.

`-o yaml` prints documents in YAML, but a failure is still printed as
text. Use `-o json` when you parse.

Act on `reason` and `exitCode`, never on the message. Show `hint` to the
human; run it only if it is within the rules in SKILL.md (a hint that
names `--accept-new-host-key`, `--auto-approve`, `--auto-confirm`,
`--no-trial` or `unlock --force` is a decision for the human; a hint with
`--expect-plan DIGEST` is run after the human said yes to that plan).

No command waits for input without a terminal: it fails at once with a
reason. Do not retry with a pseudo-terminal.

## Exit codes

| Code | Reason | Meaning | What to do |
|---|---|---|---|
| 0 | | Success. | |
| 1 | | Other failure. A revert cancelled, or a trial not kept, also gives 1. | Report the message. |
| 2 | `Invalid`, `TrialPending`, `UnfinishedTrial`, `NoUnfinishedTrial` | Usage: unknown flag, missing argument, bad selector. Also `ansible check` or `codify` refusing unsafe tasks, an existing `codify --out` file, or edits not approved. A revert refused because a trial waits for its window (`TrialPending`, `details.endsAt`), because an unfinished trial is on the target (`UnfinishedTrial`, `details.trials`), or `end-trial` with nothing to finish (`NoUnfinishedTrial`). | Fix the command; see `lemano COMMAND --help`. For a trial: wait for `endsAt`, or finish the trials with `lemano target end-trial`, as the human decides. |
| 3 | `Unreachable` | A target could not be reached. Also the fresh login after a revert trial's write. | Report; do not retry in a loop. |
| 4 | `HostKeyUnknown`, `HostKeyChanged`, `HostKeyUnexpected`, `FingerprintMismatch`, `IdentityChanged` | Host identity. The error carries the fingerprint; the hint names the next step. | Show the fingerprint; the human decides. |
| 5 | `LockHeld` | Another command holds the target's lock. | Wait or ask; never `unlock --force` on your own. |
| 6 | `Integrity` | The recorded history does not verify, or is corrupt. | Report; change nothing. |
| 7 | `Partial` | The command finished but could not read or do everything (kinds not read, a host not compared, a change not applied). | Say what is missing. |
| 8 | | Only with `--detailed-exitcode`: something changed, needs attention, or is drifted, missing or forgotten. Not a failure. | Read the output. |
| 9 | `ConfirmationRequired` | `revert` (or `ansible revert`) would write and nobody can approve, or its plan is no longer the one `--expect-plan` named. It printed the plan and wrote nothing on the server. | Show the plan to the human. See [revert.md](revert.md). |
| 130 | `Canceled` | Interrupted. | |

`lemano ansible` uses the same codes with the same meaning: one locked
host exits 5, one unreachable host 3, an unpinned or changed host key 4;
7 is for hosts that could not be read or compared. With several targets
or hosts the highest failure code is returned, and a failure (1 to 7, 9,
130) wins over 8. New codes may appear: treat an unknown code as a
failure.

## Reasons

`reason` in an error is one of: `Invalid`, `InvalidTargets`, `NotFound`,
`AlreadyExists`, `Key` (the store key or passphrase is missing or wrong),
`Unreachable`, `HostKeyUnknown`, `HostKeyChanged`, `HostKeyUnexpected` (the
host presented a key the target's `hostKey` does not name),
`FingerprintMismatch`, `IdentityChanged`, `LockHeld`, `NotLocked`,
`Integrity`, `Partial`, `TrialPending`, `UnfinishedTrial`,
`NoUnfinishedTrial`, `ConfirmationRequired`, `Canceled`, `Internal`. `HostKeyChanged` and
`IdentityChanged` carry the new key and the pinned ones; show them to the
human, do not act on them.

## Fields the skill reads

`discover -o json`: `results[]` with `target`, `result` (`changed`,
`unchanged`, `unreachable`, `partial`), `generation`, `privilege`,
`changed` (facts), `objects` (`added`, `removed`, `changed`), `coverage`,
`errors[]` (`kind`, `scope`, `message`, `expected`), `error`, `hostKey`
(`fingerprint`, `newlyPinned`), `rebooted`.

`diff -o json`: `target`, `from`, `to`, `facts[]`, `objects` (`added`,
`removed`, `changed`, `fields`, `content`, `kindUpdated`), `kinds[]`
(kinds not compared), `notRead[]`, `attribution[]` (`id`, `confidence`,
`evidence[]`, each with `source`, `at`, `user` and, for sudo, `program` and
`commandLine`, or `sensitive: ["command"]` when left out), and with `--baseline`: `baseline` and `states`.

`history -o json`: `target`, `generations[]` (`seq`, `createdAt`,
`trigger`, `status`, `changed`, `summary`), `passes[]`, `blindWindows[]`,
`interval`.

`summary -o json`: `headline`, `counts`, `targets[]` with `state`
(`attention`, `notRead`, `noBaseline`, `changed`, `unchanged`),
`conditions`, `notRead`, `groups[]`, `lastCompletePass`, `overdue`,
`actions[]`. A summary never holds file content or command lines.

`verify -o json`: `target`, `ok`, `generations`, `objects`, `blobs`,
`break`.

## Where to read more

[Running Lemano from scripts and agents](https://github.com/opafra/lemano/blob/main/docs/guides/servers/scripting.md)
and the
[exit codes](https://github.com/opafra/lemano/blob/main/docs/reference/lemano/exit-codes.md)
page.
