# User

A local user account (`deploy`), with its IDs, groups, home directory,
shell and the state of its password.

## Identity

The login name, as `/etc/passwd` lists it.

## What is read

| Field | Meaning |
|---|---|
| `uid`, `gid` | The user ID and the ID of the primary group. |
| `groups` | The groups that list the account as a member in `/etc/group`, sorted. Absent when there are none. |
| `home`, `shell` | The home directory and the login shell; an empty shell means the system default. |
| `system` | Whether the user ID is outside the range of ordinary accounts: `UID_MIN` to `UID_MAX` in `/etc/login.defs`, 1000 to 60000 when the file does not set them. |
| `locked` | Whether the password field starts with `!`. |
| `hasPassword` | Whether the password field holds a password hash, locked or not. |
| `emptyPassword` | Whether the password field is empty, so that the account may log in without a password where the system allows it. |
| `lastLogin` | The time of the last login, from `lastlog`. Volatile: shown with each pass, never stored. |

Accounts are read from `/etc/passwd`, `/etc/shadow`, `/etc/group` and
`/etc/login.defs` directly, not through the name service: accounts of a
directory service (LDAP, SSSD) and accounts a service manager creates
while a service runs are not accounts of the host and are not recorded.

## Passwords

The password field (in `/etc/shadow`, or in `/etc/passwd` when the field
there is not `x`) is classified on the host, and only the result leaves
it, following shadow(5):

| Field | `locked` | `hasPassword` | `emptyPassword` |
|---|---|---|---|
| a hash (`$y$...`, `$6$...`) | false | true | false |
| `!` and a hash | true | true | false |
| `!`, `!!`, `!*` | true | false | false |
| `*` or another value no password matches | false | false | false |
| empty | false | false | true |

The hash itself, any part of it and any hash of it never leave the host:
not in the object, not in an error. The content of `/etc/shadow` is kept
only by the `File` kind, encrypted.

## Errors and privilege

- Only root can read `/etc/shadow`. Without it, `locked`, `hasPassword`
  and `emptyPassword` are left out and one error says
  `/etc/shadow: permission denied`; every other field is read.
- An account listed twice gives an error, and the first entry is read, as
  the C library reads it. An entry that is not valid, an account with no
  entry in a readable `/etc/shadow`, and entries that refer to the name
  service (`+` or `-`) give errors.
- Without `/etc/passwd`, the kind reports it and records nothing.

## Limits

- `lastLogin` comes from `lastlog`, which some distributions no longer
  ship (Debian 13, Ubuntu 26.04); there it is absent.
- The comment (GECOS) field, password ageing and `/etc/gshadow` are not
  read.

## Tests

`tests/<case>/` holds the step's tests, run by `go test ./internal/kinds`:
`case.json` names the fake tools, `root/` the files read, and
`expected.json` the objects and errors the step must print. The shadow
file of the `accounts` case holds made-up hashes, and a test checks that
none of them, nor anything that starts like a hash, reaches the output
or any recorded `expected.json`. The lab test is
`test/e2e/accounts_e2e_test.go`.
