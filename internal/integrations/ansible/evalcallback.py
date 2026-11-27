# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: GPL-3.0-or-later

# The screen output of the evaluation Lemano asks of Ansible (the debug
# action, which opens no connection). Since ansible-core 2.22 everything
# Ansible displays or hands to a callback as a result has the values of
# secrets (vault plaintexts, passwords) replaced by $REDACTED$, wherever
# they appear in a string. The task's own arguments are not part of that:
# this plugin prints the message the debug action was given, as a JSON
# string, in the shape of the minimal output. It writes to the standard
# output itself, since Ansible's display would mask it again. The output
# is read by Lemano and never shown. A task that sets no_log prints
# nothing of its own.

import json
import sys

from ansible.plugins.callback.minimal import CallbackModule as Minimal


class CallbackModule(Minimal):
    CALLBACK_VERSION = 2.0
    CALLBACK_TYPE = 'stdout'
    CALLBACK_NAME = 'lemano_eval'

    def v2_runner_on_ok(self, result):
        task = result._task
        if task.action.rsplit('.', 1)[-1] == 'debug' and not task.no_log:
            msg = task.args.get('msg')
            if isinstance(msg, str):
                sys.stdout.write('%s | SUCCESS => {\n    "msg": %s\n}\n' % (result._host.get_name(), json.dumps(msg)))
                sys.stdout.flush()
                return
        super(CallbackModule, self).v2_runner_on_ok(result)
