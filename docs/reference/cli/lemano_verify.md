# lemano verify

Check a target's hash chain

## Description

```text
Walk a target's generations from generation 0 and check each against its
hash and its parent's, with the object records and blobs it refers to.
The first break is reported and the exit code is 6.
```

## Synopsis

```
lemano verify NAME
```

## Examples

```sh
lemano verify web-07
lemano verify web-07 -o json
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

- [lemano](lemano.md): the parent command
