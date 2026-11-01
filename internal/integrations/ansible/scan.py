# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: GPL-3.0-or-later

# Lists, with Ansible's own loader and without running anything, the
# tasks of a playbook that would run for real in check mode
# (check_mode: false) and the includes whose file cannot be known before
# the run (a templated name), with the hosts of its plays. lemano ansible
# check runs it with the Python of ansible-playbook; it prints one JSON
# document.
#
# Usage: python scan.py REQUEST_JSON
# REQUEST_JSON: {"playbooks": [...], "inventories": [...], "limit": "..."}

import json
import os
import sys


def main():
    req = json.loads(sys.argv[1])
    from ansible import context
    from ansible.module_utils.common.collections import ImmutableDict
    from ansible.plugins.loader import init_plugin_loader

    context.CLIARGS = ImmutableDict(check=True, diff=True, inventory=req.get("inventories") or None)
    init_plugin_loader()
    from ansible.inventory.manager import InventoryManager
    from ansible.parsing.dataloader import DataLoader
    from ansible.playbook import Playbook
    from ansible.playbook.block import Block
    from ansible.vars.manager import VariableManager

    loader = DataLoader()
    inventory = InventoryManager(loader=loader, sources=req.get("inventories") or None)
    if req.get("limit"):
        inventory.subset(req["limit"])
    variables = VariableManager(loader=loader, inventory=inventory)
    out = {"findings": [], "hosts": [], "plays": []}
    hosts = []
    # The places of each play's tasks, for the play's hosts.
    places = []

    def note(task, why):
        out["findings"].append({"name": task.get_name(), "action": task.action, "path": task.get_path() or "",
                                "why": why})

    def walk_blocks(blocks, play, seen, depth=0):
        for block in blocks:
            for task in block.block + block.rescue + block.always:
                if isinstance(task, Block):
                    walk_blocks([task], play, seen, depth)
                    continue
                visit(task, play, seen, depth)

    def visit(task, play, seen, depth):
        if places and task.get_path():
            places[-1].add(task.get_path())
        if task.check_mode is False:
            note(task, "check_mode")
        action = (task.action or "").rsplit(".", 1)[-1]
        if action not in ("include_tasks", "include_role", "include"):
            return
        args = task.args or {}
        name = args.get("_raw_params") or args.get("file") or args.get("name") or ""
        if not isinstance(name, str) or "{{" in name or "{%" in name:
            note(task, "templated")
            return
        if depth > 20:
            return
        try:
            if action == "include_role":
                from ansible.playbook.role import Role
                from ansible.playbook.role.include import RoleInclude

                ri = RoleInclude.load(name, play=play, variable_manager=variables, loader=loader)
                role = Role.load(ri, play)
                walk_blocks(role.compile(play=play), play, seen, depth + 1)
            else:
                from ansible.playbook.helpers import load_list_of_blocks

                base = os.path.dirname(task.get_path().rsplit(":", 1)[0]) if task.get_path() else os.getcwd()
                if task._role is not None:
                    candidates = [os.path.join(task._role._role_path, "tasks", name), os.path.join(base, name)]
                else:
                    candidates = [os.path.join(base, name)]
                path = next((c for c in candidates if os.path.exists(c)), None)
                if path is None or path in seen:
                    if path is None:
                        note(task, "notfound")
                    return
                data = loader.load_from_file(path) or []
                blocks = load_list_of_blocks(data, play=play, role=task._role, variable_manager=variables,
                                             loader=loader)
                walk_blocks(blocks, play, seen | {path}, depth + 1)
        except Exception:  # an include Ansible itself could not load
            note(task, "notfound")

    # The collections beside a playbook count, as they do in a run. Doubt
    # (an Ansible that cannot answer) leaves the run to find out.
    try:
        from ansible.plugins.loader import callback_loader
        from ansible.utils.collection_loader import AnsibleCollectionConfig

        AnsibleCollectionConfig.playbook_paths = [os.path.dirname(os.path.abspath(p))
                                                  for p in req.get("playbooks") or []]
        if callback_loader.find_plugin("lemano.lemano.record") is None:
            out["pluginMissing"] = True
    except Exception:
        pass

    for pb_path in req.get("playbooks") or []:
        pb = Playbook.load(pb_path, variable_manager=variables, loader=loader)
        for play in pb.get_plays():
            every = []
            try:
                for h in inventory.get_hosts(play.hosts):
                    if h.name not in hosts:
                        hosts.append(h.name)
                # Without the limit: the hosts a task also runs on in a
                # run that is not limited.
                every = [h.name for h in inventory.get_hosts(play.hosts, ignore_limits=True)]
            except Exception:
                pass
            places.append(set())
            walk_blocks(play.compile(), play, frozenset())
            for handler_block in play.handlers or []:
                walk_blocks([handler_block], play, frozenset())
            out["plays"].append({"hosts": every, "tasks": sorted(places[-1])})
    out["hosts"] = hosts
    json.dump(out, sys.stdout)


if __name__ == "__main__":
    main()
