# lemano state pull

Export the whole recorded state of a target

## Description

```text
Export the state of one generation of a target (the latest, or the
one -g names): the facts the generation records and the objects that
define the server, with their status and the conditions and notes their
kind declares. The document is a StateList; docs/reference/lemano/state.md
describes it.

The objects that do not define the server (kernel parameters no file
sets, packages installed with the system or as dependencies, files that
match their package, static or idle services, system accounts) are
counted, kind by kind with the rule, in the summary at the head of the
document, and an object that differs from the baseline or has a condition
is always listed. Fields that only serve the store's comparisons, empty
lists and false flags are left out. --all exports every object with every
field and the full sshd settings, as the store holds them.

It is YAML by default, as a state meant to be read and kept; -o json
gives JSON. Sensitive fields hold keyed hashes, never their values, and
the content of files is not part of it, as with lemano state list -o.

With --out the document goes to FILE instead of standard output, and
nothing else is printed. FILE is replaced atomically, a reader sees the
old file or the new one whole, and is readable by its owner alone: it
describes a server.
```

## Synopsis

```
lemano state pull NAME [-g N] [-o json|yaml] [--out FILE]
```

## Examples

```sh
lemano state pull web-07 > web-07.yaml
lemano state pull web-07 --all --out state/web-07-all.yaml
lemano state pull web-07 --out state/web-07.yaml
lemano state pull web-07 -g 3 -o json | jq '.items | length'
```

## Flags

| Flag | Type | Default | Description |
|---|---|---|---|
| `--all` |  |  | export every object with every field, not only those that define the server |
| `-g`, `--generation` | int64 | `-1` | the generation to export (default: the latest) |
| `--out` | string |  | write the document to this file, replacing it atomically, readable by its owner alone |
| `-o`, `--output` | string |  | output format: yaml or json (default: yaml) |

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

- [lemano state](lemano_state.md): the parent command
