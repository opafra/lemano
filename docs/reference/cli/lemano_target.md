# lemano target

List and show targets, re-pin a host key, confirm a new identity or end a trial

## Synopsis

```
lemano target
```

## Examples

```sh
lemano target list
lemano target show web-07
lemano target rekey web-07 --fingerprint SHA256:Qx3...
lemano target confirm-identity web-07
lemano target end-trial web-07 --undo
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

- [lemano](lemano.md): the parent command
- [lemano target confirm-identity](lemano_target_confirm-identity.md): Accept a target's new machine identity
- [lemano target end-trial](lemano_target_end-trial.md): Undo or keep a revert's trial that nothing finished on a target
- [lemano target list](lemano_target_list.md): List the targets the store knows
- [lemano target rekey](lemano_target_rekey.md): Pin a target's new host key, given its exact fingerprint
- [lemano target show](lemano_target_show.md): Show one target: its last pass, schedule, connection and conditions
