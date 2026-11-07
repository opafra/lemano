# SPDX-FileCopyrightText: The Lemano Authors
# SPDX-License-Identifier: GPL-3.0-or-later

"""Unit tests of the one line the playbook scan prints when it cannot load
a playbook: python3 tests/unit/test_scan_errors.py (or make test-collection
at the repository root)."""

from __future__ import annotations

import importlib.util
import os
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
SCAN = os.path.join(HERE, "..", "..", "..", "..", "..", "internal", "integrations", "ansible", "scan.py")

spec = importlib.util.spec_from_file_location("lemano_scan", SCAN)
scan = importlib.util.module_from_spec(spec)
spec.loader.exec_module(scan)


class ErrorLineTest(unittest.TestCase):
    def test_vault_content_without_a_password(self):
        e = Exception("Attempting to decrypt but no vault secrets found")
        self.assertEqual(scan.error_line(e),
                         "a file the playbook loads is vault-encrypted and no vault password was given: pass "
                         "--vault-password-file or --vault-id, as to ansible-playbook")

    def test_another_error_is_ansibles_own_first_line(self):
        e = Exception("We were unable to read either as JSON nor YAML\nsecond line")
        self.assertEqual(scan.error_line(e), "We were unable to read either as JSON nor YAML")

    def test_the_quoted_line_of_a_file_is_never_echoed(self):
        e = Exception("mapping values are not allowed in this context\n\nThe error appears to be in "
                      "'/p/site.yml': line 3, column 9, but may be elsewhere in the file.\n\n"
                      "The offending line appears to be:\n\n  password: hunter2\n")
        line = scan.error_line(e)
        self.assertEqual(line, "mapping values are not allowed in this context")
        self.assertNotIn("hunter2", line)

    def test_an_error_with_no_message_names_its_class(self):
        self.assertEqual(scan.error_line(ValueError()), "ValueError")


if __name__ == "__main__":
    unittest.main()
