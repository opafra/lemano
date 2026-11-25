# lemano unlock

Release a target's lock left by a command that is gone

## Description

```text
Release the lock on a target, whoever holds it. It does not touch the
target or its history.

Use it only when the command that holds the lock is no longer running: a
lock released under a running discover lets a second writer in. --force is
required to say so.
```

## Synopsis

```
lemano unlock NAME --force
```

## Examples

```sh
lemano unlock web-07 --force
lemano discover web-07
```

## Flags

| Flag | Type | Default | Description |
|---|---|---|---|
| `--force` |  |  | release the lock even though another command may hold it |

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
