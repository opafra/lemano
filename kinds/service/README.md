# Service

A systemd service unit (`ssh`, `nginx`, `getty@tty1`), with its state, the
files that define it and the settings systemd merged from them.

## Identity

The unit name without `.service`: `ssh`, `getty@tty1`. A template is named
with its trailing `@`: `getty@`.

## What is read

| Field | Meaning |
|---|---|
| `loadState` | `loaded`, `masked`, `bad-setting`, `error` or `merged`. |
| `activeState` | `active`, `inactive`, `failed`, `activating`, `deactivating`, `reloading` or `maintenance`. A failed service is reported, not judged. |
| `unitFileState` | `enabled`, `disabled`, `static`, `masked`, `indirect`, `generated`, `linked`. Absent for a unit without a file. |
| `fragmentPath` | The unit file that defines the unit. |
| `dropIns` | The drop-in files merged into it, in the order systemd applies them. |
| `triggeredBy` | The socket, timer or path units that start the service on demand, sorted: systemd changes their order after a reload. |
| `after`, `before` | The services systemd starts this one after and before, sorted. |
| `needsDaemonReload` | A unit file changed on disk since systemd loaded it. |
| `restart`, `type`, `user` | The effective `Restart=`, `Type=` and `User=`, after the drop-ins. |

`triggeredBy` is what keeps an on-demand service from looking broken: on
Ubuntu 26.04 `ssh.service` is `inactive` because `ssh.socket` starts it
when someone connects. Socket and timer units are not read as objects of
their own yet.

`after` and `before` are the ordering relations `systemctl show`
reports: a unit's own `After=` and `Before=` and those other units
declare towards it. systemd shows the latter only while the other unit
is loaded, so each relation read on either side of the pass is given to
both services: the lists do not change with what happens to be loaded.
Only relations between services that are objects of the same pass are
kept. A unit the kind leaves out, a per-login instance among them, comes
and goes with sessions. The relations systemd adds by default go to
targets, slices and sockets, which would make every service list the
same units, and units of other types are not objects. An export starts
the services it writes in this order.

Volatile, shown with each pass and never stored: `subState`, `nRestarts`
and `execMainStartTimestamp`.

The content of the unit files and drop-ins is not in this object: files
under `/etc/systemd/system` are `File` objects with their content, and a
vendor unit edited in place is reported by the package manager.

## How the units are found

`systemctl list-units` knows the units loaded in memory, including
instances such as `getty@tty1`; `systemctl list-unit-files` knows the unit
files, loaded or not. The kind takes both lists and reads every unit with
`systemctl show`, so a unit has the same fields whether or not systemd
happens to hold it in memory. Only documented output is used. `show`
stops at a name it cannot read, so a failed batch is read again unit by
unit, and a unit that still fails gets an error naming it.

## What is left out

- Units that are not found (a name another unit refers to) and transient
  units (`systemd-run`, scopes).
- Aliases: the unit they point to is read under its own name.
- Instances that come and go with logins and connections: `user@*`,
  `user-runtime-dir@*` and per-connection instances of a socket
  (`sshd@3-10.0.0.1:22-10.0.0.2:50000`). Their templates are listed.
- Environment settings and command lines (`Environment=`, `ExecStart=`):
  they sometimes hold credentials, and a status is stored in clear. The
  unit file's content, kept encrypted as a `File`, has them.

## Errors and privilege

- On a host where systemd is not running (the directory
  `/run/systemd/system` does not exist: a plain container, an init system
  other than systemd) or where `systemctl` is missing, the kind is **not
  supported on this host**: it reads nothing, and the pass stays complete.
  This is not a failure, and not a gap.
- When systemd is running but `systemctl list-units` fails, the kind
  reports it and reads nothing: that is a failure.
- Everything is readable by an ordinary user, so there is no privilege
  gap.

## Limits

- A drop-in path with a space in it is split into two. systemd's own
  output does not separate them.
- A template has only `unitFileState`: `systemctl show` refuses a name
  without an instance.

## Tests

`tests/<case>/` holds the step's tests, run by `go test ./internal/kinds`:
`bin/systemctl` is a fake that answers from the case's recorded output,
and `expected.json` is what the step must print. The recorded output has
the format of systemd 252 to 259, which all print these properties alike.
