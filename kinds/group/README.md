# Group

A local group (`sudo`), with its ID and the accounts it lists as members.

## Identity

The group's name, as `/etc/group` lists it.

## What is read

| Field | Meaning |
|---|---|
| `gid` | The group ID. |
| `system` | Whether the group ID is outside the range of ordinary groups: `GID_MIN` to `GID_MAX` in `/etc/login.defs`, 1000 to 60000 when the file does not set them. |
| `members` | The accounts `/etc/group` lists as members, sorted, each once. Absent when there are none. |

An account whose primary group this is does not appear in `members`: the
`User` object's `gid` says so.

Groups are read from `/etc/group` directly, not through the name service,
so groups of a directory service (LDAP, SSSD) are not recorded. The
group password field and `/etc/gshadow` are not read.

The kind has no volatile field.

## Errors and privilege

- `/etc/group` is readable by every account, so the kind needs no
  privilege.
- A group listed twice gives an error, and the first entry is read. An
  entry that is not valid and entries that refer to the name service
  (`+` or `-`) give errors.
- Without `/etc/group`, the kind reports it and records nothing.

## Tests

`tests/<case>/` holds the step's tests, run by `go test ./internal/kinds`:
`case.json` names the fake tools, `root/` the files read, and
`expected.json` the objects and errors the step must print. The lab test
is `test/e2e/accounts_e2e_test.go`.
