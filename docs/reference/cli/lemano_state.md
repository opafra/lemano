# lemano state

List, show and export the recorded state of a target

## Synopsis

```
lemano state
```

## Examples

```sh
lemano state list web-07 --flagged
lemano state list -A -l env=prod
lemano state show web-07 Package/nginx
lemano state pull web-07 --out web-07.yaml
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
- [lemano state list](lemano_state_list.md): List the objects a generation of a target holds
- [lemano state pull](lemano_state_pull.md): Write the declaration of a server from what was read on it
- [lemano state show](lemano_state_show.md): Show the attributes of one object of a target
