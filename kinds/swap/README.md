# Swap

A swap area, a file or a device, that the kernel uses now, that
`/etc/fstab` lists, or that a systemd swap unit turns on at boot.

## Identity

The device of the fstab line as written (`/swapfile`, `UUID=...`,
`LABEL=...`), else the path the kernel or systemd gives the swap
(`/dev/zram0`).

## What is read

| Field | Meaning |
|---|---|
| `active` | The kernel uses the swap now. |
| `inFstab` | `/etc/fstab` has a swap line for it. |
| `origin` | What turns it on at boot: `fstab`, `unit` (a swap unit of systemd), `generator` (a unit a systemd generator makes at boot from its own configuration, such as a compressed swap in memory), or `kernel` (nothing: it was turned on by hand and is gone after a reboot). |
| `type` | `file` or `partition`, as the kernel names them (any block device is a partition). For a swap not in use, `file` when the path is a regular file and `partition` when it is a block device or a `UUID=`, `LABEL=`, `PARTUUID=` or `PARTLABEL=` name; absent otherwise. |
| `live.device`, `live.sizeBytes`, `live.priority` | The swap as the kernel lists it: its path, the space it gives, its priority (a negative one was chosen by the kernel). |
| `fstab.device`, `fstab.options` | The fstab line. |
| `file.sizeBytes`, `file.mode`, `file.owner`, `file.group` | The swap file. |
| `unit.name`, `unit.file`, `unit.source` | The swap unit systemd has loaded for it, its file, and the file it was generated from. |

`live` and `usage` are absent when the swap is not in use, `fstab` when
there is no line, `file` for a device, `unit` without systemd or without a
unit.

`usage.usedBytes` (the swap space in use) is volatile: shown with each
pass and never stored.

## How it reads

- `/proc/swaps` for what the kernel uses, with its octal escapes (`\040`)
  and its sizes in KiB;
- `/etc/fstab` as a file, its lines of type `swap`;
- `systemctl list-units --type=swap --all` and `systemctl show` for the
  swap units, when systemd runs;
- `systemd-detect-virt --container`, when there is one, to know whether
  the system read is a container.

A name is resolved before the sources are joined: `UUID=`, `LABEL=`,
`PARTUUID=` and `PARTLABEL=` through `/dev/disk/by-*`, and every path
with `readlink -f`, so the line `UUID=...` and the kernel's `/dev/sda2`
are one object. A swap file is read with `stat`. If the same device has
two fstab lines, the first is read.

The configuration of a generator (such as the compressed swap's) is a
file, recorded by the `File` kind; `vm.swappiness` is a `Sysctl`.

## Errors and privilege

- An unreadable `/proc/swaps` or `/etc/fstab` is reported as `permission
  denied`.
- A host without swap, without `/etc/fstab` or without systemd has no
  object, or no unit to join: not an error.
- `systemctl` failing on a host where systemd runs is an error.
- Everything else is readable by an ordinary user.

## Limits

- The kernel lists every swap it uses, those of other mount namespaces
  too: seen from a container, the host's. A swap that neither fstab nor a
  unit names is left out as another system's when the system read is a
  container (`systemd-detect-virt --container`, else the file a container
  engine leaves), even if its device node shows in `/dev`, and when its
  path exists nowhere in the system. A swap file deleted while in use is
  left out the same way.
- A container cannot turn a swap on. The kind is marked `needsVM`.
- A swap unit systemd has not loaded is not read.
- A name that cannot be resolved (a `UUID=` with no link under
  `/dev/disk/by-uuid`) stays apart from the device the kernel names.

## Tests

`tests/<case>/` holds the step's tests, run by `go test ./internal/kinds`:
`root/` the files the step reads (`proc/swaps`, `etc/fstab`, the swap
files), and the outputs of the fake `systemctl`.
