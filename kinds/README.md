# Kinds

This directory holds Lemano's built-in kinds: the types of resource a
discovery pass reads on a server. Each kind is a folder named after the
kind in lowercase:

```
kinds/sysctl/
  kind.yaml     the declaration, checked against schemas/kind.json
  schema.json   the JSON Schema (draft 2020-12) of the kind's fields
  read.sh       the read step, POSIX sh
  tests/        the step's tests
  README.md     what the kind reads, its limits
```

`helpers.sh` is the shell library placed in front of every step. It
describes the functions and variables a step can use. A step prints one
record per field of each object it finds, and an error record for what it
cannot read; it never stops the pass.

What a step cannot read for lack of privilege is reported with a message
containing "permission denied" (`lemano_emit_denied` writes one), and no
other failure uses these words. The engine relies on them: on a target
whose `spec.connector.privilege` is `user` (run without sudo on purpose),
such a gap is recorded as skipped (needs root) and the pass stays
complete; a kind whose only problems are such gaps counts as read when it
printed objects, and as skipped when it printed none. On a target that
expects root, the same gap makes the pass partial.

A kind that cannot apply on a host at all, because the host lacks what the
kind is about (`Package` on a host with neither `dpkg` nor `rpm`, `Service`
on a host where systemd is not running), says so with
`lemano_emit_unsupported`: one record with an empty scope and the fixed
message "not supported on this host", and nothing else. That is neither a
failure nor a privilege gap: the engine records the kind as not supported
on this host, its objects are absent, and the pass stays complete. A tool
that is missing on a host the kind supports is still an error.

## Sensitive fields

No secret is ever stored in plain text, yet some fields are free text an
administrator may have put a secret in: a cron command run with
`-pPASSWORD`, a sudo command given a token, the command an SSH key is
forced to run. A kind lists such fields in `kind.yaml`, next to the
volatile ones:

```yaml
fields:
  volatile: []
  sensitive: [rules.*.commands.*, aliases.*.commands.*]
```

A path names a string field of `schema.json`'s status: dots go into
nested fields, and `*` stands for every element of an array. A
sensitive field is neither volatile nor part of the identity, since both
are shown in plain text.

The step prints the value as it is: it travels over the SSH session like
file content does. Before the object goes any further, the engine replaces
each value by its keyed hash, `hmac-sha256:` and 64 hexadecimal digits:
an HMAC-SHA-256, under the store's own hash key, of the value's SHA-256,
the form file content has in the `File` kind's records. The hash is the
same for the same value in one store, so an unchanged value never writes
a generation and a changed one shows as a changed object; without the
store's key it cannot be checked against a guess, so records can be read
and shared without the value. The text itself is kept only where it
already is, in the encrypted content of the file that holds it, so a
kind marks a field sensitive only when that file is read as a `File`.

A sensitive field's schema checks only its type (and, if needed, its
length from below): `enum`, `const`, `pattern`, `format` and `maxLength`
are refused, since the keyed hash takes the value's place and a failed
check would describe the value. An object that does not match its schema
is reported by field path and keyword only, never with a value.

The identity of an object is shown wherever the object is named, so it
never holds such a value, nor a plain hash of one, which could be checked
against guesses. A step that names objects after such text sends the
text's SHA-256 (64 lowercase hexadecimal digits, then `#2`, `#3`... for a
repeat) as the last identity field, and the kind declares that field as
`keyedIdentity`: the engine keeps 12 hexadecimal digits of its keyed hash
in its place, before anything names the object. An identity of the same
kind whose last part is no digest (a Cron script named by its path) is
kept as it is. Such names are stable in
one store and differ from one store to another.

The engine embeds the declarations, schemas, read steps and the library,
and checks them when it starts. Every `.sh` file passes ShellCheck in
POSIX mode.

Unlike the engine, everything in this directory is licensed under the
[Apache License 2.0](LICENSE), so kinds can be written, copied and
shared by software under any licence.

## Effective reads

Where software can report the value it actually uses, as opposed to what
its files say, the pass records that value beside the files, so that drift
can be judged on it. Where the value belongs to a resource of a kind, the kind
records it as a status field next to the file-based one (`Sysctl` keeps
`live` and `persisted`) and names the command in `effectiveRead`. Where it
belongs to no kind, the facts step records it as a fact: sshd's settings,
from `sshd -T`, are the fact `ssh.effective`. A setting that holds a command
or free text (`AuthorizedKeysCommand`, `AuthorizedPrincipalsCommand`,
`ForceCommand`, `SetEnv`, `Subsystem`, `VersionAddendum`) is kept as the
keyed hash of its value, as a sensitive field is, so that nothing a
command line carries is stored and a change still shows; a subsystem
keeps its name (`sftp`) before the keyed hash of its command.
