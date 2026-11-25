# SudoRule

A sudoers file sudo reads (`/etc/sudoers.d/deploy`), with its rules,
aliases, `Defaults` lines and include directives parsed.

## Identity

The file's path: `/etc/sudoers`, a file under `/etc/sudoers.d`, or any
other file an include directive names.

## What is read

| Field | Meaning |
|---|---|
| `entries` | The number of entries in the file; 0 for a file of comments only. |
| `rules` | The user specifications, in order, each with `users`, `hosts`, `runAs`, `options`, `tags`, `nopasswd` and `commands`. |
| `aliases` | The aliases the file defines: `type` (`User_Alias`, `Runas_Alias`, `Host_Alias`, `Cmnd_Alias`), `name`, and `members` or, for a `Cmnd_Alias`, `commands`. |
| `defaults` | The `Defaults` lines, as written, spaces made single. |
| `includes` | The include directives, as written, with the absolute path each names. |

In a rule, names are kept as written: users, `%groups`, `#IDs`, aliases
and negations (`!mallory`). `runAs` is the run-as list without its
parentheses (`ALL:ALL`, `root`, `:wheel`, empty for `()`), absent when
the rule has none. A run-as list, options (`CWD=`, `TIMEOUT=`...) and
tags (`NOPASSWD:`, `SETENV:`...) carry to the commands that follow them on
the same line, as sudo applies them; a line that changes them part way,
or names several host lists (`... : HOSTS = ...`), gives one rule per
part. `nopasswd` says whether `NOPASSWD` is in effect.

The files are found as sudo finds them: `/etc/sudoers` (or
`/etc/sudoers-rs`, which sudo-rs reads instead when it exists), then
every file named by `@include` and `@includedir`, or by their older
spellings `#include` and `#includedir`. A relative path is taken from
the directory of the file that names it, and `%h` stands for the short
host name. In an included directory, files are read in lexical order,
and names that end in `~` or contain a `.` are skipped, as sudo skips
them.

The content of the files is kept by the `File` kind, encrypted.

The kind has no volatile field.

## Sensitive fields

A command with its arguments can hold a credential (a password or a
token passed to a script). The commands of each rule (`rules.*.commands`)
and of each command alias (`aliases.*.commands`) are sensitive fields:
the engine stores the keyed hash of each command (`hmac-sha256:...`,
under the store's key) in place of its text. Their number and order stay
visible, the same command gives the same hash in one store, and a changed
command changes the object. The text of the commands is kept too,
encrypted under the store's keys and named by that hash (`fields.kept` in
`kind.yaml`), for a declaration that may show it; the file's content is
also kept encrypted as a `File`. Users, hosts, run-as lists, options, tags
and `Defaults` lines are recorded as written.

## What a declaration says

A file that holds one plain rule (no alias, `Defaults` line or include, no
option, no tag but `NOPASSWD`) is declared by the fields of one rule:
`users` or `group`, `hosts`, `runAs`, `nopasswd` and `commands`. Any other
file is declared as its content, in the order of the file, with `defaults`
(the `Defaults` lines as written), `aliases` (`type`, `name` and `members`
or `commands`), `rules` (`users`, `hosts` when not `ALL`, `runAs`
as written, absent for root, `options`, `tags` and `commands`) and
`includes` (the directives as written). The two forms exclude each other.

A command is written unless its text looks like it holds a secret, by the
rule of a file's content; whoever can read the file is not asked, since
sudoers files are rarely readable by every user. The command is then left
out of its rule or alias, which stays, and the declaration says which
command and why. A `Defaults` line that looks like a secret is left out the
same way. A file with no entry, only comments, has nothing to declare.

## What is not parsed

The parser follows the part of the sudoers grammar that sudo and sudo-rs
both accept, which covers the files the supported distributions ship.

- Aliases are recorded, not expanded, and `Defaults` lines are recorded
  as text, not interpreted.
- The effective rights of a user (`sudo -l -U user`) are not read.
- A line the parser does not understand gives an error naming the file
  and the line. A line that starts with `#` and a digit and is no rule is
  taken as a comment.
- Policies kept outside the sudoers files (LDAP, SSSD) are not read.

## Errors and privilege

- The sudoers files can only be read by root. Without it, the whole kind
  is reported as `permission denied`.
- An included file that does not exist gives an error naming it.
- Without `sudo`, the kind reports the missing tool and records nothing.

## Tests

`tests/<case>/` holds the step's tests, run by `go test ./internal/kinds`:
`case.json` names the fake tools, `root/` the files read, and
`expected.json` the objects and errors the step must print. The lab test
is `test/e2e/accounts_e2e_test.go`.
