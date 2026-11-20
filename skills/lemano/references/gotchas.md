# Gotchas

## Contents

- The store and its key
- Passes, generations and blind windows
- Partial passes and skipped kinds
- What a diff shows, and what it hides
- Locks
- A revert's plan can change before it is approved
- Host keys and identity
- Scheduling

## The store and its key

The store is one SQLite file (`$LEMANO_STORE`, else
`$XDG_DATA_HOME/lemano/lemano.db`). Its content is encrypted with keys
sealed by a key file (`$XDG_CONFIG_HOME/lemano/key`, mode 0600, one line
starting `LEMANO-KEY-1`) or by the passphrase in `LEMANO_PASSPHRASE`.
Without the key the history cannot be read. Never read the key file aloud,
paste it into a transcript, or add it to a repository. `lemano init` never
replaces an existing store or key. A `Key` error means the key or
passphrase is missing or wrong: ask the human; do not run `init` again.

## Passes, generations and blind windows

Every `discover` is a pass and is logged; a generation is written only when
something counted changed, or on a target's first pass. "unchanged" means
no generation was written, not that nothing was read.

A blind window is a period with no successful pass for two intervals
(the target's `spec.discovery.interval`, one hour by default). A change in
that period is seen only when it ends, and its time is the next pass's,
not the change's. Say so when a question is about when something happened:
give the interval the two passes bound.

Lemano has no daemon: a pass runs only when something starts it (a timer, cron, or the Ansible callback after a recorded run). If `summary` shows `overdue` or a target
not read, the scheduled `discover` (systemd timer or cron) is not
running; tell the human, do not start a daemon.

## Partial passes and skipped kinds

A pass is partial (exit 7) when it could not read everything it was meant
to. On a target with `privilege: user`, what needs root is listed as
"skipped (needs root)" and is not an error. When a kind was read in one
generation and skipped in the other, `diff` names it under "Kinds not
compared" instead of listing its objects as removed. Do not read a missing
object as deleted until you have checked that its kind was read in both
generations.

Kinds are: Package, File, Checkout, Service, User, Group, SshAuthorizedKey, SudoRule,
Cron, FirewallRule, Sysctl, Mount, Swap, ContainerMount.

## What a diff shows, and what it hides

- Text files readable by every user show their changed lines. Other files,
  files of sealed text (crontabs, sudoers, `fstab`, sshd configuration,
  `authorized_keys`) and files that look like they hold secrets show only
  "content changed (not shown: reason)". Fields that can hold a secret show
  as `(sensitive value)`; JSON marks them `"sensitive": true` with no values.
- A diff of more than 200 lines is cut and says how many lines it left out.
- Output can reach logs and transcripts. Prefer `--no-content` when only the
  fact of a change matters.
- The first full package check on a target is a starting point, not a
  change: `diff` names it under "First package check".
- A kind's version change shows once as "kind updated", not as a change to
  each object.
- The raw machine ID and boot ID are never stored.

## Locks

Each target has one lock held for the length of a command. Exit 5 means
another command holds it (`holder` in the error names user, host, pid and
command). Wait and retry once; if it persists, tell the human. `unlock
--force` is only for a lock whose command is gone, and only when the human
asks.

## A revert's plan can change before it is approved

A plan is what the host would get at the moment it was read. Between the
preview and the approval, a person or a process can change a file the
revert touches. `--expect-plan DIGEST` ties the approval to the plan that
was shown: the approving run builds its plan again and writes only if its
digest is the same. When it is not, nothing is written (exit 9, "changed
since it was approved"), the new plan is printed, and the human must see
that plan before you run the new hint's command. A change to anything the
revert does not touch (a service, a package, another file) does not move
the digest. `--auto-approve` has no such tie, so it is the human's call.

## Host keys and identity

`HostKeyUnknown`: no key is pinned and, for `lemano ansible`, none is in
`known_hosts`; the command refuses the host (exit 4) and the error carries
the fingerprint and a hint naming `--accept-new-host-key`. `HostKeyChanged`: the server now
presents another key than the pinned one, and it is refused whatever the
flags say. `IdentityChanged`: the machine id changed (a reinstall or a
replacement); nothing is recorded until the human confirms with
`lemano target confirm-identity NAME`. Each of these is a decision for the
human, with the fingerprints in front of them. The fingerprint to compare
is the server's own, from its console:
`ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`. Only recording a playbook
run pins an unseen key itself (it cannot stop to ask); it prints the
fingerprint, which the human should check afterwards.

## Scheduling

To read servers on a timer, run `lemano discover` (or `lemano ansible
discover`) from systemd or cron, then `lemano summary`. Suggest this;
do not install a timer unasked.
