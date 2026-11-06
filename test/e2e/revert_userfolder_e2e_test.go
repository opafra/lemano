// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"strings"
	"testing"
)

// A user's authorized_keys lives in a folder that user can change: the
// revert writes it as that user, so the file keeps its owner and mode and
// nothing is left in the folder; a file of another owner in that folder is
// refused, not written as root.
func TestRevertCLIUserFolder(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	leaseExclusive(t, hostRevertDebian)
	r := newRevertCLI(t, hostRevertDebian, "", nil)
	h := r.h.with(t)
	const user = "lemanorevu"
	const dir = "/home/" + user + "/.ssh"
	const keys = dir + "/authorized_keys"
	const one = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEbVzYQxLdXK8qbxHHMfGHlD8gOs1Rr2Fv2D6Pp5oq9a one\n"
	const two = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEbVzYQxLdXK8qbxHHMfGHlD8gOs1Rr2Fv2D6Pp5oq9b two\n"
	h.cleanup("userdel -r " + user + " 2>/dev/null; true")
	write := func(content, owner string) {
		h.root("printf '" + strings.TrimSuffix(content, "\n") + "\\n' >" + keys + " && chown " + owner + " " + keys + " && chmod 0600 " + keys)
	}
	h.root("useradd -m -s /bin/sh " + user + " && install -d -m 0700 -o " + user + " -g " + user + " " + dir)
	write(one, user+":"+user)
	m := r.discover()
	write(two, user+":"+user)
	r.discover()

	r.revert(0, m, keys, "--trial=2m", "--auto-approve", "--auto-confirm")
	if got := h.content(keys); got != one {
		t.Errorf("authorized_keys after the revert: %q", got)
	}
	if got := strings.TrimSpace(h.root("stat -c '%U:%G %a' " + keys)); got != user+":"+user+" 600" {
		t.Errorf("owner and mode after the revert: %q", got)
	}
	h.noLeftovers(dir)
	if left := h.trialLeftovers(); left != "" {
		t.Errorf("the trial left: %q", left)
	}

	// A root-owned file in the user's folder: the user could swap it for a
	// link while root reads or writes, so its content is read as that user
	// (who cannot: the pass is partial) and the write is refused.
	write(one, "root:root")
	n := r.discover()
	write(two, "root:root")
	r.e.discover(7, r.name)
	out := r.revert(7, n, keys, "--no-trial", "--auto-approve")
	if !strings.Contains(out.Stdout, "refused") {
		t.Errorf("the output does not say the write was refused:\n%s", out.Stdout)
	}
	if got := h.content(keys); got != two {
		t.Errorf("the refused file was written: %q", got)
	}
	h.noLeftovers(dir)
}
