# lemano ansible record

```text
lemano ansible record begin    (a JSON request on standard input)
lemano ansible record end      (a JSON request on standard input)
```

The two commands the `lemano.lemano.record` callback plugin runs around a
playbook. They are plumbing: not shown in the help, and not meant to be
run by hand. The [guide](../guides/recording-ansible-runs.md) explains
how to record runs; this page describes what the plugin and
`lemano-ansible` exchange, for those who write another plugin or debug
this one.

Each command reads one JSON request on standard input (at most 16 MiB),
takes one discovery pass on the target of each host, and prints one JSON
answer on standard output. Messages go to standard error. The exit code
is 0 when the request could be run, even when a host failed (its entry
says why); 2 for a malformed request; 1 when the store cannot be opened.
Nothing secret is in a request or an answer: no argument of a task is
sent except those that name what it manages.

## Which target is a host's

A host's target is the target whose label `ansible.lemano.host` (written
by [`lemano ansible import`](ansible-import.md)) holds the host's
inventory name, else the target named as the host. A host with no target
is listed in `missing` and not read.

By default the targets are the copies the store keeps from their last
`lemano discover`, so the plugin needs no path. Those copies do not hold
password references or a proxy command: a target whose file names one
needs `targets`, the folder of its target files. In both cases a target's
host key must be pinned already: run `lemano discover` once for each
host before recording.

## begin

```json
{
  "run": {
    "id": "6f1c2d4e-...",
    "title": "site.yml",
    "meta": {"playbook": "site.yml", "plays": "Web servers", "user": "alice",
             "commit": "a1b2c3d...", "clean": "true"}
  },
  "hosts": ["web1", "web2", "db1"],
  "targets": ""
}
```

Takes the pass before the run on the hosts' targets. It is an ordinary
discovery pass: a change it finds since the previous generation is drift
from before the run, attributed as any other change, never to the run.

## end

```json
{
  "run": {"id": "6f1c2d4e-...", "title": "site.yml", "meta": {"...": "..."}},
  "hosts": [
    {
      "host": "web1",
      "failed": false,
      "unreachable": false,
      "tasks": [
        {"name": "Deploy nginx config", "action": "ansible.builtin.template",
         "args": {"dest": "/etc/nginx/nginx.conf"}, "changed": true},
        {"name": "Install nginx", "action": "ansible.builtin.apt",
         "args": {"name": "nginx"}},
        {"name": "Reload", "action": "ansible.builtin.command", "skipped": true}
      ]
    }
  ],
  "targets": "",
  "baseline": true
}
```

Takes the pass after the run on each host's target. The generation it
writes has trigger `run` and records the run: the tool (`ansible`), its
ID, title and meta. When the latest pass of the target before it is the
run's own pass before, every change it finds is attributed to the run,
and a change to an object a changed task names carries the task's name:

| Task argument | Names |
|---|---|
| `path`, `dest`, `file`, `sysctl_file` (an absolute path) | the object with that path, and every object under it |
| `name` of `apt`, `dnf`, `dnf5`, `yum`, `package` | `Package/NAME` (a list of names: each) |
| `name` of `service`, `systemd`, `systemd_service` | `Service/NAME` and `Service/NAME.service` |
| `name` of `sysctl` | `Sysctl/NAME` |
| `name` of `user`, `group` | `User/NAME`, `Group/NAME` |

Modules are matched by their short name in `ansible.builtin`,
`ansible.legacy`, `ansible.posix` and `community.general`; the path
arguments of any module count. When the pass before the run failed or was
not taken, the changes are attributed as any others: the period then
holds more than the run.

With `baseline`, the baseline of each host moves to the generation read
after the run when the host ran at least one task that was not skipped,
no task failed on it, it was reachable, and the pass after the run read
it whole.

## The answer

```json
{
  "hosts": [
    {"host": "web1", "target": "web1", "result": "changed", "generation": 12, "baseline": true},
    {"host": "web2", "target": "web2", "result": "unreachable", "error": "..."}
  ],
  "missing": ["db1"]
}
```

`result` is the pass's result, as `lemano discover` gives it;
`generation` the generation it wrote, if any.
