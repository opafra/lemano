# lemano history

Show a target's generations, and its passes and blind windows

## Description

```text
Show a target's generations, oldest first. With --passes, also show every
discovery pass, and the blind windows: the periods in which the target was
not seen, from the last pass that reached it to the next one. A window opens
when no pass succeeded for two intervals, the interval being the target's
spec.discovery.interval (one hour by default). Passes that found the target
unreachable are counted in the window they fall in.
```

## Synopsis

```
lemano history NAME [--passes]
```

## Examples

```sh
lemano history web-07
lemano history web-07 --passes
lemano history web-07 -o json
```

## Flags

| Flag | Type | Default | Description |
|---|---|---|---|
| `-o`, `--output` | string |  | output format: json or yaml (default: a table for people) |
| `--passes` |  |  | also show every pass and the blind windows |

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

- [lemano](lemano.md): the parent command
