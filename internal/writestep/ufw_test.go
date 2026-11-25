// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package writestep

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ufw has no reload action in its unit: a reload request for it runs ufw's
// own command, after the writes, and never systemctl.
func TestReloadOfUfwRunsUfwReload(t *testing.T) {
	eachShell(t, func(t *testing.T, shell string) {
		h := newHost(t)
		owner, group := h.owner()
		h.fake("systemctl", `printf 'systemctl %s\n' "$*" >>"$CALLS"`)
		h.fake("ufw", `printf 'ufw %s\n' "$*" >>"$CALLS"; echo "${UFW_SAYS:-Firewall reloaded}"; exit "${UFW_RC:-0}"`)
		p := h.path("etc", "ufw", "user.rules")
		pSum := h.write(p, []byte("a\n"), 0o640)

		res := h.apply(shell, h.request(
			Write{Path: p, Content: []byte("b\n"), Mode: "0640", Owner: owner, Group: group, Expect: pSum},
			Reload{Unit: "ufw.service"},
		))
		if a := res.Answers[1]; a.Status != Applied || a.Reason != "" {
			t.Errorf("the reload of ufw: %+v", a)
		}
		if h.calls() != "ufw reload\n" {
			t.Errorf("calls:\n%s\nwant ufw reload alone", h.calls())
		}

		// Nothing written: nothing is loaded.
		_ = os.Remove(h.log)
		res = h.apply(shell, h.request(
			Write{Path: p, Content: []byte("c\n"), Mode: "0640", Owner: owner, Group: group, Expect: Absent},
			Reload{Unit: "ufw.service"},
		))
		if a := res.Answers[1]; a.Status != Skipped || h.calls() != "" {
			t.Errorf("a reload without a change: %+v, calls %q", a, h.calls())
		}

		// ufw is off: ufw says so and nothing was loaded; the answer says
		// when the rules apply.
		h.env = append(h.env, "UFW_SAYS=Firewall not enabled (skipping reload)")
		res = h.apply(shell, h.request(
			Write{Path: p, Content: []byte("c\n"), Mode: "0640", Owner: owner, Group: group, Expect: sum([]byte("b\n"))},
			Reload{Unit: "ufw.service"},
		))
		if a := res.Answers[1]; a.Status != Applied || !strings.Contains(a.Reason, "its rules apply when it is") {
			t.Errorf("the reload of a ufw that is off: %+v", a)
		}

		// A failing ufw reload is a failed answer.
		h.env = append(h.env, "UFW_SAYS=ERROR: problem running ufw-init", "UFW_RC=1")
		res = h.apply(shell, h.request(
			Write{Path: p, Content: []byte("d\n"), Mode: "0640", Owner: owner, Group: group, Expect: sum([]byte("c\n"))},
			Reload{Unit: "ufw.service"},
		))
		if a := res.Answers[1]; a.Status != Failed || !strings.Contains(a.Reason, "ufw reload failed") {
			t.Errorf("a failing ufw reload: %+v", a)
		}
		if strings.Contains(h.calls(), "systemctl") {
			t.Errorf("systemctl was run for ufw:\n%s", h.calls())
		}
	})
}

// The trial's undo puts ufw's files back and has ufw load them, and a ufw
// that is off is not a failure.
func TestTrialUndoReloadsUfw(t *testing.T) {
	eachShell(t, func(t *testing.T, shell string) {
		h := trialHost(t)
		owner, group := h.owner()
		h.fake("ufw", `printf 'ufw %s\n' "$*" >>"$CALLS"; echo "${UFW_SAYS:-Firewall reloaded}"; exit "${UFW_RC:-0}"`)
		p := h.path("etc", "ufw", "user.rules")
		pSum := h.write(p, []byte("old\n"), 0o640)

		res := h.apply(shell, h.trialRequest(10*time.Minute,
			Write{Path: p, Content: []byte("new\n"), Mode: "0640", Owner: owner, Group: group, Expect: pSum},
			Reload{Unit: "ufw.service"},
		))
		for i, a := range res.Answers {
			if a.Status != Applied {
				t.Errorf("answer %d: %+v", i, a)
			}
		}
		dir := filepath.Join(h.trialDir, testTrialID)
		_ = os.Remove(h.log)
		cmd := exec.CommandContext(t.Context(), shell, filepath.Join(dir, "undo.sh")) //nolint:gosec // the script under test
		cmd.Env = h.env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("undo.sh: %v\n%s", err, out)
		}
		if h.read(p) != "old\n" {
			t.Errorf("the rules after the undo: %q", h.read(p))
		}
		if !strings.Contains(h.calls(), "ufw reload\n") || strings.Contains(h.calls(), "systemctl reload") {
			t.Errorf("calls during the undo:\n%s\nwant ufw reload", h.calls())
		}
		if _, err := os.Stat(dir); err == nil {
			t.Error("the trial folder is still there")
		}
	})
}
