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

The engine embeds the declarations, schemas, read steps and the library,
and checks them when it starts. Every `.sh` file passes ShellCheck in
POSIX mode.

Unlike the engine, everything in this directory is licensed under the
[Apache License 2.0](LICENSE), so kinds can be written, copied and
shared by software under any licence.
