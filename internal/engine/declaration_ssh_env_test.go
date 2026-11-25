// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import "testing"

// The text of an environment option is kept as the server has it, without
// the escapes of the option, and written once with a double quote escaped.
func TestDeclarationEscapesAnEnvironmentQuoteOnce(t *testing.T) {
	d := declaredSSHKeys(t, sshKeyIn("quoted",
		[2]string{"key", sshBlob}, [2]string{"options.0", `environment="GREETING"`},
		[2]string{"environment.0", `GREETING=say "hi"`}))
	got := resourceOf(t, d, "SshAuthorizedKey", "alice/SHA256:quoted")
	opts, _ := got.Spec["options"].([]any)
	if len(opts) != 1 || opts[0] != `environment="GREETING=say \"hi\""` {
		t.Errorf("options = %q, want the quote escaped once", opts)
	}
}
