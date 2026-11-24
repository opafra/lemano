# lemano get

Show the targets the store knows, or the objects of one

## Description

```text
Show the targets the store knows, as recorded by their last discover: a
table by default, or the targets as KRM objects with their status with -o.

Selectors match the labels the target files declare and the labels derived
from discovered facts (os, os.version, family, arch).

"get objects NAME" lists the objects a target's generation holds (the
latest, or the one --generation names) with the conditions and notes their
kinds declare. They are computed when shown from what was recorded, never
stored. With -o, each object carries its stored status.

"get objects -A" lists the objects of the latest generation of every
target, or of those -l selects, with a TARGET column; with -o, each object
names its target. It takes no name and no --generation. Targets that have
no generation yet are left out.
```

## Synopsis

```
lemano get targets|target|objects [NAME] [-l SELECTOR] [-o json|yaml]
```

## Examples

```sh
lemano get targets
lemano get target web-07 -o yaml
lemano get objects web-07 --flagged
lemano get objects web-07 --kind Sysctl --generation 3
lemano get objects -A --flagged
lemano get objects -A -l env=prod --kind Package -o json
```

## Flags

| Flag | Type | Default | Description |
|---|---|---|---|
| `-A`, `--all-targets` |  |  | get objects: list the objects of every target's latest generation (with -l, of the targets it selects) |
| `--flagged` |  |  | get objects: keep only the objects that have a condition or a note |
| `-g`, `--generation` | int64 | `-1` | get objects: the generation to show (default: the latest) |
| `-k`, `--kind` | string |  | get objects: keep only the objects of this kind |
| `-o`, `--output` | string |  | output format: json or yaml (default: a table for people) |
| `-l`, `--selector` | string |  | label selector: key=value pairs separated by commas, all of which must match |

## Flags inherited from parent commands

| Flag | Type | Default | Description |
|---|---|---|---|
| `--log-level` | string | `warn` | log level on standard error: debug, info, warn or error |
| `--password-prompt` |  |  | ask on the terminal for the login password of each target whose file names none |
| `--ssh-config` | string |  | ssh configuration file that targets' connection settings are read from, or none to read none (default $LEMANO_SSH_CONFIG, else the files ssh reads) |
| `--store` | string |  | path of the store (default $LEMANO_STORE, else $XDG_DATA_HOME/lemano/lemano.db) |
| `--sudo-password-prompt` |  |  | ask on the terminal for the sudo password of each target whose file names none |

## Exit codes

See [exit codes](../lemano/exit-codes.md).

## See also

- [lemano](lemano.md): the parent command
