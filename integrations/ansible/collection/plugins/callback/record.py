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
    and never fails the play.
  - Hosts are matched to Lemano targets by the label C(ansible.lemano.host)
    that C(lemano ansible import) writes, else by their inventory name.
    Hosts with no target are named once and not recorded.
version_added: 0.1.0
requirements:
  - lemano and lemano-ansible installed on the controller, side by side
  - a target for each host to record, discovered once with lemano discover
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
      - A folder of target files to read the hosts' targets from.
      - Without it, the copies of the targets the store keeps are used; a
        target whose file names a password or a proxy command needs its
        folder, since the store does not keep them.
    type: path
    env:
      - name: LEMANO_ANSIBLE_TARGETS
    ini:
      - section: callback_lemano
        key: targets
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
    description: How long, in seconds, one call of lemano may take.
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
        self.named = set()
        self.check = False
        self.disabled = False
        self.meta = {}

    # The run.

    def v2_playbook_on_start(self, playbook):
        self.playbook = getattr(playbook, "_file_name", "") or ""
        self.check = bool((context.CLIARGS or {}).get("check"))

    def v2_playbook_on_play_start(self, play):
        self.plays.append(play.get_name())
        if self.check or self.disabled:
            return
        try:
            hosts = self.play_hosts(play)
            new = [h for h in hosts if h not in self.begun and h not in self.named]
            if not new:
                return
            resp = self.call("begin", {"run": self.run(), "hosts": new, "targets": self.option("targets")})
            self.note_response(resp)
            for h in resp.get("hosts") or []:
                if not h.get("error") and h.get("host") not in self.begun:
                    self.begun.append(h["host"])
        except Exception as e:  # never stop the play
            self.warn(e)

    def v2_playbook_on_stats(self, stats):
        if self.check or self.disabled or not self.begun:
            return
        try:
            req = {
                "run": self.run(),
                "hosts": self.collector.host_results(self.begun),
                "targets": self.option("targets"),
                "baseline": bool(self.option("baseline")),
            }
            self.note_response(self.call("end", req))
        except Exception as e:  # never stop the play
            self.warn(e)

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
            self.disabled = True
            raise LemanoError("%s not found: this run is not recorded" % cmd[0])
        except subprocess.TimeoutExpired:
            raise LemanoError("lemano ansible record %s took too long" % phase)
        if proc.returncode != 0:
            msg = proc.stderr.strip().splitlines()
            raise LemanoError("lemano ansible record %s: %s" % (phase, msg[-1] if msg else "exit %d" % proc.returncode))
        return json.loads(proc.stdout or "{}")

    def note_response(self, resp):
        missing = [h for h in resp.get("missing") or [] if h not in self.named]
        if missing:
            self.named.update(missing)
            self._display.warning("lemano: no target for %s: not recorded" % ", ".join(missing))
        for h in resp.get("hosts") or []:
            if h.get("error"):
                self._display.warning("lemano: %s: %s" % (h.get("host"), h["error"]))

    def warn(self, e):
        self._display.warning("lemano: %s" % e)
