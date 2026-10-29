# Target files

A target file declares the servers Lemano discovers: one YAML document per
target, several per file allowed. `lemano discover -f PATH` reads every
`.yaml` and `.yml` file under `PATH`, skipping documents of other groups.
The JSON Schema is [`schemas/target.json`](../../schemas/target.json).

```yaml
apiVersion: lemano.dev/v1alpha1
kind: Target
metadata:
  name: web-07
  labels:
    env: prod
    role: web
spec:
  connector:
    type: ssh
    host: web-07.example.com
    port: 22
    user: lemano
    credential: file:keys/web-07
    privilege: root
    sshConfig: true
    timeouts:
      connect: 10s
      command: 1m
      pass: 10m
  discovery:
    interval: 1h
```

## metadata

| Field | Meaning |
|---|---|
| `name` | Unique across all the target files loaded: lowercase letters, digits, `-` and `.`, starting and ending with a letter or a digit, at most 253 characters. |
| `labels` | Pairs to select targets with (`lemano discover -l env=prod`). A name is letters, digits, `-`, `_` and `.`, starting and ending with a letter or a digit, at most 63 characters; a value is empty or follows the same rule, and values YAML could read as another type (`"1.10"`) are quoted. `os`, `os.version`, `family` and `arch` are set by Lemano from what it discovers and cannot be declared. Names that start with `ansible.lemano.` are written by [`lemano ansible import`](../guides/importing-an-ansible-inventory.md) and only the files it generates may declare them. |

## spec.connector

| Field | Default | Meaning |
|---|---|---|
| `type` | | `ssh`, the only connector. |
| `host` | | A host name, an IP address, or an alias of your ssh configuration. |
| `port` | 22 | The SSH port. |
| `user` | `lemano` | The login: a dedicated, non-root account that escalates with `sudo -n`. |
| `credential` | `agent` | A reference to the key, never the key: `agent`, `file:<path>` (relative to the target file's folder), `env:<NAME>` or `secret://<name>` (a key stored with `lemano secret set`). It is offered before any key your ssh configuration names. |
| `password` | | A reference to the login password, never the password: `env:<NAME>`, `file:<path>` (only its owner may read it; relative to the target file's folder), `secret://<name>`, `ansible://<host>?config=<file>&inventory=<source>` (asked of Ansible at each use, by the `lemano-ansible` program installed beside `lemano`; a relative config or source is relative to the target file's folder). Any other `<scheme>://...` is asked of the program `lemano-<scheme>`: see [credential helpers](credential-helpers.md) or `prompt`. Offered after the keys, only to a host whose key is pinned. Keys are recommended. |
| `sudoPassword` | | A reference to the password sudo asks for: `env:<NAME>`, `file:<path>`, `secret://<name>`, `ansible://<host>?config=<file>&inventory=<source>` or `prompt`. Used only where `sudo -n` is refused, tried once. |
| `privilege` | `root` | `root`: the pass runs as root through `sudo -n`, and falls back to the login user when sudo is refused (what it cannot read then makes the pass partial). `user`: the target is run without sudo on purpose and what needs root is recorded as skipped. |
| `sshConfig` | `true` | Read the settings this file leaves out from your ssh configuration, through `ssh -G`. `false` uses this file's settings only. |
| `proxyJump` | | Jump hosts in OpenSSH's syntax: `[user@]host[:port]`, separated by commas, reached in order. Each one's key is pinned. See [proxyJump](#proxyjump). |
| `proxyCommand` | | A command run on your machine, through your shell, whose standard input and output carry the connection; `%h`, `%n`, `%p`, `%r` and `%%` are replaced. It cannot be combined with a `proxyJump` other than `none`. See [proxyCommand](#proxycommand). |
| `timeouts.connect` | `10s` | To connect and authenticate, for the target and for each jump host. |
| `timeouts.command` | `1m` | For one command. |
| `timeouts.pass` | `10m` | For a whole pass, jump hosts included. |

### proxyJump

`proxyJump` is OpenSSH's `ProxyJump` syntax: one or more hops, separated by
commas and visited in order, each `[user@]host[:port]`; an IPv6 address goes
in square brackets (`ops@[2001:db8::1]:2200`). `ssh://[user@]host[:port]` is
accepted for a hop too. The value `none` turns a jump host off, for a target
that a jump host from your ssh configuration would otherwise be applied to.
An error names the hop that is wrong. Each hop's host key is pinned like the
target's own, and a changed key is refused; `lemano target rekey NAME --jump
HOST:PORT` re-pins one.

### proxyCommand

`proxyCommand` is the command OpenSSH's `ProxyCommand` runs: its standard
input and output are the connection to the target, and `%h`, `%n`, `%p`, `%r`
and `%%` are replaced. It is one line without control characters.

**A `proxyCommand` runs on the machine where `lemano` runs, with the rights of
the user who runs it, through that user's shell.** Reading a target file with
a `proxyCommand` is running its command, and a target imported from an
inventory that sets `-o ProxyCommand=...` carries that command. Read a target
file that you did not write, or that was generated from an inventory you did
not write, before you run `lemano discover` on it. Lemano never puts a command
line in an error message or a log, because a command can carry a secret; keep
passwords out of it all the same, and use a key or the agent.

### Passwords

A password is never written in a target file: the loader refuses a value
that is not a reference, without repeating it. `prompt` asks on the
terminal, without echo, once per target and command; without a terminal
the command fails. The global flags `--password-prompt` and
`--sudo-password-prompt` do the same for every target whose file names
no password. `lemano get target` shows only that a password was used and
the kind of its reference. See [Storing passwords and keys in
Lemano](../guides/secrets.md) and [Security](../security.md).

### Settings from your ssh configuration

With `sshConfig` on (the default) and an OpenSSH client on `PATH`, the
settings this file leaves out come from your ssh configuration when it sets
them: the host name behind an alias (`HostName`), `Port`, `User`, the
identity files, the agent socket, `ProxyJump`, `ProxyCommand` and a shorter
`ConnectTimeout`. A setting this file states always wins; a `proxyCommand`
here wins over any jump host or proxy command of the configuration. Host
keys are always checked against Lemano's own `known_hosts`. The details,
and the global switch `--ssh-config`, are in
[Using your SSH config](../guides/ssh-config.md).

## spec.discovery

| Field | Default | Meaning |
|---|---|---|
| `interval` | `1h` | How often a pass is expected, from `1m` to `8760h`; see [Scheduling](../guides/scheduling.md). |
| `includePaths` | | Files or directories to read beyond the defaults (all of `/etc`, `/usr/local/etc`, the cron spool and each user's `authorized_keys`). |
| `excludePaths` | | Files or directories not to read; `*`, `?` and `[...]` match within one path element. |
| `contentExcludePaths` | | Files or directories read without storing their content: a change still shows, by a keyed hash. |
| `contentLimit` | `1Mi` | The largest file whose content is stored, at most `50M`. |
| `packageCheckInterval` | `24h` | How often the package manager's full check of every package file runs, from `1h` to `8760h`; the other passes check only the package files whose metadata changed. See the File kind's [package files](../../kinds/file/README.md#package-files). |

## Limits

A file is at most 1 MiB and holds at most 1000 documents. Credentials are
references only: a document that holds something shaped like private key
material is refused, without the value being repeated.
