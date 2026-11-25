# Reverting a file or a kernel parameter

## Contents

- What a revert does
- The flow
- Trials
- Results and exit codes
- What not to do
- Where to read more

## What a revert does

`lemano revert NAME --to SEQ` is the command that writes on a
server (finishing its trial with `lemano target end-trial` is the other
write). It puts regular files and kernel parameters (sysctl) back to how
generation `SEQ` recorded them. Packages, services, users and the other
kinds are listed in the preview as not reverted, never changed.

It takes the target's lock, reads the server again, and builds a plan:
the difference between what the server has now and generation `SEQ`.
Just before it replaces each file, the server checks that the file still
has the content the plan showed; a file changed since is refused and
reported as "changed since the preview", and the others are written. No
backup is left on the server: the replaced version is in the store.

Writing needs root through `sudo -n`. On a target declared with
`privilege: user`, only files the login owns are reverted.

## The flow

1. **Find the generation.** `lemano history NAME -o json`, then
   `lemano diff NAME SEQ_A SEQ_B -o json` to be sure that generation is
   what the human means. Say which generation you propose and why.
2. **Get the plan, writing nothing.** Prefer the narrowest revert: name
   the paths or `--sysctl` keys the human asked for. Without them, every
   differing file and kernel parameter is in the plan.

   ```sh
   lemano revert NAME --to SEQ [PATH...] [--sysctl KEY]... --dry-run -o json
   ```

   `--dry-run` shows the plan and stops, with or without a terminal.
   Every plan has a `planDigest` (`hmac-sha256:...`): a keyed hash of what
   this revert would do on the host. It does not change when something else
   changes on the host, and it says nothing about file content.

   Without `--dry-run`, `--expect-plan` or `--auto-approve`, and with no
   terminal or with `-o json` or `-o yaml`, `revert` does the same and then
   fails with exit 9 and reason `ConfirmationRequired`: the plan is on
   stdout, nothing is written on the server and no revert is recorded (the
   fresh reading is recorded like any `--dry-run`'s). The error object on
   the last line of stderr has a `hint` with the command that approves the
   plan shown: your command plus `--expect-plan DIGEST`. When the plan runs
   as a trial the
   hint adds that `--auto-confirm` keeps the changes once the fresh login
   worked, or `--no-trial`. A plan with nothing to revert needs no
   approval and exits 0. Both forms are safe to run. `lemano ansible
   revert` does the same and names its own command in the hint.
3. **Show the plan to the human**, in your own words and in full:
   - the target, `to` (the generation), `live` (the generation just read)
     and `privilege`;
   - each entry of `changes[]`: `id` (`File//etc/hosts` or
     `Sysctl/net.ipv4.ip_forward`), `op`, the content diff when there is
     one, owner, group and mode, and `skip` with its reason when an entry
     is not attempted;
   - `notReverted[]` and `kindsNotRead[]`, so the human sees what the
     revert will not touch;
   - `access: true` entries and `trial`: see below;
   - `usedBy` services, which are not restarted unless `--reload NAME`
     is given. Reverting ufw's files while ufw is enabled adds a reload
     of ufw (`Service/ufw`) by itself: the files only count once loaded.

   Content may be left out for a file that only some users can read or
   that may hold secrets (the plan says why). Do not work around that:
   never add `--show-secrets` to see more unless the human asks.
4. **Ask.** A direct question: "Revert `PATHS` on `NAME` to generation
   `SEQ`? This writes on the server." Wait for a clear yes to that plan.
   Silence, a question back or a yes to something else is not approval.
5. **Run the hint's command**: the same command with `--expect-plan` and
   the digest of the plan you showed, and nothing else added except what
   the plan required (see Trials):

   ```sh
   lemano revert NAME --to SEQ [PATH...] [--sysctl KEY]... --expect-plan DIGEST -o json
   ```

   Passing the digest is the approval of that plan. The run reads the
   server again and builds its plan:
   - with that digest, it applies the plan you showed; each file is still
     checked just before it is replaced (a file changed during the run is
     refused, exit 7);
   - with another digest, it writes nothing, prints the new plan and fails
     with exit 9 (`ConfirmationRequired`, "changed since it was
     approved"). **Go back to step 3 with the new plan**: show it, ask
     again, and run the new hint's command only after a yes to that plan;
   - with nothing left to revert, it says so and exits 0.

   Use `--auto-approve` instead only if the human asks for it: it applies
   whatever plan the run builds, and cannot be combined with
   `--expect-plan`.
6. **Report the result.** `written`, `status`, `generation` (the revert is
   recorded as a new generation), each change's `result` (`applied`,
   `skipped`, `failed`, `unknown`) with its `reason`, and `after` (the pass
   that followed). Say plainly which changes were not applied.

If the human says no, or asks for changes, run nothing. Exit 1 after a
cancelled revert is expected.

## Trials

A revert that writes a file controlling access (sshd configuration,
sudoers, `/etc/pam.d`, `/etc/security`, firewall rules, `authorized_keys`,
account databases, `nsswitch.conf`, `hosts.allow`, `hosts.deny`) runs as
a trial. The plan then has `trial` with a `window` (5 minutes by
default). Before writing, the server keeps a copy of each file and a
timer that puts them back when the window ends. After writing, Lemano logs
in again over a new connection; if that works, the changes are kept only
after confirmation, otherwise they are undone at once. When the revert restarts the SSH server,
the server also checks, on the host, that it still listens on the port the
target connects to; if not, the host undoes the trial at once without
waiting for a login (`undoneByHost` in the trial status).

Without a terminal, a trial cannot ask: the approved run fails before
writing unless `--auto-confirm` or `--no-trial` is given. Tell the human
this, and add
`--auto-confirm` only if they approved the plan knowing it: it keeps the
changes once the fresh login worked, and the fresh login failing still
undoes them. Never add `--no-trial`, which removes the safety net, unless
the human asks for it by name.

A host that reboots during the window undoes the trial at boot: with
systemd before SSH starts, with `at` once `atd` runs. If nothing did (no
`atd`, or the boot undo failed), the next
`discover` reports the condition `UnfinishedTrial` (also visible in
`lemano summary`). Finish it with `lemano target end-trial NAME --undo` or
`--keep`, after asking the human which.

## Results and exit codes

| Exit | Meaning |
|---|---|
| 0 | Every change applied; or `--dry-run`; or nothing differs. |
| 1 | Cancelled, or a trial was not kept. |
| 2 | Usage: a wrong flag, `--trial` with `--no-trial`, a missing `--to`. |
| 3 | The fresh login of a trial failed; the change was undone. |
| 5 | The target's lock is held. |
| 7 | At least one change was not applied (changed since the preview, a failed check such as `sshd -t` or `visudo -c`). |
| 9 | `ConfirmationRequired`: approval needed, or the plan is no longer the one `--expect-plan` named; the plan is printed and nothing written on the server. |

## What not to do

- Do not run `revert` for a plan the human has not seen.
- Do not combine several targets or a broad revert into one approval:
  one target and one plan per question.
- Do not use `--delete-added` unless the human asked to delete files the
  generation did not have; list them first.
- Do not retry a failed revert automatically. Report it and ask.
- Do not edit the server by SSH to "finish" a revert.

## Where to read more

[revert reference](https://github.com/opafra/lemano/blob/main/docs/reference/lemano/revert.md),
[`lemano revert` command page](https://github.com/opafra/lemano/blob/main/docs/reference/cli/lemano_revert.md)
and the section "Reverting: show, then approve" of
[Running Lemano from scripts and agents](https://github.com/opafra/lemano/blob/main/docs/guides/servers/scripting.md).
