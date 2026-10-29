# A callback a user enables in ansible.cfg: it prints one line at the end
# of the run, so a test can tell that it ran.

from ansible.plugins.callback import CallbackBase


class CallbackModule(CallbackBase):
    CALLBACK_VERSION = 2.0
    CALLBACK_TYPE = "notification"
    CALLBACK_NAME = "e2e_marker"
    CALLBACK_NEEDS_ENABLED = True

    def v2_playbook_on_stats(self, stats):
        self._display.display("e2e_marker: the callback ansible.cfg enables ran")
