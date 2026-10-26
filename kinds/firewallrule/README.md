# FirewallRule

A firewall rule, and the default policy of a chain, as the host holds
them. Three views are read; each object says which one it comes from
(`backend`).

| View | What is read | When |
|---|---|---|
| `nftables` | Every rule and base chain of the kernel's ruleset, from `nft -j list ruleset`. Rules written by `iptables-nft`, by Docker, by ufw and by firewalld are in it. | `nft` is installed and the login is root |
| `ufw` | The defaults (`/etc/default/ufw`) and the rules ufw keeps (`/etc/ufw/user.rules`, `user6.rules`), in the order ufw numbers them, with whether ufw is enabled and whether its rules are loaded. | ufw is enabled (`ENABLED=yes` in `/etc/ufw/ufw.conf`) or its rules are loaded |
| `firewalld` | Each zone's target, services, ports, protocols, source ports, forward ports, ICMP blocks, masquerade and rich rules, from `firewall-cmd --list-all-zones`. | firewalld is running |

ufw's files are read directly because the `ufw` command takes a lock
file on every call, and the pass writes nothing on a host. Whether ufw is
active is decided as ufw decides it, by whether its `ufw-user-input` chain
exists in the kernel, but read from the live ruleset the other views
already hold: nftables' (`ufw-user-input` or `ufw6-user-input`), or the
iptables-legacy tables when ufw runs on them. A ufw enabled in its
configuration whose rules are not loaded has its rules listed with
`active: false`, so it is never taken for a firewall that filters. Zones'
interfaces and sources are not rules and are not recorded.

## Identity

In this order:

1. **The comment**, when the rule has one made of printable ASCII
   (`ssh`).
2. **The tuple** `direction/protocol/port/source`, when the rule maps
   onto it (`in/tcp/22/`, `in/tcp/5432/10.0.0.0/8`, `out/udp/53/`). A rule
   maps onto it when it sits in an input or output base chain (for
   firewalld and ufw: is an inbound or outbound rule), matches one
   destination port or one range of ports of TCP or UDP and, on input, one
   source address, and ends in `accept`, `drop` or `reject`.
3. **Where it lives and a hash of its normalised expression**
   (`inet/filter/forward/47a905839f68`: family, table, chain and the first
   12 characters of the SHA-256 of the expression; `ufw/rules/...` and
   `firewalld/<zone>/...` for the front ends). The handle, the counters and
   the position are not part of the hash.

A second rule that would get an identity already taken gets `#2`, then
`#3`, in the order they are read: `in/tcp/80/#2`. A nftables handle is
never an identity: it is assigned when the ruleset is loaded.

A **base chain with a default policy** is an object of its own
(`entry: policy`), identified by the chain with a trailing slash
(`inet/filter/input/`), which no rule's identity can be. So is each of ufw's
three defaults (`ufw/incoming/`) and each firewalld zone's target
(`firewalld/public/`). An empty chain whose policy is `drop` is therefore
still recorded.

## Status fields

| Field | Meaning |
|---|---|
| `backend`, `entry` | The view, and `rule` or `policy`. |
| `position` | The rule's place in its chain (nftables) or in ufw's numbering, from 1. Counted: moving a rule changes what the firewall does. |
| `family`, `table`, `chain`, `zone` | Where the rule lives. For ufw, `family` is `ip` or `ip6`. |
| `hook`, `chainType`, `priority`, `policy` | A base chain, and its default policy (`accept`, `drop`, `reject`); for a firewalld zone, its target (`default`, `accept`, `drop`, `reject`). |
| `expression` | The rule in a normalised form. For nftables: the matches as nft writes them (`ip saddr 10.0.0.0/8 tcp dport 5432`), then the statements; a statement with arguments is written `name(key=value,...)` with the keys in alphabetical order, so that the text does not depend on nft's version. For ufw: the tuple ufw stores. For firewalld: the zone's entry. |
| `action` | `accept`, `drop`, `reject`, `jump`, `goto`, `return`, a NAT statement; `limit` for a ufw limit rule. |
| `comment` | The rule's comment, with control characters replaced by spaces. |
| `direction`, `protocol`, `port`, `source`, `destination` | Set when the rule maps onto the tuple, and for ufw rules. |
| `active`, `enabled` | ufw only: whether its rules are loaded in the kernel now (absent when no view of the live ruleset could be read), and whether it is enabled in `/etc/ufw/ufw.conf`, so that it loads them at boot. Both count. |

Volatile, never stored in object records: `handle`, `packets`, `bytes`.

## What is not recorded

- **Rules of iptables-legacy.** They are not in nftables' ruleset. When
  the kernel lists legacy tables (`/proc/net/ip_tables_names`), the kind
  reads them with `iptables-legacy-save` and, if they hold a rule, a chain
  of their own or a drop policy, reports `iptables-legacy rules are present
  and are not read`. Nothing is loaded to look: a host without legacy tables
  is not asked.
- **What nft cannot decode.** A rule written through `iptables-nft` with an
  extension (`-m conntrack`, `-m comment`, a DNAT target) shows the
  extension by name only, and nft does not report the text of its comment.
  Two such rules that differ only inside an extension have the same
  expression and get `#2`. The ufw view has the comments.
- **Sets, maps and named counters** of nftables are not objects.

## Conditions

`NoDefaultDropPolicy` holds on the default policy of an incoming filter
chain that accepts (an nftables `input` chain, ufw's incoming direction).
A condition sees only the status of one object, not the rules after it.
firewalld's chains accept by policy and end in a rule that rejects what
nothing allowed, so the condition does not look at the chains of
firewalld's own table (`firewalld`) until a chain's last rule is visible
to it.

## Errors and privilege

- Without `nft` the kind reports `nft: command not found`; ufw and
  firewalld are still read.
- Without root, nftables, iptables-legacy and firewalld each report
  `permission denied`, and so does ufw when its files cannot be read.
- `nft` or `firewall-cmd` failing, running out of time, or printing what is
  not a ruleset gives a fixed error: the tool's own message is never
  relayed.
- firewalld installed but stopped is not an error: `firewall-cmd` exits
  with 252 and nothing is read.

## Limits

- Rules belong to a network namespace: in a container, the kind sees the
  container's own rules, and a change that cuts the connection cannot be
  tried there (`needsVM: true`).
- A firewall that heals itself can lock its owner out: the kind's
  defaults are `heal: false` and `delete: false`.

## Tests

`tests/<case>/` holds the step's tests, run by `go test ./internal/kinds`:
recorded `nft -j list ruleset` output (nft 1.0.9, from a ruleset with every
shape above, and from Docker's DNS rules written by `iptables-nft`), ufw's
files (loaded in nftables, loaded in iptables-legacy, enabled but not
loaded, and on a host without `nft`), firewalld's zones, a host with
iptables-legacy rules, a login
without root, a missing tool, a tool that fails and one that prints junk.
