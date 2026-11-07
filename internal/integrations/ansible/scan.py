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

    context.CLIARGS = ImmutableDict(check=True, diff=True, inventory=req.get("inventories") or None,
                                    extra_vars=tuple(req.get("extraVars") or ()))
    init_plugin_loader()
    from ansible import constants as C
    from ansible.cli import CLI
    from ansible.inventory.manager import InventoryManager
    from ansible.parsing.dataloader import DataLoader
    from ansible.playbook import Playbook
    from ansible.playbook.block import Block
    from ansible.vars.manager import VariableManager

    loader = DataLoader()
    # The vault secrets of the run, as ansible-playbook sets them up: the
    # configured identities and password file, then the run's own; never
    # a prompt.
    secrets = CLI.setup_vault_secrets(loader, vault_ids=list(C.DEFAULT_VAULT_IDENTITY_LIST) + list(req.get("vaultIds") or []),
                                      vault_password_files=list(req.get("vaultPasswordFiles") or []),
                                      ask_vault_pass=False, auto_prompt=False)
    loader.set_vault_secrets(secrets)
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
        if runs_for_real(task.check_mode):
            note(task, "check_mode")
        action = (task.action or "").rsplit(".", 1)[-1]
        if action not in ("include_tasks", "include_role", "include"):
            return
        args = task.args or {}
        # apply: sets keywords on every task the include brings in.
        apply = args.get("apply")
        if isinstance(apply, dict) and "check_mode" in apply and runs_for_real(apply["check_mode"]):
            note(task, "check_mode")
        name = args.get("_raw_params") or args.get("file") or args.get("name") or ""
        if not isinstance(name, str) or templated(name):
            note(task, "templated")
            return
        if depth > 20:
            return
        try:
            if action == "include_role":
                from ansible.playbook.role import Role
                from ansible.playbook.role.include import RoleInclude

                # tasks_from and the like pick the role's files, as the
                # run does.
                from_files = {}
                for key in ("tasks", "handlers", "vars", "defaults"):
                    value = args.get(key + "_from")
                    if value is None:
                        continue
                    if not isinstance(value, str) or templated(value):
                        note(task, "templated")
                        return
                    from_files[key] = value
                ri = RoleInclude.load(name, play=play, variable_manager=variables, loader=loader)
                role = Role.load(ri, play, from_files=from_files, from_include=True)
                walk_blocks(role.compile(play=play), play, seen, depth + 1)
                walk_blocks(role.get_handler_blocks(play=play), play, seen, depth + 1)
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
        # Roles named by an include are found beside the playbook, as in
        # a run, wherever the scan itself is started from.
        loader.set_basedir(os.path.dirname(os.path.abspath(pb_path)))
        for play in pb.get_plays():
            every = []
            pattern = play.hosts
            if templated(pattern):
                # Templated as the run templates it: with the play's
                # variables and the extra variables.
                try:
                    from ansible.template import Templar

                    pattern = Templar(loader=loader, variables=variables.get_vars(play=play)).template(pattern)
                except Exception:
                    pattern = None
                if pattern is None or templated(pattern):
                    out["findings"].append({"name": play.get_name(), "action": "hosts", "path": "",
                                            "why": "templated"})
                    pattern = None
            try:
                if pattern is None:
                    raise ValueError("hosts unknown")
                for h in inventory.get_hosts(pattern):
                    if h.name not in hosts:
                        hosts.append(h.name)
                # Without the limit: the hosts a task also runs on in a
                # run that is not limited.
                every = [h.name for h in inventory.get_hosts(pattern, ignore_limits=True)]
            except Exception:
                pass
            places.append(set())
            walk_blocks(play.compile(), play, frozenset())
            for handler_block in play.handlers or []:
                walk_blocks([handler_block], play, frozenset())
            # The handlers of the play's roles are not in play.handlers.
            walk_blocks(play.compile_roles_handlers(), play, frozenset())
            out["plays"].append({"hosts": every, "tasks": sorted(places[-1])})
    out["hosts"] = hosts
    json.dump(out, sys.stdout)


def templated(value):
    """Return whether a value, or an item of it, holds a template."""
    if isinstance(value, str):
        return "{{" in value or "{%" in value
    if isinstance(value, (list, tuple)):
        return any(templated(v) for v in value)
    return False


def runs_for_real(value):
    """Return whether a check_mode value may run a task for real: false,
    or a template that may give false."""
    if value is False:
        return True
    if isinstance(value, str):
        s = value.strip().lower()
        return templated(s) or s in ("false", "no", "off", "0", "n")
    return False


VAULT_MESSAGE = ("a file the playbook loads is vault-encrypted and no vault password was given: pass "
                 "--vault-password-file or --vault-id, as to ansible-playbook")


def error_line(e):
    """Return one line that says why the playbook could not be loaded: the
    message of Ansible's own error, without the part that quotes the
    offending line of a file, which could hold a secret."""
    text = str(e)
    if "no vault secrets found" in text:
        return VAULT_MESSAGE
    text = text.split("The error appears to be in")[0]
    for line in text.splitlines():
        if line.strip():
            return line.strip()
    return type(e).__name__


if __name__ == "__main__":
    try:
        main()
    except Exception as e:
        sys.stderr.write(error_line(e) + "\n")
        sys.exit(1)
