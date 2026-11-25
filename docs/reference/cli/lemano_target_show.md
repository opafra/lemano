# lemano target show

Show one target: its last pass, schedule, connection and conditions

## Description

```text
Show one target as recorded by its last discover: a table row and the
notes below it (schedule, connection, what the last pass did not read,
conditions) by default, or the target as a KRM object with its status
with -o.
```

## Synopsis

```
lemano target show NAME [-o json|yaml]
```

## Examples

```sh
lemano target show web-07
lemano target show web-07 -o yaml
```

## Flags

| Flag | Type | Default | Description |
|---|---|---|---|
| `-o`, `--output` | string |  | output format: json or yaml (default: a table for people) |

## Flags inherited from parent commands

| Flag | Type | Default | Description |
|---|---|---|---|
| `--log-level` | string | `warn` | log level on standard error: debug, info, warn or error |
| `--no-color` |  |  | never colour the text (colour is also off when $NO_COLOR is set, when $TERM is dumb and when the output is not a terminal; $FORCE_COLOR turns it on, over $NO_COLOR) |
| `--password-prompt` |  |  | ask on the terminal for the login password of each target whose file names none |
| `--ssh-config` | string |  | ssh configuration file that targets' connection settings are read from, or none to read none (default $LEMANO_SSH_CONFIG, else the files ssh reads) |
| `--store` | string |  | path of the store (default $LEMANO_STORE, else $XDG_DATA_HOME/lemano/lemano.db) |
| `--sudo-password-prompt` |  |  | ask on the terminal for the sudo password of each target whose file names none |

## Exit codes

See [exit codes](../lemano/exit-codes.md).

## See also

- [lemano target](lemano_target.md): the parent command
