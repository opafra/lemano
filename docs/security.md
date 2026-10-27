# Security

Lemano holds SSH access to servers and a history of what is on them. This
page says what it trusts, what it keeps and what it refuses.

## Host keys

- Every host key is pinned in Lemano's own `known_hosts` file
  (`$XDG_CONFIG_HOME/lemano/known_hosts`, in OpenSSH's format), for a
  target and for every jump host on the way to it, each under its own
  `host:port`.
- An unknown key is refused unless you pass `--accept-new-host-key`. A
  changed key is always refused, and is replaced only by
  `lemano target rekey`, given the exact new fingerprint (with `--jump` for
  a jump host).
- Your ssh configuration cannot weaken this. Lemano only asks the ssh client
  to print its settings, and never reads `StrictHostKeyChecking`,
  `UserKnownHostsFile`, `GlobalKnownHostsFile`, `HostKeyAlias`,
  `UpdateHostKeys` or `VerifyHostKeyDNS`: a setting meant for your
  interactive ssh sessions must not turn off the checks of an unattended
  tool, and an alias must not make one host's key stand for another's.
  A changed `HostName` that leads to a host with another key is refused
  like any changed key.

## Commands Lemano runs on your machine

Lemano runs two kinds of local command, both from configuration you
control:

- **`ssh -G`**, to read your ssh configuration (see
  [Using your SSH config](guides/ssh-config.md)). It runs with your
  environment, standard input from `/dev/null`, no terminal and a 10-second
  limit. A `Match exec` block in your configuration runs its command then,
  as it would for `ssh` itself.
- **A proxy command**, from your ssh configuration or from a target file's
  `spec.connector.proxyCommand`. It runs through your shell with your
  rights. A target file with a `proxyCommand` runs that command on the
  machine of whoever runs `lemano discover` with it, as an inventory does
  under other tools: review target files from others as you would review a
  script.

Lemano runs no other local command. Turn reading the ssh configuration off
with `--ssh-config none` (or `LEMANO_SSH_CONFIG=none`), or per target with
`spec.connector.sshConfig: false`; neither `ssh -G` nor a proxy command
from your configuration runs then.

A proxy command is never logged, shown or written to the store: Lemano
records only that a target is reached through one. Its errors carry its
exit status and the start of its standard error, with control characters
escaped, and never the command line. Values put into it (`%h`, `%n`, `%p`,
`%r`) are refused when they hold characters a shell would interpret.

## Credentials

- Target files hold references to keys (`agent`, `file:`, `env:`,
  `secret://`), never keys.
- Keys are read into memory when a connection opens and are never stored.
  Key files that others can read are refused.
- A key with a passphrase is used only through your SSH agent: Lemano never
  prompts.
- What Lemano keeps about a connection, shown by `lemano get target`, is the
  host, port, user, jump hosts, the paths of identity files and the agent
  socket: no key, no passphrase, no proxy command.

## Passwords

Keys are recommended: a key never leaves your machine, while a password
is sent to the server, which can then use it elsewhere if it is
compromised. For servers that only take a password, a target file may
name one, and the password sudo asks for, by reference
(`spec.connector.password`, `spec.connector.sudoPassword`: `env:`,
`file:`, `secret://`, `ansible://` or `prompt`):

- A target file never holds a password; the loader refuses one.
- A password file that others can read is refused, as a key is.
- The login password is offered after the keys, and only to a server
  whose host key is pinned: an unknown key is refused before anything is
  sent, and a changed key always.
- The sudo password is used only where `sudo -n` is refused. It is written
  to sudo's standard input, never to a command line or the remote
  environment, and only once sudo's own prompt has appeared. A refused
  password is not tried again: a wrong guess is not repeated against the
  account's lockout limit.
- Passwords are held in memory only while needed, then overwritten. They
  never reach the store, a log, an error, the JSON output or a fixture;
  Lemano records only that a password was used and the kind of its
  reference.
- `prompt` reads from the controlling terminal with echo off; without a
  terminal the command fails rather than read a password from a pipe.

### Asking Ansible for a password

A password reference `ansible://<host>?config=<file>&inventory=<source>` has
Lemano run `ansible` (the `debug` action, which runs on your machine and
connects to no host) to print the password variables of that one host: both
the login and the sudo password of a target in one run, before the
connection starts. Ansible reads the configuration file the reference names
(passed as `ANSIBLE_CONFIG`, and run from that file's folder) and your vault
settings, and decrypts or renders the values. When a host sets several
password variables, Lemano uses the one Ansible uses. The value is printed encoded in base64 on one
line, which Lemano decodes into memory that it overwrites after use. Nothing
Ansible printed is kept or shown: an error says what is wrong in its own
words (no vault password, a wrong one, a missing variable, Ansible not
installed), with the host and the variable names, never a value.

Ansible has settings that copy what it evaluates somewhere: a log file
(`log_path`), and callbacks that write results to a file, a database or a
web service, or notify someone. They apply to any command that evaluates a
password, including this one, so Lemano starts Ansible, for this and for
the import, so that none of them sees the value:

- `ANSIBLE_LOG_PATH=/dev/null`: no log file, also for `ansible-inventory`,
  which prints every variable as written;
- `ANSIBLE_LOAD_CALLBACK_PLUGINS=false`: an ad-hoc command loads callbacks
  other than its screen output only when `bin_ansible_callbacks` is set, and
  that is turned off;
- and, in case a version loads them anyway, `ANSIBLE_CALLBACKS_ENABLED` and
  its older name `ANSIBLE_CALLBACK_WHITELIST` list only the screen output's
  own name, and `ANSIBLE_CALLBACK_PLUGINS` names no folder, so neither a
  callback that needs enabling nor one that does not can be found.

The end-to-end tests check this with a real Ansible whose `ansible.cfg` names
a log file and two callbacks that copy every result into files, after
checking that a plain run of Ansible does write them.

Naming a configuration file and an inventory in a target file makes Lemano
run Ansible with them on your machine, and they can run code: a vault
password script, a dynamic inventory, a lookup. Read a target file that
holds such a reference as you read a script, as you do one with a
`proxyCommand`.

The reference names a host, a configuration file and the inventory sources,
never a value. A host
name with a character that Ansible reads as part of a host pattern (`:`, `,`,
`*`, `[`, `!` and the like) cannot be referenced, so that a password is never
asked for through a pattern that reaches other hosts. The inventory is
yours: Ansible runs the lookups and filters it contains, as any use of it
does.

### What sudo runs

A pass runs its scripts as `sudo -n sh -s`, the script on standard input.
With a sudo password, the login shell first runs `sudo -S -p <prompt> -v`,
which reads the password and records the authentication, then the same
`sudo -n sh -s`. So one sudoers rule covers both:

```
# /etc/sudoers.d/lemano
# Without a password:
lemano ALL=(root) NOPASSWD: /bin/sh -s
# Or, with the sudo password:
lemano ALL=(root) /bin/sh -s
```

With a password, sudo must keep the authentication for the next command
(its default; `timestamp_timeout` must not be 0). That authentication
does not outlive the run: the same command removes it with `sudo -K` when
it ends, whether the script succeeded, failed or was interrupted. Lemano
never runs any other command through sudo.

## The secret store

`lemano secret set` keeps passwords and private keys in the store, for
target files to name as `secret://<name>`:

- Each value is encrypted with AES-256-GCM under a fresh data key, itself
  encrypted with the store's wrapping key, as the store's other contents
  are. The secret's name is authenticated with the value, so a value
  copied into another secret's row fails to decrypt.
- Nothing derived from a value is stored: no hash, no length. Secrets are
  in no generation, record, history, verification or hash chain.
- The store's keys are sealed by its key file (or passphrase). Whoever has
  the store and its key file can read the secrets; the store alone is not
  enough. **Losing the key file loses the secrets**, along with the rest of
  the store: back it up as you back up the store.
- Values are read from the terminal or standard input, never from the
  command line, held in memory only while needed, then overwritten.

## On the servers

Nothing is installed or written on a server. Scripts travel over the SSH
session and only read. The login account is a dedicated one (`lemano` by
default) that escalates with `sudo -n` when allowed.
