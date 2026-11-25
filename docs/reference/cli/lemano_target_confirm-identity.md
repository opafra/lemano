# lemano target confirm-identity

Accept a target's new machine identity

## Description

```text
Accept the new machine identity of a target that carries the
IdentityChanged condition, after a reinstall or a replacement. The next
discover records the new facts as a generation, which starts the target's
new identity in its history.
```

## Synopsis

```
lemano target confirm-identity NAME
```

## Examples

```sh
lemano target confirm-identity web-07
lemano target show web-07
```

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
