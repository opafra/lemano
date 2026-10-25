# File

A file, directory or symbolic link in the configuration locations
(`/etc/hosts`).

## Identity

The absolute path.

## Where it reads

- all of `/etc` and `/usr/local/etc`;
- the cron spool: `/var/spool/cron/crontabs` (Debian family), else
  `/var/spool/cron` (RHEL family);
- each user's `authorized_keys` files, at the paths sshd uses
  (`AuthorizedKeysFile` from `sshd -T`, which needs root; without root,
  sshd's default `.ssh/authorized_keys .ssh/authorized_keys2`);
- the paths the target adds in `spec.discovery.includePaths`;
- any file the package manager reports as changed, wherever it is
  (`dpkg --verify`, `rpm -Va`), for example a vendor unit edited in
  `/usr/lib/systemd/system`.

It does not read `/run`, data under `/var` and `/home` (other than the
cron spool and `authorized_keys`), or `/opt` and `/srv`.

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
`contentExcluded` (named by the target's `contentExcludePaths`) and
`parkedCopies`. A host never reports these; any it sends are dropped.

A file's record changes, and a generation is written, when its content,
a link's target, its owner, group or mode changes; its times never count.
With rpm, a change of mode or owner alone does not make `packageModified`
true: it says whether the content differs from the package's.

## What is left out

- Version-control folders in `/etc` (`.git`, `.hg`, `.bzr`, `.etckeeper`)
  are not walked.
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

## Limits

- `packageOwner` comes from the package database; a file a package's
  scripts created (Debian's `/etc/ssh/sshd_config`, written by ucf) is
  owned by no package.
- `dpkg --verify` checks content only: a package file's mode and owner
  are not compared with the package's.

## Tests

`tests/<case>/` holds the step's tests, run by `go test ./internal/kinds`:
`case.json` names the fake tools, `root/` the files read, and
`expected.json` the objects and errors the step must print. The engine's
handling of content (content exclusions, binary content, fields a host
must not send) is tested in `internal/engine`, and the lab run in
`test/e2e/files_e2e_test.go`.
