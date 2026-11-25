# Cron

A scheduled command: one line of a crontab, or one script run by
`run-parts` from `/etc/cron.hourly` and its siblings.

## Identity

A scope and a short hash, joined by `/`:

- a user crontab: `<user>/<hash>`;
- `/etc/crontab`: `/etc/crontab/<hash>`;
- a file in `/etc/cron.d`: `/etc/cron.d/<file>/<hash>`;
- a periodic script: its path, `/etc/cron.daily/logrotate`.

The hash is 12 hexadecimal digits of a keyed hash, under the store's key,
of the SHA-256 of the entry's schedule, user and command: the step sends
the SHA-256 and the engine keeps the keyed hash in its place. The name
never repeats the command line, which can hold a credential and would
otherwise appear wherever a name is shown, and it holds no plain hash of
it either, which could be checked against guesses. The same entry has the
same name in one store; another store names it differently. The
same entry twice in one file gets `#2`, `#3`. An entry whose schedule or
command is edited is a new object and the old one is removed.

## What is read

| Field | Meaning |
|---|---|
| `source` | `usercrontab`, `crontab`, `cron.d` or `periodic`. |
| `user` | The account the command runs as: a user crontab's owner, the user column of a system crontab, `root` for a periodic script. |
| `file` | The file that holds the entry. |
| `schedule` | The five time fields separated by single spaces, or `@daily` and the like. Absent for a periodic script. |
| `period` | For a periodic script: `hourly`, `daily`, `weekly`, `monthly` or `yearly`. |
| `command` | The command line as written; for a periodic script, its path. Sensitive: stored as its keyed hash (see below). |
| `env` | The `SHELL`, `PATH`, `MAILTO`, `CRON_TZ`, `HOME` and `LOGNAME` settings in effect for the entry. |

Other environment settings are not recorded: a crontab sometimes holds
credentials there. They stay in the file's content, which is kept
encrypted as a `File`.

The command itself can hold a credential too (`mysqldump -pPASSWORD`), so
it is a sensitive field: the engine stores the keyed hash of the command
(`hmac-sha256:...`, under the store's key) in place of the text. The same
command gives the same hash in one store, so an unchanged entry writes no
generation. The text is kept too, encrypted under the store's keys and
named by that hash (`fields.kept` in `kind.yaml`), for a declaration that
may show it; a crontab's content is also kept encrypted as a `File`.

The last runs of a command are not read, and the kind has no volatile
field. `anacron`'s own table and systemd timers are not read.

## What a declaration says

The five schedule fields default to `*`, which is never written. A script
of a periodic folder sets its `period` and none of the schedule fields,
`special` or `location`: the system gives it its time, and the schema
refuses the two together.

`location` says where the entry is kept: `usercrontab` (the default, not
written), `crontab` for the system crontab `/etc/crontab`, or `cron.d`.
The system crontab and the files of `/etc/cron.d` have a user column, so
their entries set `user`.

## Where it reads

The crontabs are read as files, not through `crontab -l -u`: no command is
needed, both cron implementations are read by the same code, and a crontab
the user may not read is told from an empty one by its permissions.

- `/etc/crontab` and the files of `/etc/cron.d`, which have a user column.
- The users' crontabs in the spool, one file per user:
  `/var/spool/cron/crontabs` for Debian's cron, `/var/spool/cron` for
  cronie. Only root can read it.
- The scripts of `/etc/cron.hourly`, `daily`, `weekly`, `monthly` and
  `yearly`.

A file counts when the cron that reads it would run it. Debian's cron
(recognised by `/var/spool/cron/crontabs`) takes only names made of
letters, digits, underscores and hyphens, in `/etc/cron.d` and in the
periodic directories. cronie skips names that start with `.` or `#`, end
with `~`, `.rpmsave`, `.rpmorig` or `.rpmnew`, and its `run-parts` also
skips `,v`, `.swp` and `.cfsaved`. Periodic scripts must be executable.
Cron also ignores a file that is not owned by root or is writable by
others; the kind lists such a file anyway.

A line that is not an entry (a malformed schedule, a missing command)
gives one error per file that counts the lines, without quoting them.

## Errors and privilege

- The users' spool cannot be listed without root: the kind reports
  `permission denied` for it. On a target declared to run without sudo
  this is a skipped gap, the rest is read and the pass stays complete.
- A crontab file that cannot be read gives the same error, naming it.
- A host without cron has none of these files: no object and no error.

## Tests

`tests/<case>/` holds the step's tests, run by `go test ./internal/kinds`:
`root/` is the file tree the step reads, `case.json` lists the files that
are executable, and `expected.json` the objects and errors the step must
print. The permission gap needs a user who is not root and is covered by
the lab scenario on the host declared `privilege: user`.
