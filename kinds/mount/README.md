# Mount

A filesystem mounted at a path, or listed in `/etc/fstab`, or both.

## Identity

The mount point, without a trailing slash (`/`, `/data`, `/mnt/a b`).

## What is read

| Field | Meaning |
|---|---|
| `mounted` | Something is mounted here now. |
| `inFstab` | `/etc/fstab` has a line for this mount point. |
| `live.device`, `live.fstype`, `live.options` | The mount as the kernel lists it. The device of a bind mount of a directory is followed by the directory in brackets. |
| `fstab.device`, `fstab.fstype`, `fstab.options`, `fstab.dump`, `fstab.pass` | The fstab line. |
| `live.password`, `live.password2`, `fstab.password`, `fstab.password2` | The value of an option that carries a password. Sensitive: stored as its keyed hash (see below). |

`live` is absent when nothing is mounted, `fstab` when there is no line.

## Sensitive fields

An fstab line of a CIFS share can hold the share's password in its
options (`password=` or `pass=`, and `password2=` or `pass2=` for the next
password during a rotation). The value leaves `options`, where the option
keeps its name (`username=backup,password,uid=1000`), and goes to
`password` or `password2`, which are sensitive fields: the engine stores
their keyed hash (`hmac-sha256:...`, under the store's key) in place of
the password, so a changed password still changes the object. The text
stays in `/etc/fstab`'s content, kept encrypted as a `File`. A
`credentials=` file, the safer way to give a CIFS password, is a path and
is recorded as written. The kernel's own options are treated the same
way, in case they ever show a password.
The device is recorded as written: `UUID=...` stays `UUID=...`, and is not
resolved to the block device it names.

`usage` (`sizeBytes`, `usedBytes`, `availBytes`) is volatile: shown with
each pass and never stored. `availBytes` is what an ordinary user can
still use. It comes from `stat -f` under a time limit of five seconds per
mount point, so a network filesystem that hangs cannot stall the step:
after three timeouts the rest is not read and one error says so.

## How it reads

`findmnt -P -n -k -o TARGET,SOURCE,FSTYPE,OPTIONS`, with the columns named
and in key-value form, in which every unsafe character is hex-escaped, so
a mount point with a space in it, or an empty column, is read like any
other. `/etc/fstab` is read as a file, with its octal escapes (`\040`).
A mount point covered by a later mount is listed once, as the last one.

## What is left out

A mounted filesystem is recorded when it is listed in fstab, when it is the
root, or when it is a real filesystem somewhere an administrator would put
one. Left out, because the kernel and the container runtimes create them
and they come and go without anyone's decision:

- kernel and virtual filesystems: `proc`, `sysfs`, `cgroup`, `cgroup2`,
  `devpts`, `devtmpfs`, `mqueue`, `securityfs`, `debugfs`, `tracefs`,
  `configfs`, `fusectl`, `pstore`, `bpf`, `binfmt_misc`, `autofs`,
  `hugetlbfs`, `rpc_pipefs`, `nsfs`, `selinuxfs`, `efivarfs`; and
  `overlay` and `squashfs` (container layers, snaps);
- anything under `/proc`, `/sys`, `/dev`, `/run` (the per-login `tmpfs`
  among it), `/snap` and the storage of container runtimes
  (`/var/lib/docker`, `/var/lib/containers/storage`, `/var/lib/containerd`,
  `/var/lib/kubelet`, `/var/lib/lxcfs`);
- bind mounts of single files, such as a container's `/etc/hosts`.

A `tmpfs` on `/tmp`, an NFS share or a local disk is recorded. `swap`
lines of fstab are not mounts: the [Swap](../swap/README.md) kind reads
them. If the same mount point has two fstab lines, the first is read.

## Errors and privilege

- Without `findmnt`, the kind reports `findmnt: command not found`.
- A host without `/etc/fstab` (a container) has no fstab data: not an
  error.
- An unreadable `/etc/fstab` is reported as `permission denied`.
- Everything else is readable by an ordinary user.

## Limits

- A container shows its own mount namespace: the root overlay, the
  volumes it was given and a few `tmpfs`. The kind is marked `needsVM`
  because a mount's options and devices need a real host to be tested
  faithfully.
- Options are compared as the kernel prints them; `defaults` in fstab and
  the kernel's expansion of it differ in text, and a later step treats
  them as equivalent.

## Tests

`tests/<case>/` holds the step's tests, run by `go test ./internal/kinds`:
`findmnt.txt` is the recorded output of the fake `findmnt`, `bin/stat` a
fake `stat -f`, `root/` the files the step reads, and `expected.json` the
objects and errors the step must print. The `stale` case checks the limit
on filesystems that do not answer.
