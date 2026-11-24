# State

The state of a target is what its generations recorded: the facts of the
server and one object for each thing a pass read on it. The `state`
commands read it from the store. They connect to no server and write
nothing on one.

```text
lemano state list NAME [--kind K] [--flagged] [-g N] [-o json|yaml]
lemano state list -A [-l SELECTOR] [--kind K] [--flagged] [-o json|yaml]
lemano state show NAME ADDRESS [-g N] [-o json|yaml]
lemano state pull NAME [-g N] [-o json|yaml] [--out FILE]
```

The flags and examples of each command are also on its
[generated page](../cli/lemano_state.md).

## Addresses

An object is named as `lemano diff` prints it: its kind, a slash and its
identity. The identity is the object's own name, so a path keeps its
leading slash.

```text
Package/nginx
Service/nginx
File//etc/nginx/nginx.conf
Sysctl/vm.swappiness
```

`state list` prints the objects of a generation with their kinds and
identities. An address the generation does not have is a usage error
(exit 2) that names `state list`.

## state show

`state show` prints one object's recorded attributes as a block, sorted
by name, with nested maps and lists indented:

```text
# File//etc/app/app.conf: generation 3 of web-07
# baseline (generation 1): changed
~ File "/etc/app/app.conf" {
      group  = "root"
~     mode   = "0640"
      owner  = "root"
      sha256 = "2c26b46b68ffc68ff99b453c1d304134"
      size   = 214
      type   = "file"
~ }
# content: not shown: the file may hold secrets, it is not world-readable
```

- A sensitive field reads `(sensitive value)`: neither the value nor the
  keyed hash that stands for it in the store is shown.
- The content of a file is never printed. Its hash is among the
  attributes. The last line says why a diff would not show the content
  either, or that a diff shows how it changed.
- When the target has a baseline, `~` marks each field that differs from
  the accepted state, and a field the baseline had and the object no
  longer has is named below the block. `+` marks every line of an object
  the baseline does not have.
- The conditions and notes that the object's kind declares follow the
  block.

With `-o`, the object is printed as stored, as a KRM object with its
status; sensitive fields hold keyed hashes.

## state pull

`state pull` exports the whole state of one generation: the facts it
records and every object with its stored status. It is YAML by default,
meant to be read, kept and compared; `-o json` gives JSON. `--out FILE`
writes the document to FILE, replacing it atomically, readable by its
owner alone, and prints nothing else.

The document is a `StateList`:

| Field | Meaning |
|---|---|
| `formatVersion` | `"1.0"`, as in every document Lemano prints. |
| `apiVersion`, `kind` | `lemano.dev/v1alpha1` and `StateList`. |
| `target` | The target's name. |
| `generation` | The generation the state belongs to. |
| `facts` | The facts the generation records: host name, operating system, kernel, architecture and the like. |
| `items` | The objects, sorted by kind and identity. |

Each item has:

| Field | Meaning |
|---|---|
| `kind`, `id` | The object's kind and identity. |
| `status` | What the pass recorded, as the kind defines it. |
| `conditions`, `notes` | What the kind declares about the object, computed when the state is exported. |

The same rules apply as to every output of the store: a field a kind
keeps sealed holds a keyed hash, never its value; the content of files
is not part of the document.
