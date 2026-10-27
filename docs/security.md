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

## On the servers

Nothing is installed or written on a server. Scripts travel over the SSH
session and only read. The login account is a dedicated one (`lemano` by
default) that escalates with `sudo -n` when allowed.
