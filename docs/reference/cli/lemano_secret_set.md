# lemano secret set

Store a secret, replacing one of the same name

## Synopsis

```
lemano secret set NAME [--from-stdin]
```

## Examples

```sh
lemano secret set ssh/web-07-sudo
lemano secret set ssh/deploy-key --from-stdin < ~/.ssh/deploy_key
```

## Flags

| Flag | Type | Default | Description |
|---|---|---|---|
| `--from-stdin` |  |  | read the value from standard input instead of the terminal |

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

- [lemano secret](lemano_secret.md): the parent command
