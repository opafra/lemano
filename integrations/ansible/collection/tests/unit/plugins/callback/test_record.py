# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: GPL-3.0-or-later

"""Unit tests of the record callback's pure parts, with the standard
library's unittest: python3 tests/unit/plugins/callback/test_record.py (or make
test-collection at the repository root)."""

from __future__ import annotations

import hashlib
import hmac
import importlib.util
import json
import os
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
PLUGIN = os.path.join(HERE, "..", "..", "..", "..", "plugins", "callback", "record.py")

spec = importlib.util.spec_from_file_location("lemano_record", PLUGIN)
record = importlib.util.module_from_spec(spec)
spec.loader.exec_module(record)


class FakeTask:
    def __init__(self, name, action, args):
        self.name, self.action, self.args = name, action, args

    def get_name(self):
        return self.name


class FakeHost:
    def __init__(self, name):
        self.name = name

    def get_name(self):
        return self.name


class FakeResult:
    def __init__(self, host, task, result):
        self._host, self._task, self._result = FakeHost(host), task, result


class KeptArgsTest(unittest.TestCase):
    def test_keeps_only_naming_arguments(self):
        got = record.kept_args({"dest": "/etc/app.conf", "content": "password=hunter2", "mode": "0644",
                                "name": ["nginx", "curl"], "src": "app.conf.j2"})
        self.assertEqual(got, {"dest": "/etc/app.conf", "name": "nginx,curl"})
        self.assertNotIn("hunter2", json.dumps(got))

    def test_check_keeps_the_rule_of_a_firewall_task(self):
        got = record.kept_args({"rule": "allow", "to_port": 22, "proto": "tcp", "from_ip": "10.0.0.0/8",
                                "zone": "public", "rich_rule": "rule service name=ssh accept", "enabled": True}, check=True)
        self.assertEqual(got, {"rule": "allow", "to_port": "22", "proto": "tcp", "from_ip": "10.0.0.0/8",
                               "zone": "public", "rich_rule": "rule service name=ssh accept", "enabled": "true"})

    def test_check_keeps_whether_a_ufw_task_deletes(self):
        got = record.kept_args({"rule": "deny", "to_port": "23", "delete": True}, check=True)
        self.assertEqual(got, {"rule": "deny", "to_port": "23", "delete": "true"})
        self.assertNotIn("delete", record.kept_args({"delete": True}))

    def test_check_keeps_ufw_profiles_routes_and_policies(self):
        got = record.kept_args({"rule": "allow", "name": "OpenSSH", "route": True}, check=True)
        self.assertEqual(got, {"rule": "allow", "name": "OpenSSH", "route": "true"})
        got = record.kept_args({"default": "deny", "direction": "incoming"}, check=True)
        self.assertEqual(got, {"default": "deny", "direction": "incoming"})

    def test_ignores_what_is_not_text(self):
        self.assertEqual(record.kept_args({"path": 3, "name": [1, 2]}), {})
        self.assertEqual(record.kept_args(None), {})


class CollectorTest(unittest.TestCase):
    def test_collects_status_per_host(self):
        c = record.TaskCollector()
        t = FakeTask("Deploy config", "ansible.builtin.copy", {"dest": "/etc/app.conf", "content": "x"})
        c.add_result(FakeResult("web1", t, {"changed": True}), "ok")
        c.add_result(FakeResult("web2", t, {"changed": False}), "ok")
        c.failed.add("web2")
        got = c.host_results(["web1", "web2", "web3"])
        self.assertEqual(got[0]["tasks"], [{"name": "Deploy config", "action": "ansible.builtin.copy",
                                            "args": {"dest": "/etc/app.conf"}, "changed": True,
                                            "failed": False, "skipped": False}])
        self.assertFalse(got[1]["tasks"][0]["changed"])
        self.assertTrue(got[1]["failed"])
        self.assertEqual(got[2]["tasks"], [])

    def test_a_module_result_with_results_is_not_a_loop(self):
        # The package modules return their messages in "results", without
        # a loop: such a task must be collected; a loop's summary must not.
        cb = record.CallbackModule.__new__(record.CallbackModule)
        cb.collector = record.TaskCollector(check=True)
        pkg = CheckTask("Install", "ansible.builtin.package", {"name": ["cronie", "sudo"]})
        cb.v2_runner_on_ok(FakeResult("web1", pkg, {"changed": False, "results": []}))
        looped = CheckTask("Install each", "ansible.builtin.package", {"name": "{{ item }}"})
        looped.loop = ["cronie"]
        cb.v2_runner_on_ok(FakeResult("web1", looped, {"changed": False, "results": [{"item": "cronie"}]}))
        tasks = cb.collector.hosts["web1"]
        self.assertEqual([t["name"] for t in tasks], ["Install"])
        self.assertEqual(tasks[0]["args"]["name"], "cronie,sudo")

    def test_delegated_task_counts_for_the_host_it_ran_on(self):
        c = record.TaskCollector()
        t = FakeTask("Add to balancer", "ansible.builtin.lineinfile", {"path": "/etc/lb.conf"})
        res = {"changed": True, "_ansible_delegated_vars": {"ansible_delegated_host": "lb1"}}
        c.add_result(FakeResult("web1", t, res), "ok")
        self.assertIn("lb1", c.hosts)
        self.assertNotIn("web1", c.hosts)


class FakeDisplay:
    def __init__(self):
        self.lines, self.warnings = [], []

    def display(self, msg, *args, **kwargs):
        self.lines.append(msg)

    def warning(self, msg, *args, **kwargs):
        self.warnings.append(msg)


class ReportTest(unittest.TestCase):
    def test_recorded_text(self):
        self.assertEqual(record.recorded_text({"host": "web1", "generation": 12, "added": 2, "changed": 3, "changes": 5,
                                               "baseline": True}),
                         "web1 (generation 12: 5 changes; baseline moved)")
        self.assertEqual(record.recorded_text({"host": "web2", "nothingChanged": True, "baseline": True}),
                         "web2 (nothing changed; baseline moved)")

    def test_recorded_text_says_how_the_run_ended(self):
        h = {"host": "web1", "generation": 3, "changes": 1}
        self.assertEqual(record.recorded_text(dict(h, outcome="failed"), 0, True),
                         "web1 (generation 3: 1 change; run failed, baseline not moved)")
        self.assertEqual(record.recorded_text(dict(h, outcome="failed"), 0, False),
                         "web1 (generation 3: 1 change; run failed)")
        self.assertEqual(record.recorded_text(dict(h, outcome="unreachable"), 0, True),
                         "web1 (generation 3: 1 change; host unreachable during the run, baseline not moved)")
        # An ok run, or one whose outcome is not known, says nothing more.
        self.assertEqual(record.recorded_text(dict(h, outcome="ok", baseline=True), 0, True),
                         "web1 (generation 3: 1 change; baseline moved)")
        self.assertEqual(record.recorded_text(h, 0, True), "web1 (generation 3: 1 change)")

    def test_recorded_text_says_what_no_task_names(self):
        h = {"host": "web1", "generation": 12, "changes": 3, "unmatched": 1, "baseline": True}
        self.assertEqual(record.recorded_text(h, 1),
                         "web1 (generation 12: 3 changes, 1 not matched to a task; 1 change found before the run; "
                         "baseline moved)")
        # One change, all named by a task: nothing to say about it.
        self.assertEqual(record.recorded_text({"host": "web1", "generation": 4, "changes": 1}),
                         "web1 (generation 4: 1 change)")
        # No pass just before the run: the changes cannot be attributed to it.
        self.assertEqual(record.recorded_text({"host": "web1", "generation": 4, "changes": 2, "notAttributed": True}),
                         "web1 (generation 4: 2 changes, not attributed to the run)")

    def test_recorded_text_names_the_kinds_left_out_of_the_run(self):
        h = {"host": "web1", "generation": 4, "changes": 2, "notAttributedKinds": ["Sysctl"]}
        self.assertEqual(record.recorded_text(h),
                         "web1 (generation 4: 2 changes, Sysctl not attributed to the run (not read whole before it))")

    def test_a_run_that_changed_nothing_and_found_nothing_keeps_the_short_form(self):
        self.assertEqual(record.recorded_text({"host": "web2", "nothingChanged": True}, 0), "web2 (nothing changed)")
        self.assertEqual(record.recorded_text({"host": "web2", "nothingChanged": True}, 2),
                         "web2 (nothing changed; 2 changes found before the run)")

    def test_the_line_is_a_counts_only_summary_for_many_hosts(self):
        def host(n, **extra):
            h = dict({"host": "web%d" % n, "generation": n, "changes": 2}, **extra)
            return record.recorded_text(h, 0), h, 0
        few = [host(1), host(2, unmatched=1)]
        self.assertEqual(record.recorded_line(few),
                         "web1 (generation 1: 2 changes), web2 (generation 2: 2 changes, 1 not matched to a task)")
        many = [host(n, unmatched=1) for n in range(1, 8)]
        self.assertEqual(record.recorded_line(many),
                         "7 hosts: 14 changes, 7 not matched to a task (not matched: web1, web2, web3 and 4 more)")
        calm = [host(n) for n in range(1, 8)]
        self.assertEqual(record.recorded_line(calm), "7 hosts: 14 changes")

    def test_a_key_pinned_on_first_sight_is_shown(self):
        cb = record.CallbackModule.__new__(record.CallbackModule)
        cb._display = FakeDisplay()
        cb.not_recorded, cb.failure, cb.store_note, cb.pinned = {}, "", "", {}
        cb.note_pinned({"host": "web1", "recorded": True})
        self.assertEqual(cb._display.warnings, [])
        cb.note_pinned({"host": "web1", "recorded": True, "pinnedKey": "SHA256:abc"})
        cb.note_pinned({"host": "web1", "recorded": True, "pinnedKey": "SHA256:abc"})
        cb.note_pinned({"host": "web2", "recorded": True, "pinnedKey": "SHA256:def"})
        self.assertEqual(len(cb._display.warnings), 2)
        self.assertIn("web1: pinned its host key SHA256:abc on first sight", cb._display.warnings[0])
        cb.report([("web1 (nothing changed)", {"nothingChanged": True}, 0), ("web2 (nothing changed)", {"nothingChanged": True}, 0)])
        self.assertEqual(cb._display.lines, [
            "lemano: recorded web1 (nothing changed), web2 (nothing changed)",
            "lemano: pinned host keys on first sight: web1 SHA256:abc, web2 SHA256:def",
        ])

    def test_report_names_each_host_once(self):
        cb = record.CallbackModule.__new__(record.CallbackModule)
        cb._display = FakeDisplay()
        cb.not_recorded, cb.failure, cb.store_note, cb.pinned = {}, "", "", {}
        cb.note_store({"storeCreated": {"store": "/d/lemano.db", "key": "/c/key"}})
        cb.skip({"host": "db1", "reason": "not an SSH host: ansible_connection is local", "cause": "not an SSH host"})
        cb.skip({"host": "db1", "reason": "again"})
        cb.skip({"host": "app3", "reason": "host key changed: pinned SHA256:a, presented SHA256:b",
                 "cause": "host key changed", "fix": "run lemano target rekey app3"})
        cb.report([("web1 (nothing changed)", {"nothingChanged": True}, 0)])
        self.assertEqual(cb._display.lines, [
            "lemano: created your Lemano store (/d/lemano.db) and its key (/c/key). Back up the key: "
            "without it this history cannot be read.",
            "lemano: recorded web1 (nothing changed)",
            "lemano: not recorded: db1 (not an SSH host), app3 (host key changed)",
        ])
        self.assertEqual(len(cb._display.warnings), 2)
        self.assertIn("presented SHA256:b; run lemano target rekey app3", cb._display.warnings[1])

    def test_first_full_check_starts_detached(self):
        cb = record.CallbackModule.__new__(record.CallbackModule)
        cb._display = FakeDisplay()
        options = {"lemano": "/opt/lemano", "targets": None}
        cb.option = options.get
        cb.source = lambda: {"inventories": ["/play/hosts.yml"]}
        started = []

        class FakePopen:
            def __init__(self, cmd, **kw):
                started.append((cmd, kw))

        real = record.subprocess.Popen
        record.subprocess.Popen = FakePopen
        try:
            cb.start_full_check([{"host": "web1"}, {"host": "web2"}])
        finally:
            record.subprocess.Popen = real
        cmd, kw = started[0]
        self.assertEqual(cmd, ["/opt/lemano", "ansible", "discover", "-i", "/play/hosts.yml", "web1", "web2",
                               "--full-package-check"])
        self.assertTrue(kw["start_new_session"])
        for stream in ("stdin", "stdout", "stderr"):
            self.assertIs(kw[stream], record.subprocess.DEVNULL)
        self.assertEqual(cb._display.lines, [
            "lemano: first full package check of web1, web2 running in the background (about a minute); "
            "see lemano summary"])

    def end_of_run(self, hosts):
        """Run v2_playbook_on_stats with an end answer naming hosts and
        return the hosts start_full_check was given, or None."""
        cb = record.CallbackModule.__new__(record.CallbackModule)
        cb._display = FakeDisplay()
        cb.check, cb.stopped, cb.failure, cb.store_note = False, False, "", ""
        cb.begun = [h["host"] for h in hosts]
        cb.created, cb.not_recorded, cb.pinned = set(), {}, {}
        cb.before = {"web1": 1}
        cb.collector = record.TaskCollector()
        cb.option = {"baseline": True}.get
        cb.source = lambda: {}
        cb.run = lambda: {}
        cb.call = lambda phase, req: {"hosts": hosts}
        started = []
        cb.start_full_check = started.append
        cb.v2_playbook_on_stats(None)
        return started[0] if started else None

    def test_full_check_only_for_hosts_that_need_one(self):
        got = self.end_of_run([{"host": "web1", "recorded": True, "fullCheckNeeded": True},
                               {"host": "web2", "recorded": True},
                               {"host": "web3", "recorded": True, "fullCheckNeeded": False}])
        self.assertEqual([h["host"] for h in got], ["web1"])

    def test_no_full_check_when_no_host_needs_one(self):
        self.assertIsNone(self.end_of_run([{"host": "web1", "recorded": True},
                                           {"host": "web2", "recorded": True, "nothingChanged": True}]))

    def test_first_full_check_with_a_targets_folder(self):
        cb = record.CallbackModule.__new__(record.CallbackModule)
        cb.option = {"lemano": None, "targets": "/srv/targets"}.get
        self.assertEqual(cb.full_check_command([{"host": "web1", "target": "web-1"}]),
                         ["lemano", "discover", "-f", "/srv/targets", "--full-package-check", "web-1"])

    def test_short_cause(self):
        self.assertEqual(record.short_cause("the store cannot be opened (no passphrase): set LEMANO_PASSPHRASE"),
                         "the store cannot be opened")
        self.assertEqual(record.short_cause("/x/lemano not found: install lemano"), "/x/lemano not found")


class FakeRole:
    def get_name(self):
        return "nginx"


class CheckTask(FakeTask):
    def __init__(self, name, action, args, check_mode=None, role=None, path="roles/nginx/tasks/main.yml:3"):
        super().__init__(name, action, args)
        self.check_mode, self._role, self.path = check_mode, role, path

    def get_path(self):
        return self.path


# A public key made for this test.
PUBLIC_KEY = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIKwJGlSxCBRkQvOX6v9JmM7oWJ8yHvDGGzOnKKfZDf3O test"


class SelectionTest(unittest.TestCase):
    def test_run_selection(self):
        self.assertEqual(record.run_selection({"tags": ("all",), "skip_tags": ()}), "")
        self.assertEqual(record.run_selection({}), "")
        self.assertEqual(record.run_selection({"tags": ("users",)}), "tags")
        self.assertEqual(record.run_selection({"tags": ("all",), "skip_tags": ("slow",)}), "tags")
        self.assertEqual(record.run_selection({"start_at_task": "Deploy"}), "start")

    def test_no_hint_without_forgotten_objects(self):
        cb = record.CallbackModule.__new__(record.CallbackModule)
        cb._display = FakeDisplay()
        cb.check, cb.stopped, cb.failure, cb.store_note = True, False, "", ""
        cb.begun, cb.read, cb.real_tasks, cb.playbooks = ["web1"], [], {}, []
        cb.collector = record.TaskCollector(check=True)
        cb.source = lambda: {}
        cb.call = lambda phase, req, command="record", raw=False: "web1: 1 in sync\n"
        cb.v2_playbook_on_stats(None)
        self.assertNotIn(record.HINT, cb._display.lines)


class ValueArgTest(unittest.TestCase):
    """A task's value argument is kept for the sysctl module alone: other
    modules' values (debconf answers, ini settings) can hold secrets."""

    def test_value_kept_for_sysctl_only(self):
        c = record.TaskCollector(check=True)
        for action, args in (("ansible.posix.sysctl", {"name": "vm.swappiness", "value": 10}),
                             ("ansible.builtin.debconf", {"name": "mysql-server", "question": "root_password",
                                                          "value": "hunter2-not-kept", "vtype": "password"}),
                             ("community.general.ini_file", {"path": "/etc/app.ini", "option": "password",
                                                             "value": "hunter2-not-kept"})):
            c.add_result(FakeResult("web1", CheckTask("T", action, args), {"changed": True}), "ok")
        sysctl, debconf, ini = c.hosts["web1"]
        self.assertEqual(sysctl["args"]["value"], "10")
        self.assertNotIn("value", debconf["args"])
        self.assertNotIn("value", ini["args"])
        self.assertNotIn("hunter2-not-kept", json.dumps(c.hosts))


class GitStateTest(unittest.TestCase):
    """git_state records nothing, silently, without git or outside a
    repository, and keeps the commit when the tree's state fails."""

    def run_with(self, results):
        calls = []

        def fake_run(args, **kwargs):
            calls.append((args, kwargs.get("timeout")))
            r = results[len(calls) - 1]
            if isinstance(r, BaseException):
                raise r
            return r

        saved = record.subprocess.run
        record.subprocess.run = fake_run
        try:
            return record.git_state("/project/site.yml"), calls
        finally:
            record.subprocess.run = saved

    class Done:
        def __init__(self, stdout):
            self.stdout = stdout

    def test_no_git(self):
        got, _calls = self.run_with([FileNotFoundError("git")])
        self.assertEqual(got, ("", ""))

    def test_outside_a_repository(self):
        got, _calls = self.run_with([record.subprocess.CalledProcessError(128, "git")])
        self.assertEqual(got, ("", ""))

    def test_status_fails_or_times_out(self):
        for err in (record.subprocess.TimeoutExpired("git", 5), record.subprocess.CalledProcessError(1, "git")):
            got, calls = self.run_with([self.Done("abc123\n"), err])
            self.assertEqual(got, ("abc123", ""))
            self.assertEqual([timeout for _args, timeout in calls], [5, 5])

    def test_clean_and_dirty(self):
        self.assertEqual(self.run_with([self.Done("abc\n"), self.Done("")])[0], ("abc", "true"))
        self.assertEqual(self.run_with([self.Done("abc\n"), self.Done(" M a\n")])[0], ("abc", "false"))


class DocumentationTest(unittest.TestCase):
    def test_documentation_is_yaml(self):
        import yaml
        doc = yaml.safe_load(record.DOCUMENTATION)
        self.assertIn("refresh", doc["options"])


class CheckModeTest(unittest.TestCase):
    def test_check_keeps_state_and_a_fingerprint_not_the_key(self):
        got = record.kept_args({"user": "deploy", "key": PUBLIC_KEY, "state": "present", "comment": "web",
                                "password": "hunter2", "cron_file": "backup"}, check=True)
        self.assertEqual(set(got), {"user", "state", "comment", "cron_file", "fingerprint"})
        self.assertTrue(got["fingerprint"].startswith("SHA256:"))
        self.assertNotIn("AAAA", json.dumps(got))
        self.assertNotIn("hunter2", json.dumps(got))
        # Outside check mode, nothing more than before.
        self.assertEqual(record.kept_args({"user": "deploy", "state": "present"}), {})

    def test_check_keeps_what_names_a_swap(self):
        got = record.kept_args({"path": "none", "src": "/swapfile", "fstype": "swap", "opts": "sw",
                                "state": "present"}, check=True)
        self.assertEqual(got, {"path": "none", "src": "/swapfile", "fstype": "swap", "state": "present"})

    def test_fingerprint_matches_ssh_keygen(self):
        import base64
        import hashlib
        blob = base64.b64decode(PUBLIC_KEY.split()[1])
        want = "SHA256:" + base64.b64encode(hashlib.sha256(blob).digest()).decode().rstrip("=")
        self.assertEqual(record.key_fingerprints('command="x" ' + PUBLIC_KEY + "\n" + PUBLIC_KEY), want + "," + want)
        self.assertEqual(record.key_fingerprints("not a key"), "")

    def test_collects_place_role_and_unsafe_tasks(self):
        c = record.TaskCollector(check=True)
        c.add_result(FakeResult("web1", CheckTask("nginx : Deploy", "ansible.builtin.copy", {"dest": "/etc/a"},
                                                  check_mode=False, role=FakeRole()), {"changed": True}), "ok")
        c.add_result(FakeResult("web1", CheckTask("Skip", "ansible.builtin.copy", {"dest": "/etc/b"}),
                                {"skip_reason": "Conditional result was False"}), "skipped")
        a, b = c.hosts["web1"]
        self.assertEqual((a["name"], a["role"], a["path"], a["runsForReal"], a["changed"]),
                         ("Deploy", "nginx", "roles/nginx/tasks/main.yml:3", True, True))
        self.assertEqual(b["skipReason"], "Conditional result was False")

    def test_check_keeps_a_template_content_only_for_allowed_files(self):
        c = record.TaskCollector(check=True)
        c.content_paths = {"/etc/app.conf"}
        diff = {"diff": {"before": "old\n", "after": "new\n"}, "changed": True}
        c.add_result(FakeResult("web1", CheckTask("T", "ansible.builtin.template",
                                                  {"src": "app.conf.j2", "dest": "/etc/app.conf", "mode": "0644"}), diff), "ok")
        c.add_result(FakeResult("web1", CheckTask("S", "ansible.builtin.template",
                                                  {"src": "secret.j2", "dest": "/etc/secret.conf"}), diff), "ok")
        c.add_result(FakeResult("web1", CheckTask("C", "ansible.builtin.copy",
                                                  {"content": "x", "dest": "/etc/app.conf"}), diff), "ok")
        a, b, d = c.hosts["web1"]
        self.assertEqual(a["after"], "new\n")
        self.assertEqual(record.kept_args({"mode": 0o640}, True)["mode"], "0640")
        self.assertEqual(a["args"]["src"], "app.conf.j2")
        self.assertEqual(a["args"]["mode"], "0644")
        self.assertNotIn("after", b)
        self.assertNotIn("after", d)
        self.assertNotIn("content", d["args"])
        # Without a key, a copy of inline content sends no hash at all.
        self.assertNotIn("contentHmac", d)
        self.assertNotIn("contentSha256", d)

    def test_check_does_not_give_a_content_ansible_masked(self):
        # ansible-core 2.22 replaces the values of secrets in a result: the
        # content is then not what the task writes, so it is not given.
        c = record.TaskCollector(check=True)
        c.content_paths = {"/etc/app.conf"}
        masked = {"diff": [{"before": "", "after": "secret=$REDACTED$\nplain=1\n"}], "changed": True}
        c.add_result(FakeResult("web1", CheckTask("T", "ansible.builtin.template",
                                                  {"src": "app.conf.j2", "dest": "/etc/app.conf"}), masked), "ok")
        (a,) = c.hosts["web1"]
        self.assertNotIn("after", a)
        self.assertEqual(a["args"]["dest"], "/etc/app.conf")

    def test_check_keeps_the_lines_a_task_manages_only_for_allowed_files(self):
        c = record.TaskCollector(check=True)
        c.content_paths = {"/etc/app.conf"}
        shown = {"path": "/etc/app.conf", "regexp": "^port", "line": "port 80", "state": "present", "mode": "0644"}
        hidden = {"path": "/etc/ssh/sshd_config", "regexp": "^Banner", "line": "Banner s3cret-line"}
        block = {"path": "/etc/app.conf", "block": "a = 1\nb = 2", "marker": "# {mark} app", "marker_begin": "START"}
        c.add_result(FakeResult("web1", CheckTask("L", "ansible.builtin.lineinfile", shown), {}), "ok")
        c.add_result(FakeResult("web1", CheckTask("H", "ansible.builtin.lineinfile", hidden), {}), "ok")
        c.add_result(FakeResult("web1", CheckTask("B", "ansible.builtin.blockinfile", block), {}), "ok")
        c.add_result(FakeResult("web1", CheckTask("T", "ansible.builtin.template",
                                                  {"src": "a.j2", "dest": "/etc/app.conf", "line": "x"}), {}), "ok")
        a, h, b, t = c.hosts["web1"]
        self.assertEqual(a["args"]["line"], "port 80")
        self.assertEqual(a["args"]["regexp"], "^port")
        self.assertEqual(b["args"]["block"], "a = 1\nb = 2")
        self.assertEqual((b["args"]["marker"], b["args"]["marker_begin"]), ("# {mark} app", "START"))
        # A file whose content is not shown keeps none of its lines.
        self.assertNotIn("line", h["args"])
        self.assertNotIn("regexp", h["args"])
        self.assertNotIn("s3cret-line", json.dumps(h))
        # Another module keeps none.
        self.assertNotIn("line", t["args"])
        # Outside check mode, none either.
        c = record.TaskCollector(check=False)
        c.content_paths = {"/etc/app.conf"}
        c.add_result(FakeResult("web1", CheckTask("L", "ansible.builtin.lineinfile", shown), {}), "ok")
        self.assertNotIn("line", c.hosts["web1"][0]["args"])

    def test_check_keeps_inline_content_as_a_keyed_hash_only(self):
        key = bytes(range(32))
        c = record.TaskCollector(check=True)
        c.content_key = key
        c.add_result(FakeResult("web1", CheckTask("C", "ansible.builtin.copy",
                                                  {"content": "s3cret-value", "dest": "/etc/app.conf"}), {}), "ok")
        c.add_result(FakeResult("web1", CheckTask("T", "ansible.builtin.template",
                                                  {"src": "a.j2", "dest": "/etc/a.conf"}), {}), "ok")
        d, t = c.hosts["web1"]
        self.assertEqual(d["contentHmac"], hmac.new(key, b"s3cret-value", hashlib.sha256).hexdigest())
        self.assertNotIn("contentHmac", t)
        sent = json.dumps(c.hosts)
        self.assertNotIn("s3cret-value", sent)
        self.assertNotIn(hashlib.sha256(b"s3cret-value").hexdigest(), sent)
        self.assertNotIn("contentSha256", sent)

    def test_content_key_comes_from_a_file_only(self):
        import tempfile
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, "key")
            with open(path, "w", encoding="ascii") as f:
                f.write(bytes(range(32)).hex() + "\n")
            old = os.environ.get(record.CONTENT_KEY_ENV)
            try:
                os.environ[record.CONTENT_KEY_ENV] = path
                self.assertEqual(record.content_key(), bytes(range(32)))
                os.environ[record.CONTENT_KEY_ENV] = os.path.join(d, "missing")
                self.assertIsNone(record.content_key())
                os.environ[record.CONTENT_KEY_ENV] = bytes(range(32)).hex()  # a key itself is not a file
                self.assertIsNone(record.content_key())
            finally:
                if old is None:
                    os.environ.pop(record.CONTENT_KEY_ENV, None)
                else:
                    os.environ[record.CONTENT_KEY_ENV] = old

    def test_origins_without_provenance(self):
        self.assertEqual(record.arg_origins({"mode": "0644"}, ["mode"]), {})

    def test_check_end_writes_the_results_for_the_wrapper(self):
        import tempfile
        cb = record.CallbackModule.__new__(record.CallbackModule)
        cb._display = FakeDisplay()
        cb.check, cb.stopped, cb.failure, cb.store_note = True, False, "", ""
        cb.begun, cb.read, cb.real_tasks, cb.playbooks = ["web1"], [], {"site.yml:4": "Write"}, ["/p/site.yml"]
        cb.collector = record.TaskCollector(check=True)
        cb.source = lambda: {"inventories": []}
        called = []
        cb.call = lambda *a, **k: called.append(a)
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, "results.json")
            os.environ[record.RESULTS_ENV] = path
            try:
                cb.v2_playbook_on_stats(None)
            finally:
                del os.environ[record.RESULTS_ENV]
            with open(path, encoding="utf-8") as f:
                got = json.load(f)
        self.assertEqual(called, [])
        self.assertEqual(got["hosts"][0]["host"], "web1")
        self.assertIn("site.yml:4", got["warnings"][0])
        self.assertEqual((got["playbooks"], got["selection"]), (["/p/site.yml"], ""))

    def test_check_end_prints_the_comparison(self):
        cb = record.CallbackModule.__new__(record.CallbackModule)
        cb._display = FakeDisplay()
        cb.check, cb.stopped, cb.failure, cb.store_note = True, False, "", ""
        cb.begun, cb.read, cb.real_tasks, cb.playbooks = ["web1"], [{"host": "web1", "recorded": True}], {}, []
        cb.collector = record.TaskCollector(check=True)
        cb.source = lambda: {}
        cb.call = lambda phase, req, command="record", raw=False: "web1: 1 in sync\n  forgotten Package/htop\n"
        cb.v2_playbook_on_stats(None)
        self.assertEqual(cb._display.lines, ["lemano: web1: 1 in sync", "lemano:   forgotten Package/htop", record.HINT])

    def test_native_run_keeps_the_key_from_begin_and_hands_it_to_end_only(self):
        key = bytes(range(32))
        cb = record.CallbackModule.__new__(record.CallbackModule)
        cb._display = FakeDisplay()
        cb.check, cb.stopped, cb.failure, cb.store_note = True, False, "", ""
        cb.begun, cb.read, cb.real_tasks, cb.playbooks = [], [], {}, []
        cb.collector = record.TaskCollector(check=True)
        cb.source = lambda: {}
        cb.option = lambda name: None
        cb.wrapped = lambda: ""
        cb.play_hosts = lambda play: ["web1"]
        calls = []

        def call(phase, req, command="record", raw=False):
            calls.append((phase, req))
            if phase == "begin":
                return {"hosts": [{"host": "web1", "recorded": True}], "contentKey": key.hex(),
                        "contentPaths": ["/etc/app.conf"]}
            return "web1: 1 in sync\n"
        cb.call = call
        cb.check_play_start(None)
        self.assertEqual(cb.collector.content_key, key)
        self.assertEqual(cb.collector.content_paths, {"/etc/app.conf"})
        cb.collector.add_result(FakeResult("web1", CheckTask("C", "ansible.builtin.copy",
                                                             {"content": "x", "dest": "/etc/motd"}), {}), "ok")
        cb.v2_playbook_on_stats(None)
        (begin, req_begin), (end, req_end) = calls
        self.assertEqual((begin, end), ("begin", "end"))
        self.assertNotIn("contentKey", req_begin)
        self.assertEqual(req_end["contentKey"], key.hex())
        self.assertEqual(req_end["hosts"][0]["tasks"][0]["contentHmac"],
                         hmac.new(key, b"x", hashlib.sha256).hexdigest())

    def test_wrapper_results_file_never_holds_the_key(self):
        import tempfile
        key = bytes(range(32))
        cb = record.CallbackModule.__new__(record.CallbackModule)
        cb._display = FakeDisplay()
        cb.check, cb.stopped, cb.failure, cb.store_note = True, False, "", ""
        cb.begun, cb.read, cb.real_tasks, cb.playbooks = ["web1"], [], {}, []
        cb.collector = record.TaskCollector(check=True)
        cb.collector.content_key = key
        cb.source = lambda: {}
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, "results.json")
            os.environ[record.RESULTS_ENV] = path
            try:
                cb.v2_playbook_on_stats(None)
            finally:
                del os.environ[record.RESULTS_ENV]
            with open(path, encoding="utf-8") as f:
                text = f.read()
        self.assertNotIn("contentKey", text)
        self.assertNotIn(key.hex(), text)


class FakeStats:
    def __init__(self, counts):
        self.counts = counts

    def summarize(self, host):
        return dict({"failures": 0, "unreachable": 0}, **self.counts.get(host, {}))


class FailuresTest(unittest.TestCase):
    def callback(self, play_hosts):
        cb = record.CallbackModule.__new__(record.CallbackModule)
        cb.collector = record.TaskCollector()
        cb.play_now = list(play_hosts)
        cb.stopped_hosts = set()
        return cb

    def test_a_delegated_failure_fails_the_play_host(self):
        cb = self.callback(["web1"])
        task = FakeTask("Ask", "ansible.builtin.uri", {})
        res = FakeResult("web1", task, {"failed": True, "_ansible_delegated_vars": {"ansible_delegated_host": "lb1"}})
        cb.v2_runner_on_failed(res)
        record.settle_failures(cb.collector, FakeStats({"web1": {"failures": 1}}), ["web1"], cb.stopped_hosts)
        self.assertIn("web1", cb.collector.failed)
        self.assertNotIn("lb1", cb.collector.failed)

    def test_the_recap_names_failures_no_result_showed(self):
        cb = self.callback(["web1", "web2"])
        record.settle_failures(cb.collector, FakeStats({"web2": {"failures": 1}, "web1": {"unreachable": 1}}),
                               ["web1", "web2"], cb.stopped_hosts)
        self.assertEqual(cb.collector.failed, {"web2"})
        self.assertEqual(cb.collector.unreachable, {"web1"})

    def test_each_host_of_the_request_carries_its_outcome(self):
        cb = self.callback(["web1", "web2", "web3"])
        record.settle_failures(cb.collector, FakeStats({"web2": {"failures": 1}, "web3": {"unreachable": 1}}),
                               ["web1", "web2", "web3"], cb.stopped_hosts)
        got = {h["host"]: (h["failed"], h["unreachable"]) for h in cb.collector.host_results(["web1", "web2", "web3"])}
        self.assertEqual(got, {"web1": (False, False), "web2": (True, False), "web3": (False, True)})

    def test_a_rescued_failure_is_no_failure(self):
        cb = self.callback(["web1"])
        cb.v2_runner_on_failed(FakeResult("web1", FakeTask("T", "ansible.builtin.command", {}), {"failed": True}))
        record.settle_failures(cb.collector, FakeStats({}), ["web1"], cb.stopped_hosts)
        self.assertEqual(cb.collector.failed, set())

    def test_any_errors_fatal_stops_every_host(self):
        cb = self.callback(["web1", "web2", "web3"])
        task = FakeTask("T", "ansible.builtin.command", {})
        task.any_errors_fatal = True
        cb.v2_runner_on_failed(FakeResult("web1", task, {"failed": True}))
        record.settle_failures(cb.collector, FakeStats({"web1": {"failures": 1}}), ["web1", "web2", "web3"],
                               cb.stopped_hosts)
        self.assertEqual(cb.collector.failed, {"web1", "web2", "web3"})

    def test_no_hosts_remaining_stops_every_host(self):
        cb = self.callback(["web1", "web2"])
        cb.v2_playbook_on_no_hosts_remaining()
        record.settle_failures(cb.collector, FakeStats({}), ["web1", "web2"], cb.stopped_hosts)
        self.assertEqual(cb.collector.failed, {"web1", "web2"})

    def test_an_ignored_failure_is_no_failure(self):
        cb = self.callback(["web1", "web2"])
        task = FakeTask("T", "ansible.builtin.command", {})
        task.any_errors_fatal = True
        cb.v2_runner_on_failed(FakeResult("web1", task, {"failed": True}), ignore_errors=True)
        record.settle_failures(cb.collector, FakeStats({}), ["web1", "web2"], cb.stopped_hosts)
        self.assertEqual(cb.collector.failed, set())


class RunsForRealTest(unittest.TestCase):
    def test_check_mode_values(self):
        for value, want in ((False, True), (True, False), (None, False), ("{{ real }}", True), ("no", True),
                            ("yes", False)):
            task = FakeTask("T", "ansible.builtin.command", {})
            task.check_mode = value
            self.assertEqual(record.runs_for_real(task), want, value)

    def test_no_diff_is_marked(self):
        c = record.TaskCollector(check=True)
        hidden = CheckTask("C", "ansible.builtin.copy", {"dest": "/etc/a", "src": "a"})
        hidden.diff = False
        logged = CheckTask("L", "ansible.builtin.copy", {"dest": "/etc/b", "src": "b"})
        logged.no_log = True
        shown = CheckTask("S", "ansible.builtin.copy", {"dest": "/etc/c", "src": "c"})
        for t in (hidden, logged, shown):
            c.add_result(FakeResult("web1", t, {"changed": True}), "ok")
        got = {t["name"]: t.get("noDiff", False) for t in c.hosts["web1"]}
        self.assertEqual(got, {"C": True, "L": True, "S": False})


if __name__ == "__main__":
    unittest.main()
