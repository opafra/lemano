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

// The boot unit of a trial: written, enabled and read by systemd when the
// trial starts, and gone on every path that ends the trial.

func (h *host) bootUnit() string {
	return filepath.Join(h.unitDir, "lemano-trial-boot-"+testTrialID+".service")
}

func (h *host) bootLink() string {
	return filepath.Join(h.unitDir, "sysinit.target.wants", "lemano-trial-boot-"+testTrialID+".service")
}

// armed starts a trial that changes one file and returns the file, its
// content before and the trial folder.
func (h *host) armed(shell string) (file, dir string) {
	h.t.Helper()
	owner, group := h.owner()
	file = h.path("etc", "a.conf")
	s := h.write(file, []byte("a\n"), 0o644)
	h.apply(shell, h.trialRequest(time.Minute, Write{Path: file, Content: []byte("b\n"), Mode: "0644", Owner: owner, Group: group, Expect: s}))
	return file, filepath.Join(h.trialDir, testTrialID)
}

func (h *host) wantNoBootUnit(what string) {
	h.t.Helper()
	for _, p := range []string{h.bootUnit(), h.bootLink()} {
		if _, err := os.Lstat(p); err == nil {
			h.t.Errorf("%s: %s is still there", what, p)
		}
	}
	for _, p := range h.leftoversIn(h.unitDir) {
		h.t.Errorf("%s: %s is left", what, p)
	}
}

// leftoversIn lists the temporary files left in a folder.
func (h *host) leftoversIn(dir string) []string {
	var out []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".lemano-") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

func TestTrialWritesAndEnablesTheBootUnit(t *testing.T) {
	eachShell(t, func(t *testing.T, shell string) {
		h := trialHost(t)
		_, dir := h.armed(shell)

		b := h.read(h.bootUnit())
		for _, want := range []string{
			"[Unit]\n",
			"DefaultDependencies=no\n",
			"After=local-fs.target\n",
			"Before=sysinit.target systemd-sysctl.service ssh.service ssh.socket sshd.service sshd.socket\n",
			"Before=ufw.service nftables.service firewalld.service netfilter-persistent.service iptables.service ip6tables.service\n",
			"ConditionPathExists=" + dir + "/pending\n",
			"Type=oneshot\n",
			"ExecStart=/bin/sh " + dir + "/undo.sh --boot\n",
			"WantedBy=sysinit.target\n",
		} {
			if !strings.Contains(b, want) {
				t.Errorf("the boot unit lacks %q:\n%s", want, b)
			}
		}
		if h.mode(h.bootUnit()) != "644" {
			t.Errorf("the boot unit has mode %s", h.mode(h.bootUnit()))
		}
		if to, err := os.Readlink(h.bootLink()); err != nil || to != "../lemano-trial-boot-"+testTrialID+".service" {
			t.Errorf("the link: %q, %v", to, err)
		}
		// It does not share a name with the transient timer and its service.
		if strings.Contains(h.calls(), "--unit="+filepath.Base(h.bootUnit())) || strings.Contains(h.calls(), "--unit=lemano-trial-boot") {
			t.Errorf("the timer uses the boot unit's name:\n%s", h.calls())
		}
		if !strings.Contains(h.calls(), "systemctl daemon-reload\n") {
			t.Errorf("systemd was not told:\n%s", h.calls())
		}
		if l := h.leftoversIn(h.unitDir); len(l) != 0 {
			t.Errorf("temporary files left: %v", l)
		}
	})
}

func TestBootUnitIsGoneAfterEveryWayOfEndingATrial(t *testing.T) {
	eachShell(t, func(t *testing.T, shell string) {
		t.Run("confirm", func(t *testing.T) {
			h := trialHost(t)
			_, dir := h.armed(shell)
			if a := h.entry(shell, "lemano_w_confirm", testTrialID); a.Status != Applied {
				t.Fatalf("answer: %+v", a)
			}
			h.wantNoBootUnit("after the confirmation")
			if _, err := os.Stat(dir); err == nil {
				t.Error("the folder is still there")
			}
		})
		t.Run("undo now", func(t *testing.T) {
			h := trialHost(t)
			file, _ := h.armed(shell)
			if a := h.entry(shell, "lemano_w_undo", testTrialID); a.Status != Applied {
				t.Fatalf("answer: %+v", a)
			}
			h.wantNoBootUnit("after the undo")
			if h.read(file) != "a\n" {
				t.Error("not undone")
			}
		})
		t.Run("the undo script run by the timer", func(t *testing.T) {
			h := trialHost(t)
			_, dir := h.armed(shell)
			cmd := exec.CommandContext(t.Context(), shell, filepath.Join(dir, "undo.sh")) //nolint:gosec // the script under test
			cmd.Env = h.env
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("undo.sh: %v\n%s", err, out)
			}
			h.wantNoBootUnit("after the timer's undo")
		})
		t.Run("the undo script run by the unit", func(t *testing.T) {
			// The unit's own command line, from the file systemd reads.
			h := trialHost(t)
			file, _ := h.armed(shell)
			var argv []string
			for _, l := range strings.Split(h.read(h.bootUnit()), "\n") {
				if rest, ok := strings.CutPrefix(l, "ExecStart="); ok {
					argv = strings.Fields(rest)
				}
			}
			if len(argv) != 3 || argv[2] != "--boot" {
				t.Fatalf("ExecStart: %v", argv)
			}
			cmd := exec.CommandContext(t.Context(), shell, argv[1], argv[2]) //nolint:gosec // the unit's command, run by hand
			cmd.Env = h.env
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			h.wantNoBootUnit("after the unit ran")
			if h.read(file) != "a\n" {
				t.Error("the unit did not undo the change")
			}
		})
	})
}

// A boot unit that cannot be removed is reported, and the folder stays so
// that a person can finish the trial.
func TestConfirmReportsABootUnitThatStays(t *testing.T) {
	h := trialHost(t)
	_, dir := h.armed("sh")
	// rm -f does not remove a folder: the link's place holds one.
	if err := os.Remove(h.bootLink()); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(h.bootLink(), "x"), 0o755); err != nil { //nolint:gosec // a test folder
		t.Fatal(err)
	}
	a := h.entry("sh", "lemano_w_confirm", testTrialID)
	if a.Status != Failed || !strings.Contains(a.Reason, "undoes the trial at boot could not be removed") {
		t.Fatalf("answer: %+v", a)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Error("the folder was removed: the person has nothing to finish the trial with")
	}
	// Once the cause is gone, confirming again finishes it.
	if err := os.RemoveAll(h.bootLink()); err != nil {
		t.Fatal(err)
	}
	a = h.entry("sh", "lemano_w_confirm", testTrialID)
	if a.Status != Applied {
		t.Fatalf("second confirmation: %+v", a)
	}
	h.wantNoBootUnit("after the second confirmation")
	if _, err := os.Stat(dir); err == nil {
		t.Error("the folder is still there")
	}
}

// A trial that cannot be undone at boot is not armed, and leaves nothing.
func TestTrialIsRefusedWithoutABootUnit(t *testing.T) {
	h := trialHost(t)
	owner, group := h.owner()
	p := h.path("etc", "a.conf")
	s := h.write(p, []byte("a\n"), 0o644)
	// A file where the units' folder should be.
	if err := os.WriteFile(h.unitDir, nil, 0o644); err != nil { //nolint:gosec // a test file
		t.Fatal(err)
	}
	res := h.apply("sh", h.trialRequest(time.Minute, Write{Path: p, Content: []byte("b\n"), Mode: "0644", Owner: owner, Group: group, Expect: s}))
	if a := res.Answers[0]; a.Op != OpTrial || a.Status != Failed || !strings.Contains(a.Reason, "undoes the trial at boot") {
		t.Errorf("trial answer: %+v", a)
	}
	if h.read(p) != "a\n" {
		t.Error("a file was written although the trial could not be armed")
	}
	if _, err := os.Stat(filepath.Join(h.trialDir, testTrialID)); err == nil {
		t.Error("a half-made trial folder is left")
	}
	if strings.Contains(h.calls(), "systemd-run") {
		t.Error("a timer was made for a trial that was not armed")
	}
}

// The timer failing takes the boot unit away with the trial.
func TestFailedTimerLeavesNoBootUnit(t *testing.T) {
	h := trialHost(t)
	h.fake("systemd-run", `exit 1`)
	owner, group := h.owner()
	p := h.path("etc", "a.conf")
	s := h.write(p, []byte("a\n"), 0o644)
	res := h.apply("sh", h.trialRequest(time.Minute, Write{Path: p, Content: []byte("b\n"), Mode: "0644", Owner: owner, Group: group, Expect: s}))
	if a := res.Answers[0]; a.Status != Failed || !strings.Contains(a.Reason, "systemd-run") {
		t.Errorf("trial answer: %+v", a)
	}
	h.wantNoBootUnit("after the timer failed")
	if _, err := os.Stat(filepath.Join(h.trialDir, testTrialID)); err == nil {
		t.Error("a half-made trial folder is left")
	}
}

// Run by the boot unit (--boot) the undo restores the files and nothing
// else: a reload would wait for a job on a unit ordered after the undo and
// stall the boot, and the restored sysctl files are applied by the boot
// itself. Without it the undo reloads and sets the keys.
func TestUndoReloadsOnlyOutsideTheBootUndo(t *testing.T) {
	run := func(t *testing.T, args ...string) *host {
		t.Helper()
		h := trialHost(t)
		owner, group := h.owner()
		conf := h.path("etc", "ssh", "sshd_config")
		confSum := h.write(conf, []byte("Port 22\n"), 0o644)
		h.apply("sh", h.trialRequest(time.Minute,
			Write{Path: conf, Content: []byte("Port 2\n"), Mode: "0644", Owner: owner, Group: group, Expect: confSum},
			Sysctl{Key: "net.ipv4.ip_forward", Value: "1"},
			Reload{Unit: "ssh.service"},
		))
		dir := filepath.Join(h.trialDir, testTrialID)
		_ = os.Remove(h.log)
		cmd := exec.CommandContext(t.Context(), "sh", append([]string{filepath.Join(dir, "undo.sh")}, args...)...) //nolint:gosec // the script under test
		cmd.Env = h.env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("undo.sh: %v\n%s", err, out)
		}
		if h.read(conf) != "Port 22\n" {
			t.Error("the file is not restored")
		}
		if !strings.Contains(h.calls(), "sshd -t") {
			t.Errorf("the restored configuration was not checked:\n%s", h.calls())
		}
		h.wantNoBootUnit("after the undo")
		if _, err := os.Stat(dir); err == nil {
			t.Error("the trial folder is still there")
		}
		return h
	}
	t.Run("without --boot", func(t *testing.T) {
		h := run(t)
		for _, c := range []string{"restart -- ssh.service", "sysctl -w net.ipv4.ip_forward=0"} {
			if !strings.Contains(h.calls(), c) {
				t.Errorf("no %q:\n%s", c, h.calls())
			}
		}
	})
	t.Run("with --boot", func(t *testing.T) {
		h := run(t, "--boot")
		for _, c := range []string{"reload", "restart", "sysctl", "stop"} {
			if strings.Contains(h.calls(), c) {
				t.Errorf("%s in a boot undo:\n%s", c, h.calls())
			}
		}
	})
}

// A trial armed with at has no boot unit: without systemd there is none to
// write.
func TestAtTrialWritesNoBootUnit(t *testing.T) {
	if _, err := exec.LookPath("at"); err == nil {
		t.Skip("at is installed on this machine")
	}
	h := trialHost(t)
	if err := os.RemoveAll(h.systemdDir); err != nil {
		t.Fatal(err)
	}
	h.fake("at", `cat >/dev/null; echo "job 7 at Tue Oct 27 12:00:00 2026" >&2`)
	h.fake("atrm", `:`)
	h.fake("atq", `:`)
	b, err := os.ReadFile(realTool(t, "sleep"))
	if err != nil {
		t.Fatal(err)
	}
	atd := filepath.Join(h.bin, "atd")
	if err := os.WriteFile(atd, b, 0o755); err != nil { //nolint:gosec // a test copy of a system tool
		t.Fatal(err)
	}
	proc := exec.CommandContext(t.Context(), atd, "60") //nolint:gosec // the copy made above
	if err := proc.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proc.Process.Kill(); _ = proc.Wait() })
	h.armed("sh")
	if _, err := os.Stat(h.unitDir); err == nil {
		t.Error("a unit folder was made for a trial timed with at")
	}
	if a := h.entry("sh", "lemano_w_confirm", testTrialID); a.Status != Applied {
		t.Errorf("confirmation: %+v", a)
	}
}
