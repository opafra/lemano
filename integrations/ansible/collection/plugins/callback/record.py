# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: GPL-3.0-or-later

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
  - Runs in check mode are not recorded.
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

import getpass
import json
import os
import subprocess
import uuid

from ansible import context
from ansible.plugins.callback import CallbackBase

# The arguments that name what a task manages. Only these are kept: other
# argument values can hold secrets and never leave the plugin.
KEPT_ARGS = ("path", "dest", "file", "sysctl_file", "name")


def kept_args(args):
    """Return the arguments of KEPT_ARGS whose values are text or a list of
    text, as text (a list joined with commas)."""
    out = {}
    if not isinstance(args, dict):
        return out
    for key in KEPT_ARGS:
        value = args.get(key)
        if isinstance(value, str) and value:
            out[key] = value
        elif isinstance(value, (list, tuple)) and value and all(isinstance(v, str) for v in value):
            out[key] = ",".join(value)
    return out


class TaskCollector:
    """Collects, per host, the result of each task: its name, its module,
    the arguments that name what it manages and how it ended. It knows
    nothing of what the results are for."""

    def __init__(self):
        self.hosts = {}
        self.failed = set()
        self.unreachable = set()

    def add(self, host, task, args, status):
        """Add one result. status is ok, changed, failed or skipped."""
        self.hosts.setdefault(host, []).append({
            "name": task.get_name() if hasattr(task, "get_name") else str(task),
            "action": getattr(task, "action", "") or "",
            "args": kept_args(args),
            "changed": status == "changed",
            "failed": status == "failed",
            "skipped": status == "skipped",
        })

    def add_result(self, result, status):
        """Add an Ansible task result. A delegated task counts for the host
        it ran on."""
        res = getattr(result, "_result", {}) or {}
        if status == "ok" and res.get("changed"):
            status = "changed"
        self.add(result_host(result), result._task, getattr(result._task, "args", {}), status)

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


def result_host(result):
    """Return the name of the host a result belongs to: the delegated host
    when the task was delegated."""
    res = getattr(result, "_result", {}) or {}
    delegated = res.get("_ansible_delegated_vars") or {}
    name = delegated.get("ansible_delegated_host")
    if name:
        return name
    return result._host.get_name()


def git_state(path):
    """Return the commit of the repository that holds path and whether its
    tree is clean, as text, or empty strings outside a repository."""
    folder = os.path.dirname(os.path.abspath(path)) if path else os.getcwd()
    try:
        commit = subprocess.run(["git", "-C", folder, "rev-parse", "HEAD"], capture_output=True,
                                text=True, timeout=10, check=True).stdout.strip()
        status = subprocess.run(["git", "-C", folder, "status", "--porcelain"], capture_output=True,
                                text=True, timeout=10, check=True).stdout
    except (OSError, subprocess.SubprocessError):
        return "", ""
    return commit, "true" if status.strip() == "" else "false"


class LemanoError(Exception):
    """Lemano could not record."""


def recorded_text(h):
    """Say in a few words what the pass after the run recorded on a host:
    "web1 (generation 12: 2 added, 3 changed; baseline moved)"."""
    if h.get("generation") is not None:
        parts = ["%d %s" % (h[k], k) for k in ("added", "removed", "changed") if h.get(k)]
        what = "generation %d: %s" % (h["generation"], ", ".join(parts) or "changes")
    elif h.get("nothingChanged"):
        what = "nothing changed"
    else:
        what = "read in part (%s)" % (h.get("result") or "partial")
    if h.get("created"):
        what += "; new target"
    if h.get("baseline"):
        what += "; baseline moved"
    return "%s (%s)" % (h.get("host"), what)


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
        self.created = set()
        self.store_note = ""
        self.check = False
        # Not named "disabled": Ansible stops calling a callback whose
        # disabled attribute is set, and the end-of-run line must still be
        # printed.
        self.stopped = False
        self.failure = ""
        self.meta = {}

    # The run.

    def v2_playbook_on_start(self, playbook):
        self.playbook = getattr(playbook, "_file_name", "") or ""
        self.check = bool((context.CLIARGS or {}).get("check"))

    def v2_playbook_on_play_start(self, play):
        self.plays.append(play.get_name())
        if self.check or self.stopped:
            return
        try:
            hosts = self.play_hosts(play)
            new = [h for h in hosts if h not in self.begun and h not in self.not_recorded]
            if not new:
                return
            req = dict(self.source(), run=self.run(), hosts=new)
            for h in self.call("begin", req).get("hosts") or []:
                if h.get("recorded"):
                    if h.get("created"):
                        self.created.add(h["host"])
                    if h["host"] not in self.begun:
                        self.begun.append(h["host"])
                else:
                    self.skip(h)
        except Exception as e:  # never stop the play
            self.fail(e)

    def v2_playbook_on_stats(self, stats):
        if self.check:
            return
        recorded = []
        unchecked = []
        try:
            if self.begun and not self.stopped:
                req = dict(self.source(), run=self.run(), hosts=self.collector.host_results(self.begun),
                           baseline=bool(self.option("baseline")))
                for h in self.call("end", req).get("hosts") or []:
                    if h.get("recorded"):
                        recorded.append(recorded_text(dict(h, created=h.get("created") or h["host"] in self.created)))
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

    # The tasks.

    def v2_runner_on_ok(self, result):
        if "results" in (result._result or {}):
            return  # a loop: its items were collected one by one
        self.collector.add_result(result, "ok")

    def v2_runner_item_on_ok(self, result):
        self.collector.add_result(result, "ok")

    def v2_runner_on_failed(self, result, ignore_errors=False):
        if not ignore_errors:
            self.collector.failed.add(result_host(result))
        if "results" in (result._result or {}):
            return
        self.collector.add_result(result, "failed")

    def v2_runner_item_on_failed(self, result):
        self.collector.add_result(result, "failed")

    def v2_runner_on_skipped(self, result):
        if "results" in (result._result or {}):
            return
        self.collector.add_result(result, "skipped")

    def v2_runner_on_unreachable(self, result):
        self.collector.unreachable.add(result_host(result))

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

    def call(self, phase, request):
        """Run lemano ansible record PHASE with request on its standard
        input and return its answer."""
        cmd = [self.option("lemano") or "lemano", "ansible", "record", phase]
        try:
            proc = subprocess.run(cmd, input=json.dumps(request), capture_output=True, text=True,
                                  timeout=int(self.option("timeout") or 900), check=False)
        except FileNotFoundError:
            self.stopped = True
            raise LemanoError("%s not found: install lemano and lemano-ansible side by side, "
                              "or set the lemano option" % cmd[0])
        except subprocess.TimeoutExpired:
            raise LemanoError("lemano ansible record %s took longer than the timeout option" % phase)
        if proc.returncode != 0:
            msg = proc.stderr.strip().splitlines()
            self.stopped = True
            raise LemanoError(msg[-1].removeprefix("error: ") if msg else "lemano exited %d" % proc.returncode)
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
            self._display.display("lemano: recorded %s" % ", ".join(recorded))
        missed = [not_recorded_text(h, r) for h, r in self.not_recorded.items()]
        if self.failure:
            missed.append(self.failure)
        if missed:
            self._display.display("lemano: not recorded: %s" % ", ".join(missed))
