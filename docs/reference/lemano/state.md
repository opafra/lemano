# State

The state of a target is what its generations recorded: the facts of the
server and one object for each thing a pass read on it. The `state`
commands read it from the store. They connect to no server and write
nothing on one.

```text
lemano state list NAME [--kind K] [--flagged] [--all] [-g N] [-o json|yaml]
lemano state list -A [-l SELECTOR] [--kind K] [--flagged] [--all] [-o json|yaml]
lemano state show NAME ADDRESS [-g N] [-o json|yaml]
lemano state pull NAME [--all] [-g N] [-o json|yaml] [--out FILE]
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
identities (see [What a state lists](#what-a-state-lists)). An address the generation does not have is a usage error
(exit 2) that names `state list`.

## What a state lists

A server holds thousands of objects, and most of them are the system's
own: 900 kernel parameters at their defaults, packages pulled in as
dependencies, files that match their package. `state list` and `state pull`
list what defines the server and count the rest, so that the list is short
enough to read. Everything is still recorded and compared: a change in any
object shows in `lemano diff`, and `--all` lists every object with every
field, as the store holds it. `state show` shows any object in full.

An object is listed when:

- it differs from the target's baseline (changed or added), or it has a
  condition, whatever its kind: drift and what needs attention are never
  counted away;
- its kind always lists its objects: Cron, Mount, Swap, ContainerMount,
  SudoRule, FirewallRule, SshAuthorizedKey and Checkout;
- or the rule of its kind says so:

| Kind | Listed | Counted |
|---|---|---|
| Sysctl | a parameter a file under `/etc`, `/run` or `/usr/local/lib` sets; one whose live value is not the value the files set; one no file sets whose live value changed since the first generation | the others: set only by the system's own files (`/usr/lib`, `/lib`) at the value in force, or set by nothing and unchanged |
| Package | installed by hand and not with the system; held; not in the installed state | installed with the system, or only as dependencies |
| File | differs from its package, or belongs to no package; one the target adds | package files that match or were not verified against their package, directories, and links and files that package and system tools generate (see below) |
| Service | enabled, running or failed; defined or changed by a file under `/etc` | static, disabled or idle units the vendor defines |
| User | an ordinary account; a system account with a login shell or a password | system accounts with no login shell and no password |
| Group | an ordinary group; a system group that has members | system groups without members |

A parameter changed by hand before the first generation looks like a
default and is counted: the first generation is the starting point.
A user and a group carry a `system` flag: whether the ID is outside the
range the host's `/etc/login.defs` gives ordinary accounts (`UID_MIN` to
`UID_MAX`, `GID_MIN` to `GID_MAX`; 1000 to 60000 when it sets none). A
group recorded before the kind read the flag is listed. A package file
whose check was not made (no root, or the time ran out) is counted as not
verified against its package, and listed only when it differs from the
baseline or has a condition. A directory is counted because what it holds carries its
definition; a changed or added directory is listed.

That a file belongs to no package does not prove it was made by hand. The
places where package scripts, `update-alternatives`, `systemctl enable`,
the account tools and the certificate tools write are a shipped list
(`internal/files/generated.go`, version 1): links in `/etc/alternatives`,
the `*.wants`, `*.requires` and `*.upholds` folders of systemd, the `rc?.d`
folders and `/etc/ssl/certs`; the certificate bundle and the extracted
trust store; the `passwd-`, `shadow-`, `group-`, `gshadow-`, `subuid-` and
`subgid-` copies; the SSH host keys; and `/etc/.updated`. A regular file
put in a place that holds links is listed.

Below the table of `state list`, and in the `summary` of `state pull` and
of `-o`, each kind says how many of its objects are listed and how many are
only counted, with the rule in words. An object of the baseline that the
generation no longer has cannot be listed: its number is given too
(`missingFromBaseline`; `lemano diff NAME --baseline` names them).
`--flagged` narrows the list to objects that are always listed, so it has no
summary, and neither has `--all`.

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

`state pull` exports the state of one generation: the facts it records and
the objects that define the server with their stored status, or with
`--all` every object. It is YAML by default, meant to be read, kept and
compared; `-o json` gives JSON, with the same content. `--out FILE`
writes the document to FILE, replacing it atomically, readable by its
owner alone, and prints nothing else.

The document is a `StateList`:

| Field | Meaning |
|---|---|
| `formatVersion` | `"1.0"`, as in every document Lemano prints. |
| `apiVersion`, `kind` | `lemano.dev/v1alpha1` and `StateList`. |
| `target` | The target's name. |
| `generation` | The generation the state belongs to. |
| `summary` | What the list leaves out; absent with `--all`. |
| `facts` | The facts the generation records: host name, operating system, kernel, architecture and the like. The full effective sshd settings are left out without `--all`. |
| `items` | The objects, sorted by kind and identity. |

The `summary` has one entry for each kind: `listed`, `counted` and, when
some are counted, the `rule`. It also names `missingFromBaseline` and the
command that gives every object (`all`).

Without `--all`, the status of an object leaves out what only serves the
store's comparisons: for a file the keyed hash of its content and the
reference to the stored copy; for a service the order lists `after` and
`before`; empty lists and flags that are false (a file's `packageModified`
and the password flags of a user stay, for there `false` means that the
check was made). A sensitive field reads `(sensitive value)`, as in
`state show`, in place of its keyed hash.

Each item has:

| Field | Meaning |
|---|---|
| `kind`, `id` | The object's kind and identity. |
| `status` | What the pass recorded, as the kind defines it. |
| `conditions`, `notes` | What the kind declares about the object, computed when the state is exported. |

The same rules apply as to every output of the store: a field a kind
keeps sealed holds a keyed hash (a marker without `--all`), never its
value; the content of files is not part of the document.
