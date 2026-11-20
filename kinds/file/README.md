# File

A file, directory or symbolic link in the configuration locations
(`/etc/hosts`).

## Identity

The absolute path.

## Where it reads

- all of `/etc` and `/usr/local/etc`, and the programs installed by hand in
  `/usr/local/bin` and `/usr/local/sbin`;
- the cron spool: `/var/spool/cron/crontabs` (Debian family), else
  `/var/spool/cron` (RHEL family);
- each user's `authorized_keys` files, at the paths sshd uses
  (`AuthorizedKeysFile` from `sshd -T`, which needs root; without root,
  sshd's default `.ssh/authorized_keys .ssh/authorized_keys2`);
- the signing keys that a package source names (`Signed-By`, `signed-by=`) directly in
  `/usr/share/keyrings/` when no package owns them: only those files, never the folder.
  A key a package owns, and any other path a source names, is not read;
- the paths the target adds in `spec.discovery.includePaths`, where `*`,
  `?` and `[...]` match within one path element;
- the users' own files the target names in `spec.discovery.userFiles`:
  for each named user, the paths it gives relative to the home, and the
  folders between the home and each file (their own metadata only);
- any file a package installed that differs from the package's copy,
  wherever it is, for example a vendor unit edited in
  `/usr/lib/systemd/system` (see [Package files](#package-files)).

It does not read `/run`, data under `/var` and `/home` (other than the
cron spool, `authorized_keys` and the users' files a target names), or
`/opt` and `/srv`.

## What is read

| Field | Meaning |
|---|---|
| `type` | `file`, `dir` or `symlink`; `missing` for a file a package installed that is no longer there |
| `target` | where a symbolic link points; links are not followed |
| `owner`, `group` | names, or numbers when they have none |
| `mode` | permission bits with the set-ID and sticky bits, four octal digits |
| `size` | a regular file's size in bytes |
| `mtime`, `atime` | modification and access times; volatile |
| `sha256` | the SHA-256 of a regular file's content, used to decide what content to fetch; never stored |
| `ownership` | `package`, `none`, or `unknown` on a host whose package manager Lemano does not read; directories carry none |
| `packageOwner` | the owning package (`dpkg-query -S`, rpm's file lists); several are listed sorted |
| `packageModified` | whether the content differs from the package's copy, or the file is missing (`dpkg --verify`, `rpm -Va`); absent when the package manager could not check it |

The engine then adds what describes the stored content: `sha256Mac` (a
keyed hash of the SHA-256), `contentHash` and `content` (the encrypted
copy), `binary`, `oversize` (larger than the target's `contentLimit`),
`contentExcluded` (named by the target's `contentExcludePaths`),
`credentials` (a file that holds credentials: neither its content nor a
hash of it is kept), `added` (a file or folder the target adds outside
the default places: a check and an export take it wherever it is) and
`parkedCopies`. A host never reports these; any it sends are dropped.

A file's record changes, and a generation is written, when its content,
a link's target, its owner, group or mode changes; its times never count.
With rpm, a change of mode or owner alone does not make `packageModified`
true: it says whether the content differs from the package's.

## What is left out

- Version-control folders in `/etc` (`.git`, `.hg`, `.svn`, `.bzr`,
  `.etckeeper`) are not walked.
- The files a git checkout's index tracks belong to the
  [Checkout](../checkout/README.md) kind and are left out; its untracked
  and ignored files are read. A checkout whose index cannot be read keeps
  all its files here.
- The engine leaves out the generated files of its shipped exclusion list
  (`internal/files`) and the target's `excludePaths`; plain paths of
  `excludePaths` are not walked at all.
- The files that hold the machine ID or the boot ID (`/etc/machine-id`,
  `/var/lib/dbus/machine-id`, `/run/machine-id`) are never recorded, not
  even their metadata: a host's identity is tracked only as a keyed fact
  of the discovery.
- Parked package copies (`*.dpkg-dist`, `*.ucf-old`, `*.rpmnew`, ...) are
  attached to the file they belong to (`parkedCopies`) instead of being
  objects of their own.
- Files that dpkg's `path-exclude` rules kept from being installed (in
  `/etc/dpkg/dpkg.cfg` and `/etc/dpkg/dpkg.cfg.d/`, the last matching rule
  deciding) are not reported as missing.
- Sockets, pipes and device files are not configuration and are not
  recorded.
- Files that hold credentials by their name or place (private keys, login
  files, cloud and container clients' logins, command histories) are
  never opened: they keep their metadata, without `sha256`, and are
  reported as `not read: a file that holds credentials`. The list is
  `internal/files/refuse.go`; the engine passes it to the step as
  `LEMANO_REFUSED_NAMES` (find patterns) and `LEMANO_REFUSED_RE` (one
  regular expression). A file whose content holds a private key or a
  registry login is refused by the engine once fetched, and nothing of it
  is kept. See the target reference's
  [Files never read](../../docs/reference/lemano/targets.md#files-never-read).

## Errors and privilege

Without root:

- a file only root may read keeps its metadata, without `sha256`, and is
  reported as permission denied: its content is not stored;
- a directory only root may enter is recorded, reported as permission
  denied, and not walked;
- a package file the package manager could not check is reported as
  permission denied;
- `AuthorizedKeysFile` cannot be read from `sshd -T` and is reported as
  permission denied; the default paths are read; a home directory only
  its owner may enter is reported for each `authorized_keys` path in it.

On a target declared with `privilege: user` these are skipped (needs
root) and the pass stays complete.

- Without `find` or `sha256sum` the kind reports the missing tool and
  prints nothing.
- When the package manager's check runs out of time (three quarters of
  the time limit per step), an error says so and `packageModified` is
  left out; the files are still read.
- A path with a line break in its name is not read; one error counts
  them.

## Package files

The package manager's own check (`dpkg --verify`, `rpm -Va`) reads every
file of every package: seconds on a small server, minutes on a large one.
It runs on a target's first pass, then once per
`spec.discovery.packageCheckInterval` (24 hours by default), and on
`lemano discover --full-package-check`; at a low priority (`nice -n 19`,
and `ionice -c2 -n7`, the lowest level of the best-effort class, when the
kernel takes it: the idle class could wait without end on a busy disk),
and with a time budget of its own, half the pass's time limit (5 minutes
by default) instead of the step's. It never
runs in a pass taken around another tool's run (a recorded Ansible
playbook) nor in the passes of a revert.

Every other pass is fast. Before the read step, the engine lists the files
the installed packages own (dpkg's file lists, rpm's database) with their
size, modification and change times in nanoseconds, inode, mode, owner and
group, and compares them with what the previous pass listed. The table it
compares with is kept in the store, sealed like the rest, one per target;
nothing is written on the host. The read step then checks against the
package database only:

- the files whose metadata differs, and those that appeared or are gone;
- the files found changed or missing before;
- the files whose times are within a second of the previous listing,
  which a later change could have left with the same times.

A file is checked by comparing its digest with dpkg's md5sums files (and
the conffiles of dpkg's status file), or with rpm's file digests and link
targets. A change that sets the modification time back still moves the
change time, which only the kernel sets. What the fast check misses is a
change made with the clock or the file system's times set back on
purpose, by root: the next full check finds it.

The list of files to check reaches the read step on its standard input,
so it has no size limit: after an upgrade it holds every file of the
upgraded packages. When it holds more than a quarter of the package
files and the pass may run the full check, the pass runs the full check
instead: both read the same files, and the full check does it in one
run at low priority. The passes around another tool's run and a
revert's passes stay fast whatever the count.

A pass whose read of the File kind fails keeps the stored table, so the
files it did not check are checked by the next pass; so is a file this
pass could not read or check. On a target's first
pass taken around another tool's run, before any full check, only the
package files under the places walked are checked; `lemano discover`
shows when the full check last ran (`packageCheck` in `-o json`).

What a target's first full check finds is its starting point, not a
change: package files that already differed from their package, or were
already gone, before Lemano could check them. The generation it writes
lists them (`firstPackageCheck`); diffs, history and drift against a
baseline list them apart instead of as added or changed, while they stay
as found, and `lemano summary` says what it found in one line. A later
change to one of them is a change like any other.

On the RHEL family the fast check makes only the checks `rpm -V` makes of
each file: a package can turn some off (the account files of the setup
package are `%verify(not md5 size mtime)`), and a file marked ghost or
missingok may be absent. On the Debian family it compares content only,
as `dpkg --verify` does.

## Limits

- `packageOwner` comes from the package database; a file a package's
  scripts created (Debian's `/etc/ssh/sshd_config`, written by ucf) is
  owned by no package.
- `dpkg --verify` checks content only: a package file's mode and owner
  are not compared with the package's. The fast check compares content
  and link targets on both families.

## Tests

`tests/<case>/` holds the step's tests, run by `go test ./internal/kinds`:
`case.json` names the fake tools, `root/` the files read, and
`expected.json` the objects and errors the step must print. The engine's
handling of content (content exclusions, binary content, fields a host
must not send) is tested in `internal/engine`, and the lab run in
`test/e2e/files_e2e_test.go`.
