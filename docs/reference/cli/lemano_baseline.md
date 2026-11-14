# lemano baseline

Accept a generation as a target's baseline

## Description

```text
Accept generation SEQ of a target, or its latest generation, as the
target's baseline: the reference its later generations are compared with.
The baseline points to the generation; nothing is copied, and history is
not changed. A generation that already is the baseline is left as it is,
and the baseline is shown.

Each object of a later generation is then in sync (the same as in the
baseline), changed, added (not in the baseline) or missing (in the
baseline, no longer seen). lemano diff NAME --baseline lists them, and
lemano get target NAME counts them.
```

## Synopsis

```
lemano baseline NAME [SEQ]
```

## Examples

```sh
lemano baseline web-07
lemano baseline web-07 3
lemano baseline web-07 --show
```

## Flags

| Flag | Type | Default | Description |
|---|---|---|---|
| `-o`, `--output` | string |  | output format: json or yaml (default: a table for people) |
| `--show` |  |  | only show the baseline, changing nothing |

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
