# SshAuthorizedKey

A public key that lets someone log in as a local account over SSH: one
key line of a file sshd reads for that account.

## Identity

The account and the key's SHA-256 fingerprint in OpenSSH's form, joined
by `/`: `deploy/SHA256:r/byqu4YBD5EW+52JpDOwCvJnqEYhg0JDbhZ4hezhdA`. The
same key under two accounts is two objects. A key listed more than once
for one account gives one object per line, the later ones with `#2`,
`#3`... after the fingerprint; sshd uses the first.

## What is read

| Field | Meaning |
|---|---|
| `type` | The key type as written on the line (`ssh-ed25519`, `ssh-rsa`, `ecdsa-sha2-nistp256`, `sk-ssh-ed25519@openssh.com`...). |
| `key` | The key's base64 text, as on the line. A public key is not a secret, so it is stored as it is. |
| `bits` | The key size, as `ssh-keygen -l` reports it. |
| `options` | The line's options, in order, as written (`no-pty`, `from="10.0.0.0/8"`); `command="..."` appears as `command` and `environment="NAME=value"` as `environment="NAME"`. Absent when the line has none. |
| `comment` | The comment at the end of the line. Absent when there is none. |
| `command` | The command of a `command="..."` option, unquoted as sshd reads it. Sensitive: stored as its keyed hash (see below). Absent when the line has none. |
| `environment` | The text `NAME=value` of each `environment="..."` option, in the order of the options. Sensitive: stored as keyed hashes (see below). Absent when the line has none. |
| `file` | The file that holds the line. |

For each account in `/etc/passwd`, the files are those sshd uses:
`AuthorizedKeysFile` as `sshd -T -C user=NAME` prints it, so `Match`
blocks for the user or the user's groups apply. The tokens `%%`, `%h`,
`%u` and `%U` are expanded, a relative path is taken from the home
directory, and glob patterns are expanded (OpenSSH 10.0 and later read
them). The fingerprint and size come from `ssh-keygen -l`; the options
and the comment are taken from the line itself.

The content of the files is kept by the `File` kind, encrypted.

The kind has no volatile field.

## Sensitive fields

The command a `command="..."` option forces and the value of an
`environment="NAME=value"` option can hold a credential (a backup script
given a password or a token). `command` and `environment` are sensitive
fields: the engine stores the keyed hash of each (`hmac-sha256:...`, under
the store's key) in place of its text, and the option stays in `options`
as `command` or `environment="NAME"`, so the other options stay readable.
The same text gives the same hash in one store, and a changed text
changes the object. The text is kept too, encrypted under the store's
keys and named by that hash (`fields.kept` in `kind.yaml`), for a
declaration that may show it; the file's content is also kept encrypted.

## What a declaration says

The key is declared whole: `user`, `key` (its type and its base64 text, as
`ssh-ed25519 AAAA...`), `comment` and `options` in the order of the line.
A forced command and an environment setting are written back into their
options (`command="..."`, `environment="NAME=value"`) unless their text
looks like it holds a secret, by the rule of a file's content; the option
is then left out and the declaration says why. A record read before the key
was recorded has no key to write, and says so.

## What is left out

- Keys that `AuthorizedKeysCommand` returns are not read: the command is
  not run. When it is set, the keys found in files may not be the whole
  set. The fact `ssh.effective` shows that the setting is in use; the
  kind reports no error for it, since such an error would come back on
  every pass and make each one partial.
- `Match` blocks that depend on the client's address or host name are not
  evaluated and count as not matching.
- Certificate authorities trusted through `TrustedUserCAKeys` and the
  principals files are configuration of sshd, not key lines; they are
  read as files.

## Errors and privilege

- `sshd -T` reads the host keys, so the kind needs root. Without it, the
  whole kind is reported as `permission denied`.
- A line that holds no key, and a key `ssh-keygen` refuses, give an error
  naming the file and line.
- Without `sshd` or `ssh-keygen`, the kind reports the missing tool and
  records nothing.

## Tests

`tests/<case>/` holds the step's tests, run by `go test ./internal/kinds`:
`case.json` names the fake tools (`sshd`, `ssh-keygen`, `id`), `root/` the
files read, and `expected.json` the objects and errors the step must
print. The fake `ssh-keygen` prints the same lines for every file, so the
key lines of each test file sit on line numbers of their own. The lab
test is `test/e2e/accounts_e2e_test.go`.
