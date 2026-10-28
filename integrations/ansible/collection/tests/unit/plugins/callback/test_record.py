# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: GPL-3.0-or-later

"""Unit tests of the record callback's pure parts, with the standard
library's unittest: python3 -m unittest discover -s tests/unit -t ."""

from __future__ import annotations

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

    def test_delegated_task_counts_for_the_host_it_ran_on(self):
        c = record.TaskCollector()
        t = FakeTask("Add to balancer", "ansible.builtin.lineinfile", {"path": "/etc/lb.conf"})
        res = {"changed": True, "_ansible_delegated_vars": {"ansible_delegated_host": "lb1"}}
        c.add_result(FakeResult("web1", t, res), "ok")
        self.assertIn("lb1", c.hosts)
        self.assertNotIn("web1", c.hosts)


if __name__ == "__main__":
    unittest.main()
