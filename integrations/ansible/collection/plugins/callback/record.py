# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: GPL-3.0-or-later
# GNU General Public License v3.0+ (see COPYING or https://www.gnu.org/licenses/gpl-3.0.txt)

# This file is self-contained: it works from the lemano.lemano collection
# and copied alone into a callback_plugins/ folder.

from __future__ import annotations

DOCUMENTATION = r"""
name: record
type: notification
short_description: Record each playbook run in Lemano's history
description:
  - Before the first task of each play, Lemano reads the play's hosts; after
    the playbook, it reads them again. The generation written after the run
    names the run, and each change it holds is attributed to the run and,
    when a task named the file, package, service, sysctl setting, user or
    group, to that task.
  - A successful run moves the baseline of each host it touched without a
    failure, so later changes show as drift since the run.
  - Runs in check mode are not recorded. In check mode the plugin compares
    instead. Before the first task of each play, Lemano reads the play's
    hosts; after the recap, it prints, per host, the objects the tasks
    manage that are in sync, drifted or missing, the objects on the host
    that no task manages (forgotten), the tasks it cannot compare, and the
    coverage. A task with C(check_mode=false) runs for real in check mode;
    the plugin cannot stop it, and warns about it. C(lemano ansible check)
    refuses such tasks before anything runs.
  - The plugin only runs the lemano command, C(lemano ansible record), with
    a JSON request on its standard input. A failure of Lemano is a warning
    and never fails the play. At the end of the run, one or two lines say
    which hosts were recorded and which were not, and why.
  - Lemano reaches each host with the connection settings of the run's own
    inventory, read again with ansible-inventory, so passwords and proxy
    commands work as they do for Ansible. A host with no Lemano target gets
    one, named as C(lemano ansible import) names it. Its host key is checked
    against the user's own known_hosts files, else pinned on first sight; a
    key that differs from the pinned one is always refused.
version_added: 0.1.0
requirements:
  - lemano and lemano-ansible installed on the controller, side by side
  - a Lemano store (C(lemano init))
options:
  lemano:
    description: The lemano command to run, a path or a name found on PATH.
    type: str
    default: lemano
    env:
      - name: LEMANO_ANSIBLE_LEMANO
    ini:
      - section: callback_lemano
        key: lemano
  targets:
    description:
      - A folder of target files to read the hosts' targets from, instead
        of the run's inventory.
    type: path
    env:
      - name: LEMANO_ANSIBLE_TARGETS
    ini:
      - section: callback_lemano
        key: targets
  create_targets:
    description:
      - Give a host that has no Lemano target one, made from the inventory.
    type: bool
    default: true
    env:
      - name: LEMANO_ANSIBLE_CREATE_TARGETS
    ini:
      - section: callback_lemano
        key: create_targets
  baseline:
    description:
      - Move the baseline of each host the run touched without a failure to
        the generation read after the run.
    type: bool
    default: true
    env:
      - name: LEMANO_ANSIBLE_BASELINE
    ini:
      - section: callback_lemano
        key: baseline
  refresh:
    description:
      - In check mode, read the hosts before comparing them. Without it,
        they are compared with what Lemano read last.
    type: bool
    default: true
    env:
      - name: LEMANO_ANSIBLE_REFRESH
    ini:
      - section: callback_lemano
        key: refresh
  timeout:
    description:
      - How long, in seconds, one call of lemano may take. A host that
        another lemano command is reading or changing is waited for up to
        half of it, then reported as busy.
    type: int
    default: 900
    env:
      - name: LEMANO_ANSIBLE_TIMEOUT
    ini:
      - section: callback_lemano
        key: timeout
"""

import base64
import binascii
import getpass
import hashlib
import hmac
import json
import os
import subprocess
import uuid

from ansible import context
from ansible.plugins.callback import CallbackBase

# The arguments that name what a task manages. Only these are kept: other
# argument values can hold secrets and never leave the plugin.
KEPT_ARGS = ("path", "dest", "file", "sysctl_file", "name")


# The arguments a check also keeps: they say what state a task wants and
# where, and hold no secret. A public key's own value is never kept, only
# its fingerprint.
CHECK_ARGS = ("state", "user", "cron_file", "comment",
              # The rule a firewall task manages: ufw's tuple, firewalld's
              # zone and entry.
              "rule", "direction", "proto", "port", "to_port", "from_ip", "src", "to_ip",
              "delete", "route", "default", "policy", "zone", "service", "source", "rich_rule",
              # What a file task writes, but not its content: where it
              # comes from on the controller, and its owner and mode.
              "src", "owner", "group", "mode",
              # What a service or account task sets.
              "enabled", "masked", "shell", "home", "groups",
              # A swap line of fstab, named by its src instead of a path.
              "fstype")

# What ansible-core 2.22 and later put in place of a secret in a task's result.
MASK_PLACEHOLDER = "$REDACTED$"

# The arguments of a lineinfile or blockinfile task that say which lines it
# manages: kept for the files whose content Lemano shows only.
LINE_EDIT_ARGS = ("line", "regexp", "block", "marker", "marker_begin", "marker_end")

# The environment variable naming a file that lists, as JSON, the files
# whose content Lemano shows in a diff: the content a template task would
# write to one of them is kept for lemano ansible codify. Other content
# never leaves the plugin.
CONTENT_PATHS_ENV = "LEMANO_ANSIBLE_CONTENT_PATHS"

# The environment variable naming the file lemano ansible check reads the
# results from.
RESULTS_ENV = "LEMANO_ANSIBLE_CHECK_RESULTS"

# The environment variable naming the file that holds, in hex, the key of
# the keyed hashes of inline content: the file is private to the user, and
# the key is never in the environment itself.
CONTENT_KEY_ENV = "LEMANO_ANSIBLE_CONTENT_KEY"


def key_fingerprints(key):
    """Return the SHA-256 fingerprints of the public keys in key, in the
    form ssh-keygen prints them, joined with commas."""
    out = []
    if not isinstance(key, str):
        return ""
    for line in key.splitlines():
        fields = line.split()
        for i, f in enumerate(fields[:-1]):
            if f.startswith(("ssh-", "ecdsa-", "sk-")):
                try:
                    blob = base64.b64decode(fields[i + 1], validate=True)
                except (binascii.Error, ValueError):
                    break
                digest = base64.b64encode(hashlib.sha256(blob).digest()).decode().rstrip("=")
                out.append("SHA256:" + digest)
                break
    return ",".join(out)


def kept_args(args, check=False):
    """Return the arguments of KEPT_ARGS (and, with check, of CHECK_ARGS)
    whose values are text or a list of text, as text (a list joined with
    commas); with check, the fingerprints of a key argument."""
    out = {}
    if not isinstance(args, dict):
        return out
    keys = KEPT_ARGS + (CHECK_ARGS if check else ())
    if check and args.get("key"):
        fp = key_fingerprints(args.get("key"))
        if fp:
            out["fingerprint"] = fp
    for key in keys:
        value = args.get(key)
        if isinstance(value, str) and value:
            out[key] = value
        elif isinstance(value, (list, tuple)) and value and all(isinstance(v, str) for v in value):
            out[key] = ",".join(value)
        elif isinstance(value, int) and not isinstance(value, bool) and key in ("port", "to_port"):
            out[key] = str(value)
        elif isinstance(value, int) and not isinstance(value, bool) and key == "mode":
            # YAML reads 0644 as a number: the file modules take it as
            # the octal mode it was written as.
            out[key] = "0%o" % value
        elif isinstance(value, bool) and key in ("delete", "route", "enabled", "masked"):
            out[key] = "true" if value else "false"
    return out


def arg_origins(args, keys):
    """Return where Ansible says each value of keys came from, as
    "path:line", when it says it (ansible-core 2.19 and later). It is a
    hint: Lemano reads the file at that line before it trusts it."""
    out = {}
    try:
        from ansible._internal._datatag._tags import Origin
    except Exception:  # older Ansible: no provenance
        return out
    for key in keys:
        try:
            tag = Origin.get_tag(args.get(key))
        except Exception:
            continue
        if tag is not None and getattr(tag, "path", None) and getattr(tag, "line_num", None):
            out[key] = "%s:%d" % (tag.path, tag.line_num)
    return out


def content_paths():
    """Return the files whose content a template task's diff may keep."""
    name = os.environ.get(CONTENT_PATHS_ENV, "")
    if not name:
        return set()
    try:
        with open(name, encoding="utf-8") as f:
            return set(p for p in json.load(f) if isinstance(p, str))
    except (OSError, ValueError, TypeError):
        return set()


def content_key():
    """Return the key of the keyed hashes of inline content, from the file
    the environment names, or None when there is none."""
    name = os.environ.get(CONTENT_KEY_ENV, "")
    if not name:
        return None
    try:
        with open(name, encoding="ascii") as f:
            key = bytes.fromhex(f.read().strip())
    except (OSError, ValueError):
        return None
    return key or None


def line_edit_args(action, args, allowed):
    """Return the arguments that say which lines a lineinfile or blockinfile
    task manages (the line, its pattern, the block and its markers), when
    the file is one of allowed. They can hold secrets, so, like the content
    a template writes, they are kept only for a file whose content Lemano
    shows."""
    if action.rsplit(".", 1)[-1] not in ("lineinfile", "blockinfile") or not isinstance(args, dict):
        return {}
    dest = args.get("path") or args.get("dest") or args.get("name")
    if not isinstance(dest, str) or dest not in allowed:
        return {}
    return {k: args[k] for k in LINE_EDIT_ARGS if isinstance(args.get(k), str) and args[k]}


def rendered_after(task, args, res, allowed):
    """Return what a template task would write, from its check-mode diff,
    when its destination is one of allowed."""
    action = getattr(task, "action", "") or ""
    if action.rsplit(".", 1)[-1] != "template" or not isinstance(args, dict):
        return None
    dest = args.get("dest")
    if not isinstance(dest, str) or dest not in allowed:
        return None
    diff = res.get("diff")
    if isinstance(diff, list):
        diff = diff[0] if diff else None
    if isinstance(diff, dict) and isinstance(diff.get("after"), str):
        # ansible-core 2.22 and later replace the values of secrets in a
        # result by a placeholder: the content is then not what the task
        # writes, so it is not given and the comparison lists the file.
        if MASK_PLACEHOLDER in diff["after"]:
            return None
        return diff["after"]
    return None


class TaskCollector:
    """Collects, per host, the result of each task: its name, its module,
    the arguments that name what it manages and how it ended. It knows
    nothing of what the results are for."""

    def __init__(self, check=False):
        self.hosts = {}
        self.failed = set()
        self.unreachable = set()
        self.check = check
        self.content_paths = content_paths() if check else set()
        self.content_key = content_key() if check else None

    def add(self, host, task, args, status, skip_reason="", res=None):
        """Add one result. status is ok, changed, failed or skipped."""
        entry = {
            "name": task.get_name() if hasattr(task, "get_name") else str(task),
            "action": getattr(task, "action", "") or "",
            "args": kept_args(args, self.check),
            "changed": status == "changed",
            "failed": status == "failed",
            "skipped": status == "skipped",
        }
        if self.check:
            entry.update(task_place(task))
            # A kernel setting's value: kept for the sysctl module alone,
            # since other modules' value arguments can hold secrets.
            value = args.get("value") if isinstance(args, dict) else None
            if entry["action"].rsplit(".", 1)[-1] == "sysctl" and isinstance(value, (str, int)) \
                    and not isinstance(value, bool):
                entry["args"]["value"] = str(value)
            entry["args"].update(line_edit_args(entry["action"], args, self.content_paths))
            # The role is a field of its own: the name drops the
            # "role : " that Ansible puts before it.
            prefix = entry.get("role", "") + " : "
            if entry.get("role") and entry["name"].startswith(prefix):
                entry["name"] = entry["name"][len(prefix):]
            if runs_for_real(task):
                entry["runsForReal"] = True
            # diff: false and no_log hide the task's content in Ansible's
            # own output: the comparison hides it too.
            if getattr(task, "diff", None) is False or truthy(getattr(task, "no_log", False)):
                entry["noDiff"] = True
            if skip_reason:
                entry["skipReason"] = skip_reason
            origins = arg_origins(args, list(entry["args"])) if isinstance(args, dict) else {}
            if origins:
                entry["origins"] = origins
            after = rendered_after(task, args, res or {}, self.content_paths)
            if after is not None:
                entry["after"] = after
            # What a copy of inline content writes, as a keyed hash only: the
            # content can hold a secret, so it is never sent, nor a plain
            # hash of it. Lemano needs to tell whether the file on the
            # server holds it, with the same key. Without a key, nothing.
            inline = args.get("content") if isinstance(args, dict) else None
            if self.content_key and entry["action"].rsplit(".", 1)[-1] == "copy" and isinstance(inline, str):
                entry["contentHmac"] = hmac.new(self.content_key, inline.encode("utf-8"), hashlib.sha256).hexdigest()
        self.hosts.setdefault(host, []).append(entry)

    def add_result(self, result, status):
        """Add an Ansible task result. A delegated task counts for the host
        it ran on."""
        res = getattr(result, "_result", {}) or {}
        if status == "ok" and res.get("changed"):
            status = "changed"
        reason = ""
        if status == "skipped":
            reason = res.get("skip_reason") or res.get("msg") or ""
            reason = reason if isinstance(reason, str) else ""
        self.add(result_host(result), result._task, getattr(result._task, "args", {}), status, reason, res)

    def host_results(self, hosts):
        """Return the request entries of hosts, with their tasks."""
        out = []
        for host in hosts:
            out.append({
                "host": host,
                "failed": host in self.failed,
                "unreachable": host in self.unreachable,
                "tasks": self.hosts.get(host, []),
            })
        return out


def is_loop(result):
    """Report whether a result is the summary of a loop, whose items were
    collected one by one. A module's own result can hold a "results" key
    too (the package modules list their messages there), so the task
    says it, not the result."""
    task = getattr(result, "_task", None)
    return bool(getattr(task, "loop", None) or getattr(task, "loop_with", None))


def task_place(task):
    """Return the role and the place (file:line) of a task, as far as
    Ansible knows them."""
    out = {}
    role = getattr(task, "_role", None)
    if role is not None and hasattr(role, "get_name"):
        out["role"] = role.get_name()
    if hasattr(task, "get_path"):
        path = task.get_path()
        if path:
            out["path"] = path
    return out


def result_host(result):
    """Return the name of the host a result belongs to: the delegated host
    when the task was delegated."""
    res = getattr(result, "_result", {}) or {}
    delegated = res.get("_ansible_delegated_vars") or {}
    name = delegated.get("ansible_delegated_host")
    if name:
        return name
    return result._host.get_name()


def runs_for_real(task):
    """Return whether a task may run for real in check mode: check_mode
    false, or a template that may give false."""
    v = getattr(task, "check_mode", None)
    if v is False:
        return True
    if isinstance(v, str):
        s = v.strip().lower()
        return "{{" in s or "{%" in s or s in ("false", "no", "off", "0", "n")
    return False


def truthy(value):
    """Return whether a task keyword is on. A value still templated is
    taken as on: the play may have stopped on it."""
    if isinstance(value, str):
        v = value.strip().lower()
        return "{{" in v or v in ("true", "yes", "on", "1", "y")
    return bool(value)


def settle_failures(collector, stats, hosts, stopped):
    """Take the failed and unreachable hosts from the recap, which counts
    a delegated task against the play's host, and add the hosts a fatal
    error stopped. A failure a rescue block handled is no failure of the
    play: the recap's count of failures says so."""
    counts = {}
    for host in set(hosts) | collector.failed | collector.unreachable:
        try:
            counts[host] = stats.summarize(host)
        except Exception:  # never stop the play
            pass
    for host, s in counts.items():
        if s.get("failures"):
            collector.failed.add(host)
        elif host in collector.failed and host not in stopped:
            collector.failed.discard(host)
        if s.get("unreachable"):
            collector.unreachable.add(host)
    collector.failed.update(stopped - collector.unreachable)


def git_state(path):
    """Return the commit of the repository that holds path and whether its
    tree is clean, as text, or empty strings outside a repository or
    without git. When the tree's state cannot be read in time, the commit
    is kept and the clean flag left out."""
    folder = os.path.dirname(os.path.abspath(path)) if path else os.getcwd()
    try:
        commit = subprocess.run(["git", "-C", folder, "rev-parse", "HEAD"], capture_output=True,
                                text=True, timeout=GIT_TIMEOUT, check=True).stdout.strip()
    except (OSError, subprocess.SubprocessError):
        return "", ""
    try:
        status = subprocess.run(["git", "-C", folder, "status", "--porcelain"], capture_output=True,
                                text=True, timeout=GIT_TIMEOUT, check=True).stdout
    except (OSError, subprocess.SubprocessError):
        return commit, ""
    return commit, "true" if status.strip() == "" else "false"


# The time each git command may take, in seconds.
GIT_TIMEOUT = 5


# What a native check-mode run says once after its comparison, when it
# lists forgotten objects: it compared with this run's playbooks only.
HINT = ("lemano: to see what no playbook manages, run lemano ansible check with all your playbooks "
        "(or your site playbook)")


def run_selection(args):
    """Return how a run selected only some of its tasks: "start" for
    --start-at-task, "tags" for --tags or --skip-tags, else ""."""
    if args.get("start_at_task"):
        return "start"
    tags = [t for t in (args.get("tags") or ()) if t != "all"]
    if tags or args.get("skip_tags"):
        return "tags"
    return ""


def check_lines(text):
    """Return the lines of a comparison, each marked as lemano's."""
    return ["lemano: " + line for line in text.rstrip("\n").split("\n") if line.strip()]


class LemanoError(Exception):
    """Lemano could not record."""


def change_count(h):
    """Return how many objects a pass found added, removed or changed."""
    return h.get("changes") or sum(h.get(k) or 0 for k in ("added", "removed", "changed"))


def plural(n, word):
    return "%d %s" % (n, word if n == 1 else word + "s")


def outcome_text(outcome, baseline=False):
    """Say how Ansible ended on a host when it did not end well, and, when
    the run was to move the baseline, that it stayed: "run failed, baseline
    not moved". An ok or unknown outcome says nothing."""
    what = {"failed": "run failed", "unreachable": "host unreachable during the run"}.get(outcome)
    if not what:
        return ""
    return what + (", baseline not moved" if baseline else "")


def recorded_text(h, before=0, baseline=False):
    """Say in a few words what the pass after the run recorded on a host,
    and what the pass before it found: "web1 (generation 12: 3 changes,
    1 not matched to a task; 1 change found before the run; baseline
    moved)". Only counts, never a path or a value. "Not matched to a task"
    says that no changed task names the change: a task's side effects and
    the objects of kinds a task cannot be matched to are not named either,
    so it is not a fault by itself."""
    if h.get("generation") is not None:
        n = change_count(h)
        what = "generation %d: %s" % (h["generation"], plural(n, "change") if n else "changes")
        if h.get("unmatched"):
            what += ", %d not matched to a task" % h["unmatched"]
        elif h.get("notAttributed"):
            what += ", not attributed to the run"
        if h.get("notAttributedKinds"):
            what += ", %s not attributed to the run (not read whole before it)" % ", ".join(h["notAttributedKinds"])
    elif h.get("nothingChanged"):
        what = "nothing changed"
    else:
        what = "read in part (%s)" % (h.get("result") or "partial")
    if before:
        what += "; %s found before the run" % plural(before, "change")
    if h.get("created"):
        what += "; new target"
    if h.get("baseline"):
        what += "; baseline moved"
    if h.get("outcome") in ("failed", "unreachable"):
        what += "; " + outcome_text(h["outcome"], baseline)
    return "%s (%s)" % (h.get("host"), what)


# The most hosts whose text is written out in full on the line; with more,
# the line is a summary.
MAX_LISTED = 4


def recorded_line(hosts):
    """Return what follows "lemano: recorded ": each host's text, or for
    many hosts one summary that names only the hosts with changes no task
    names. hosts is a list of (text, result, before) tuples."""
    if len(hosts) <= MAX_LISTED:
        return ", ".join(text for text, _result, _before in hosts)
    parts = ["%d hosts: %s" % (len(hosts), plural(sum(change_count(h) for _text, h, _before in hosts), "change"))]
    unmatched = sum(h.get("unmatched") or 0 for _text, h, _before in hosts)
    if unmatched:
        parts.append("%d not matched to a task" % unmatched)
    before = sum(count for _text, _result, count in hosts)
    if before:
        parts.append("%s found before the run" % plural(before, "change"))
    line = ", ".join(parts)
    named = [h["host"] for _text, h, _before in hosts if h.get("unmatched")]
    if named:
        more = " and %d more" % (len(named) - 3) if len(named) > 3 else ""
        line += " (not matched: %s%s)" % (", ".join(named[:3]), more)
    return line


def pinned_text(pinned):
    """Say which host keys were pinned on first sight, with their
    fingerprints: "web1 SHA256:abc, web2 SHA256:def"."""
    return ", ".join("%s %s" % (host, fp) for host, fp in pinned.items())


def short_cause(msg):
    """Return the first words of an error: what went wrong, without the
    details and the fix the warning carries."""
    return msg.split(": ", 1)[0].split(" (", 1)[0]


def not_recorded_text(host, reason):
    return "%s (%s)" % (host, reason)


class CallbackModule(CallbackBase):
    CALLBACK_VERSION = 2.0
    CALLBACK_TYPE = "notification"
    CALLBACK_NAME = "lemano.lemano.record"
    CALLBACK_NEEDS_ENABLED = True

    def __init__(self, display=None, options=None):
        super().__init__(display=display, options=options)
        self.collector = TaskCollector()
        self.run_id = str(uuid.uuid4())
        self.playbook = ""
        self.plays = []
        self.begun = []
        self.not_recorded = {}
        self.pinned = {}
        self.created = set()
        self.store_note = ""
        self.check = False
        # Not named "disabled": Ansible stops calling a callback whose
        # disabled attribute is set, and the end-of-run line must still be
        # printed.
        self.stopped = False
        self.failure = ""
        self.meta = {}
        # Check mode: the hosts read before the run, and the tasks that
        # run for real, by place.
        self.read = []
        self.real_tasks = {}
        self.playbooks = []
        # The changes the pass before the run found, by host: drift, which
        # is never attributed to the run.
        self.before = {}
        # The hosts of the play running now, and the hosts a fatal error
        # (any_errors_fatal, run_once, max_fail_percentage) stopped
        # without a failure of their own.
        self.play_now = []
        self.stopped_hosts = set()

    # The run.

    def v2_playbook_on_start(self, playbook):
        self.playbook = getattr(playbook, "_file_name", "") or ""
        if self.playbook and self.playbook not in self.playbooks:
            self.playbooks.append(self.playbook)
        self.check = bool((context.CLIARGS or {}).get("check"))
        self.collector.check = self.check
        if self.check:
            self.collector.content_paths = content_paths()
            self.collector.content_key = content_key()

    def v2_playbook_on_play_start(self, play):
        self.plays.append(play.get_name())
        try:
            self.play_now = self.play_hosts(play)
        except Exception:  # never stop the play
            self.play_now = []
        if self.check:
            self.check_play_start(play)
            return
        if self.stopped:
            return
        try:
            hosts = self.play_hosts(play)
            new = [h for h in hosts if h not in self.begun and h not in self.not_recorded]
            if not new:
                return
            req = dict(self.source(), run=self.run(), hosts=new)
            for h in self.call("begin", req).get("hosts") or []:
                self.note_pinned(h)
                if h.get("recorded"):
                    self.before[h["host"]] = change_count(h)
                    if h.get("created"):
                        self.created.add(h["host"])
                    if h["host"] not in self.begun:
                        self.begun.append(h["host"])
                else:
                    self.skip(h)
        except Exception as e:  # never stop the play
            self.fail(e)

    def v2_playbook_on_stats(self, stats):
        settle_failures(self.collector, stats, self.begun + list(self.collector.hosts), getattr(self, "stopped_hosts", set()))
        if self.check:
            self.check_end()
            return
        recorded = []
        unchecked = []
        try:
            if self.begun and not self.stopped:
                req = dict(self.source(), run=self.run(), hosts=self.collector.host_results(self.begun),
                           baseline=bool(self.option("baseline")))
                for h in self.call("end", req).get("hosts") or []:
                    if h.get("recorded"):
                        h = dict(h, created=h.get("created") or h["host"] in self.created)
                        before = self.before.get(h["host"], 0)
                        recorded.append((recorded_text(h, before, bool(self.option("baseline"))), h, before))
                        if h.get("fullCheckNeeded"):
                            unchecked.append(h)
                        for note in ([h["reason"]] if h.get("reason") else []) + (h.get("notes") or []):
                            self._display.warning("lemano: %s: %s" % (h["host"], note))
                    else:
                        self.skip(h)
        except Exception as e:  # never stop the play
            self.fail(e)
        # A host the run reached that had no pass before it: added during
        # the run, after its play started.
        for host in self.collector.hosts:
            if host not in self.begun and host not in self.not_recorded and not self.failure:
                self.skip({"host": host, "reason": "no pass before the run (added during the run)"})
        self.report(recorded)
        if unchecked:
            self.start_full_check(unchecked)

    def full_check_command(self, hosts):
        """Return the command that runs the first full package check of
        hosts: through the run's inventory, or the targets folder the
        options name."""
        lemano = self.option("lemano") or "lemano"
        folder = self.option("targets")
        if folder:
            return [lemano, "discover", "-f", folder, "--full-package-check"] + [h.get("target") or h["host"] for h in hosts]
        cmd = [lemano, "ansible", "discover"]
        for i in self.source()["inventories"]:
            cmd += ["-i", i]
        return cmd + [h["host"] for h in hosts] + ["--full-package-check"]

    def start_full_check(self, hosts):
        """Start the first full package check of hosts that never had one,
        detached from Ansible: in a session of its own, with no terminal
        and its output dropped, so the playbook returns at once. Its result
        is in lemano history and lemano summary when it ends; a pass that
        finds it still running waits for the target's lock."""
        names = ", ".join(h["host"] for h in hosts)
        try:
            subprocess.Popen(self.full_check_command(hosts), stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                             stderr=subprocess.DEVNULL, start_new_session=True, close_fds=True)
        except OSError as e:
            self._display.warning("lemano: the first full package check of %s did not start: %s; "
                                  "run lemano discover to run it" % (names, e))
            return
        self._display.display("lemano: first full package check of %s running in the background "
                              "(about a minute); see lemano summary" % names)

    # Check mode.

    def wrapped(self):
        """Return the file lemano ansible check reads the results from,
        when it started this run."""
        return os.environ.get(RESULTS_ENV, "")

    def check_play_start(self, play):
        """Read the play's hosts before their first task, so they are
        compared with what they hold now."""
        if self.wrapped() or self.stopped or self.option("refresh") is False:
            return
        try:
            hosts = [h for h in self.play_hosts(play) if h not in self.begun]
            if not hosts:
                return
            self.begun.extend(hosts)
            req = dict(self.source(), hosts=[{"host": h} for h in hosts])
            resp = self.call("begin", req, command="check-results")
            self.read.extend(resp.get("hosts") or [])
            for h in resp.get("hosts") or []:
                self.note_pinned(h)
            # The key of the keyed hashes of inline content and the files
            # whose content a diff shows, kept in memory.
            try:
                self.collector.content_key = bytes.fromhex(resp.get("contentKey") or "") or None
            except ValueError:
                self.collector.content_key = None
            paths = resp.get("contentPaths")
            if isinstance(paths, list):
                self.collector.content_paths = set(self.collector.content_paths) | set(p for p in paths if isinstance(p, str))
        except Exception as e:  # never stop the play
            self.fail(e)

    def v2_playbook_on_task_start(self, task, is_conditional):
        if not self.check or not runs_for_real(task):
            return
        place = task.get_path() if hasattr(task, "get_path") else ""
        if place in self.real_tasks:
            return
        self.real_tasks[place] = task.get_name()
        self._display.warning("lemano: task %r (%s) runs for real in check mode (check_mode: false); "
                              "its objects are not tracked" % (task.get_name(), place or task.action))

    def check_request(self):
        """Return what lemano compares: each host's results, the hosts
        read before the run and the plugin's warnings."""
        hosts = list(self.collector.hosts)
        for h in self.begun:
            if h not in hosts:
                hosts.append(h)
        warnings = ["task %r (%s) ran for real in check mode (check_mode: false)" % (name, place)
                    for place, name in self.real_tasks.items()]
        return dict(self.source(), hosts=self.collector.host_results(hosts), read=self.read,
                    refresh=bool(self.read), warnings=warnings, playbooks=self.playbooks,
                    selection=run_selection(context.CLIARGS or {}))

    def check_end(self):
        """Hand the results to lemano: to the file lemano ansible check
        names, else to lemano ansible check-results end, whose comparison
        is printed after the recap."""
        req = self.check_request()
        out = self.wrapped()
        if out:
            try:
                with open(out, "w", encoding="utf-8") as f:
                    json.dump(req, f)
            except OSError as e:
                self._display.warning("lemano: the results of the check were not written: %s" % e)
            return
        if self.failure:
            self._display.display("lemano: not compared: %s" % self.failure)
            return
        # The key goes back to lemano on this pipe only: never in the file
        # of results above, the environment or a command line.
        if self.collector.content_key:
            req["contentKey"] = self.collector.content_key.hex()
        try:
            text = self.call("end", req, command="check-results", raw=True)
        except Exception as e:  # never stop the play
            self._display.warning("lemano: the check was not compared: %s" % e)
            return
        if self.store_note:
            self._display.display(self.store_note)
        lines = check_lines(text)
        for line in lines:
            self._display.display(line)
        if any(line.startswith("lemano:   forgotten ") for line in lines):
            self._display.display(HINT)

    # The tasks.

    def v2_runner_on_ok(self, result):
        if is_loop(result):
            return  # a loop: its items were collected one by one
        self.collector.add_result(result, "ok")

    def v2_runner_item_on_ok(self, result):
        self.collector.add_result(result, "ok")

    def v2_runner_on_failed(self, result, ignore_errors=False):
        if not ignore_errors:
            # Ansible counts a delegated task's failure against the host
            # the play runs for.
            self.collector.failed.add(result._host.get_name())
            self.collector.failed.add(result_host(result))
            self.note_fatal(result)
        if is_loop(result):
            return
        self.collector.add_result(result, "failed")

    def v2_runner_item_on_failed(self, result):
        self.collector.add_result(result, "failed")

    def v2_runner_item_on_skipped(self, result):
        if self.check:
            self.collector.add_result(result, "skipped")

    def v2_runner_on_skipped(self, result):
        if is_loop(result):
            return
        self.collector.add_result(result, "skipped")

    def v2_runner_on_unreachable(self, result):
        self.collector.unreachable.add(result_host(result))
        self.note_fatal(result)

    def v2_playbook_on_no_hosts_remaining(self):
        # Every host left in the play was failed, some by the failure of
        # another: none of them ran the rest of the play.
        self.stopped_hosts.update(getattr(self, "play_now", []))

    def note_fatal(self, result):
        """Mark every host of the play as stopped when the failed task
        ends the play for all of them."""
        task = getattr(result, "_task", None)
        try:
            fatal = truthy(getattr(task, "any_errors_fatal", False)) or truthy(getattr(task, "run_once", False))
        except Exception:  # never stop the play
            fatal = False
        if fatal:
            self.stopped_hosts.update(getattr(self, "play_now", []))

    # Helpers.

    def option(self, name):
        try:
            return self.get_option(name)
        except KeyError:
            return None

    def play_hosts(self, play):
        """Return the names of the play's hosts, after --limit."""
        inventory = play.get_variable_manager()._inventory
        return [h.get_name() for h in inventory.get_hosts(play.hosts)]

    def source(self):
        """Return where lemano finds the hosts' connection settings: the
        run's inventory sources, absolute when they are paths, or the
        targets folder the options name."""
        inventories = []
        for i in (context.CLIARGS or {}).get("inventory") or ():
            path = os.path.expanduser(i)
            inventories.append(os.path.abspath(path) if os.path.exists(path) else i)
        create = self.option("create_targets")
        return {
            "inventories": inventories,
            "cwd": os.getcwd(),
            "targets": self.option("targets") or "",
            "createTargets": True if create is None else bool(create),
            "lockWait": int(self.option("timeout") or 900) // 2,
        }

    def run(self):
        if not self.meta:
            commit, clean = git_state(self.playbook)
            self.meta = {"playbook": self.playbook, "user": getpass.getuser()}
            if commit:
                self.meta["commit"], self.meta["clean"] = commit, clean
        meta = dict(self.meta)
        meta["plays"] = ", ".join(self.plays)[:512]
        return {"id": self.run_id, "title": os.path.basename(self.playbook), "meta": meta}

    def call(self, phase, request, command="record", raw=False):
        """Run lemano ansible COMMAND PHASE with request on its standard
        input and return its answer: parsed as JSON, or, with raw, as
        text."""
        cmd = [self.option("lemano") or "lemano", "ansible", command, phase]
        try:
            proc = subprocess.run(cmd, input=json.dumps(request), capture_output=True, text=True,
                                  timeout=int(self.option("timeout") or 900), check=False)
        except FileNotFoundError:
            self.stopped = True
            raise LemanoError("%s not found: install lemano and lemano-ansible side by side, "
                              "or set the lemano option" % cmd[0])
        except subprocess.TimeoutExpired:
            raise LemanoError("lemano ansible %s %s took longer than the timeout option" % (command, phase))
        if proc.returncode != 0:
            msg = proc.stderr.strip().splitlines()
            self.stopped = True
            raise LemanoError(msg[-1].removeprefix("error: ") if msg else "lemano exited %d" % proc.returncode)
        if raw:
            return proc.stdout
        resp = json.loads(proc.stdout or "{}")
        self.note_store(resp)
        return resp

    def skip(self, h):
        """Note a host that is not recorded, and warn about it once, with
        what to do about it."""
        host = h.get("host")
        if host in self.not_recorded:
            return
        reason = h.get("reason") or "not recorded"
        self.not_recorded[host] = h.get("cause") or reason
        msg = "lemano: %s not recorded: %s" % (host, reason)
        if h.get("fix"):
            msg += "; %s" % h["fix"]
        self._display.warning(msg)

    def note_pinned(self, h):
        """Say once that a host's key was pinned on first sight: a playbook
        run cannot stop to ask, so the fingerprint is shown to check."""
        fp = h.get("pinnedKey")
        host = h.get("host")
        if not fp or host in self.pinned:
            return
        self.pinned[host] = fp
        self._display.warning("lemano: %s: pinned its host key %s on first sight (it was in neither your known_hosts "
                              "files nor Lemano's pins); check it against the host's real key" % (host, fp))

    def fail(self, e):
        """Note that nothing more can be recorded: the warning carries the
        whole message, the end line its first words."""
        if not self.failure:
            self.failure = short_cause(str(e))
            self._display.warning("lemano: this run is not recorded: %s" % e)

    def note_store(self, resp):
        """Say once that a store was created, and where its key is."""
        made = resp.get("storeCreated") or {}
        if made and not self.store_note:
            self.store_note = ("lemano: created your Lemano store (%s) and its key (%s). Back up the key: "
                               "without it this history cannot be read." % (made.get("store"), made.get("key")))

    def report(self, recorded):
        """Print what was recorded, and what was not, in one or two lines."""
        if self.store_note:
            self._display.display(self.store_note)
        if recorded:
            self._display.display("lemano: recorded %s" % recorded_line(recorded))
        if self.pinned:
            self._display.display("lemano: pinned host keys on first sight: %s" % pinned_text(self.pinned))
        missed = [not_recorded_text(h, r) for h, r in self.not_recorded.items()]
        if self.failure:
            missed.append(self.failure)
        if missed:
            self._display.display("lemano: not recorded: %s" % ", ".join(missed))
