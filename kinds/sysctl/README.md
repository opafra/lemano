# Sysctl

A kernel parameter (`net.ipv4.ip_forward`), with its live value and the
value the configuration files set at boot.

## Identity

The parameter's dotted name, as `sysctl -a` prints it. A key written with
`/` separators in a file (`net/ipv4/conf/eth0.100/rp_filter`) is read in
the same dotted form (`net.ipv4.conf.eth0/100.rp_filter`).

## What is read

| Field | Meaning |
|---|---|
| `live` | The value the kernel uses now, from `sysctl -a`. Several numbers are separated by tabs; a value of several lines keeps its lines. Absent when the kernel has no such parameter (a module that is not loaded). |
| `persisted` | The value the files set at boot: the last one applied. |
| `source` | The file that sets `persisted`. |
| `sources` | Every file that sets the parameter, with its value, in the order they apply. |

The files are those `sysctl --system` and `systemd-sysctl` read, in their
order: every `*.conf` in `/etc/sysctl.d`, `/run/sysctl.d`,
`/usr/local/lib/sysctl.d`, `/usr/lib/sysctl.d` and `/lib/sysctl.d`, sorted
by file name, a file in an earlier directory hiding a file of the same
name in a later one, then `/etc/sysctl.conf`. A file that links to one
already read is read once, under its real path.

The kind has no volatile field.

## What is left out

Parameters that are counters, identifiers or status rather than settings
change on every read or with the hardware, and are not recorded:
`dev.cdrom.info` (the list of CD-ROM drives), `fs.dentry-state`, `fs.file-nr`,
`fs.inode-nr`, `fs.inode-state`, `fs.aio-nr`, `fs.quota.*`,
`kernel.ns_last_pid`, `kernel.pty.nr`, `kernel.random.entropy_avail`,
`kernel.random.uuid` and `net.netfilter.nf_conntrack_count`. Two hold
values that must not leave the host: `kernel.random.boot_id` (the boot ID)
and `net.ipv4.tcp_fastopen_key` (a key).

`vm.user_reserve_kbytes` and `vm.admin_reserve_kbytes` are computed by the
kernel from the memory it finds at boot, and again when memory is added or
removed, so their live values differ from one boot to the next. While no
file sets one, its live value is not recorded; a value a file sets is
recorded and compared like any other.

## Errors and privilege

- Without `sysctl`, the kind reports `sysctl: command not found` and is
  marked failed.
- An ordinary user cannot read a few parameters (`kernel.cad_pid`,
  `kernel.usermodehelper.*`, ...): the others are read, and one error
  counts the ones that were not.
- In a user namespace, a parameter whose file the host's root owns cannot
  be read, even by the namespace's root. It gets its own error with the
  reason `hostKernel`, and does not make the pass partial.
- A configuration file that cannot be read gives an error naming it.

## Limits

- In a container most parameters belong to the host's kernel, and those of
  the network stack to the container's network namespace: the kind needs a
  virtual machine to be tested faithfully (`needsVM: true`).
- A glob key in a file (`net.ipv4.conf.*.rp_filter`) is recorded as
  written; it is not expanded to the parameters it matches.

## Tests

`tests/<case>/` holds the step's tests, run by `go test ./internal/kinds`:
`case.json` names the fake tools, `root/` the files read, and
`expected.json` the objects and errors the step must print. The lab
scenario (a parameter changed by hand gives one changed object) is in
`test/e2e/sysctl_e2e_test.go`.
