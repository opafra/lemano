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
or free text is recorded as `(set)` and never with its value, so that
nothing a command line carries is stored.
