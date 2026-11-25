// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package writestep

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const testTrialID = "0a1b2c3d4e5f6a7b"

// trialHost is a host with systemd's timer faked: systemd-run only records
// its call, and the tests run the undo script it was given, as the timer
// would.
func trialHost(t *testing.T) *host {
	t.Helper()
	if !isRoot() {
		t.Skip("a trial needs root")
	}
	h := newHost(t)
	if err := os.MkdirAll(h.systemdDir, 0o755); err != nil { //nolint:gosec // a test folder
		t.Fatal(err)
	}
	h.fake("systemd-run", `printf 'systemd-run %s\n' "$*" >>"$CALLS"`)
	h.fake("systemctl", `printf 'systemctl %s\n' "$*" >>"$CALLS"
case "$1" in is-active) [ -e "$ACTIVE" ] || exit 3 ;; esac
exit 0`)
	h.fake("sshd", `printf 'sshd %s\n' "$*" >>"$CALLS"; exit "${SSHD_RC:-0}"`)
	h.fake("sysctl", `printf 'sysctl %s\n' "$*" >>"$CALLS"
case "$1" in -n) echo 0 ;; esac`)
	h.env = append(h.env, "ACTIVE="+h.path("timer-active"))
	return h
}

func (h *host) trialRequest(window time.Duration, changes ...Change) Request {
	r := h.request(changes...)
	r.Trial = &Trial{ID: testTrialID, Window: window}
	return r
}

func TestTrialArmsAndUndoRestores(t *testing.T) {
	eachShell(t, func(t *testing.T, shell string) {
		h := trialHost(t)
		owner, group := h.owner()
		conf := h.path("etc", "ssh", "sshd_config")
		confSum := h.write(conf, []byte("Port 22\nPermitRootLogin no\n"), 0o640)
		if err := os.Chown(conf, 1, 2); err != nil {
			t.Fatal(err)
		}
		created := h.path("etc", "ssh", "sshd_config.d", "50-new.conf")
		h.write(h.path("etc", "ssh", "sshd_config.d", "x"), nil, 0o644)
		stale := h.path("etc", "ssh", "stale.conf")
		staleSum := h.write(stale, []byte("stale\n"), 0o644)
		h.write(stale, []byte("changed after the preview\n"), 0o644)

		res := h.apply(shell, h.trialRequest(10*time.Minute,
			Write{Path: conf, Content: []byte("Port 2222\n"), Mode: "0600", Owner: owner, Group: group, Expect: confSum, Validator: ValidatorSSHD},
			Write{Path: created, Content: []byte("AllowUsers nobody\n"), Mode: "0644", Owner: owner, Group: group, Expect: Absent},
			Write{Path: stale, Content: []byte("x\n"), Mode: "0644", Owner: owner, Group: group, Expect: staleSum},
			Sysctl{Key: "net.ipv4.ip_forward", Value: "1"},
			Reload{Unit: "ssh.service"},
		))
		for i, want := range []Status{Applied, Applied, Applied, Skipped, Applied, Applied} {
			if res.Answers[i].Status != want {
				t.Errorf("answer %d: %+v, want %s", i, res.Answers[i], want)
			}
		}

		// The folder is there, root only, with the old versions.
		dir := filepath.Join(h.trialDir, testTrialID)
		if h.mode(dir) != "700" || h.mode(h.trialDir) != "700" {
			t.Errorf("trial folder modes %s, %s", h.mode(dir), h.mode(h.trialDir))
		}
		if h.read(filepath.Join(dir, "e1.data")) != "Port 22\nPermitRootLogin no\n" || h.mode(filepath.Join(dir, "e1.data")) != "600" {
			t.Errorf("the saved copy: %q (mode %s)", h.read(filepath.Join(dir, "e1.data")), h.mode(filepath.Join(dir, "e1.data")))
		}
		if _, err := os.Stat(filepath.Join(dir, "e3.meta")); err == nil {
			t.Error("a file that was not written would be put back by the undo over someone else's change")
		}
		if h.mode(filepath.Join(dir, "undo.sh")) != "700" {
			t.Errorf("undo.sh mode %s", h.mode(filepath.Join(dir, "undo.sh")))
		}
		wantRun := "systemd-run --quiet --on-active=600s --unit=lemano-trial-" + testTrialID + " --collect --description=Lemano trial " + testTrialID + ": undo -- /bin/sh " + dir + "/undo.sh"
		if !strings.Contains(h.calls(), wantRun+"\n") {
			t.Errorf("calls:\n%s\nwant a line %q", h.calls(), wantRun)
		}

		// The timer fires: the undo script restores everything and removes
		// itself and its folder.
		_ = os.Remove(h.log)
		cmd := exec.CommandContext(t.Context(), shell, filepath.Join(dir, "undo.sh")) //nolint:gosec // the script under test
		cmd.Env = h.env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("undo.sh: %v\n%s", err, out)
		}
		if h.read(conf) != "Port 22\nPermitRootLogin no\n" || h.mode(conf) != "640" {
			t.Errorf("sshd_config after the undo: %q mode %s", h.read(conf), h.mode(conf))
		}
		fi, err := os.Stat(conf)
		if err != nil {
			t.Fatal(err)
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); !ok || st.Uid != 1 || st.Gid != 2 {
			t.Errorf("owner and group after the undo: %+v", fi.Sys())
		}
		if _, err := os.Lstat(created); err == nil {
			t.Error("the file the revert created is still there")
		}
		if h.read(stale) != "changed after the preview\n" {
			t.Error("the undo touched a file the revert did not write")
		}
		wantCalls := "systemctl daemon-reload\nsysctl -w net.ipv4.ip_forward=0\nsshd -t\nsystemctl daemon-reload\nsystemctl is-active --quiet ssh.socket\nsystemctl restart -- ssh.service\n"
		if h.calls() != wantCalls {
			t.Errorf("calls during the undo:\n%s\nwant:\n%s", h.calls(), wantCalls)
		}
		if _, err := os.Stat(dir); err == nil {
			t.Error("the trial folder is still there")
		}
		if _, err := os.Stat(h.trialDir); err == nil {
			t.Error("the empty trial folder is still there")
		}
		if _, err := os.Stat(filepath.Dir(h.trialDir)); err == nil {
			t.Error("the empty /var/lib/lemano is still there")
		}
		if l := h.leftovers(); len(l) != 0 {
			t.Errorf("temporary files left: %v", l)
		}
	})
}

// The undo reloads sshd only after sshd -t passes on the restored file.
func TestUndoDoesNotReloadSSHDThatFailsItsCheck(t *testing.T) {
	h := trialHost(t)
	owner, group := h.owner()
	conf := h.path("etc", "ssh", "sshd_config")
	confSum := h.write(conf, []byte("Port 22\n"), 0o644)
	h.apply("sh", h.trialRequest(time.Minute,
		Write{Path: conf, Content: []byte("Port 2\n"), Mode: "0644", Owner: owner, Group: group, Expect: confSum},
		Reload{Unit: "sshd.service"},
	))
	dir := filepath.Join(h.trialDir, testTrialID)
	_ = os.Remove(h.log)
	cmd := exec.CommandContext(t.Context(), "sh", filepath.Join(dir, "undo.sh")) //nolint:gosec // the script under test
	cmd.Env = append(h.env, "SSHD_RC=255")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Errorf("the undo reports success although the restored sshd configuration fails its check:\n%s", out)
	}
	if strings.Contains(h.calls(), "restart") || strings.Contains(h.calls(), "reload --") {
		t.Errorf("sshd was reloaded:\n%s", h.calls())
	}
	if _, err := os.Stat(dir); err != nil {
		t.Error("the trial folder is removed although the undo did not finish: a person needs it")
	}
	if h.read(conf) != "Port 22\n" {
		t.Error("the file is not restored")
	}
}

func TestConfirmKeepsTheChangesAndRemovesTheTrial(t *testing.T) {
	eachShell(t, func(t *testing.T, shell string) {
		h := trialHost(t)
		owner, group := h.owner()
		p := h.path("etc", "a.conf")
		s := h.write(p, []byte("a\n"), 0o644)
		h.apply(shell, h.trialRequest(time.Minute, Write{Path: p, Content: []byte("b\n"), Mode: "0644", Owner: owner, Group: group, Expect: s}))
		dir := filepath.Join(h.trialDir, testTrialID)

		// The timer is still active: confirming stops it.
		if err := os.WriteFile(h.path("timer-active"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(h.log)
		a := h.entry(shell, "lemano_w_confirm", testTrialID)
		if a.Status != Applied || a.Op != OpConfirm {
			t.Fatalf("answer: %+v", a)
		}
		if !strings.Contains(h.calls(), "systemctl stop lemano-trial-"+testTrialID+".timer") {
			t.Errorf("the timer was not stopped:\n%s", h.calls())
		}
		for _, p := range []string{dir, h.trialDir, filepath.Dir(h.trialDir)} {
			if _, err := os.Stat(p); err == nil {
				t.Errorf("%s is still there", p)
			}
		}
		if h.read(p) != "b\n" {
			t.Error("confirming reverted the change")
		}

		// A second confirmation finds nothing: the timer may have undone it.
		a = h.entry(shell, "lemano_w_confirm", testTrialID)
		if a.Status != Skipped || !strings.Contains(a.Reason, "no such trial") {
			t.Errorf("second confirmation: %+v", a)
		}
	})
}

// Confirming and the timer cannot both win.
func TestConfirmLosesToAnUndoThatHasBegun(t *testing.T) {
	h := trialHost(t)
	owner, group := h.owner()
	p := h.path("etc", "a.conf")
	s := h.write(p, []byte("a\n"), 0o644)
	h.apply("sh", h.trialRequest(time.Minute, Write{Path: p, Content: []byte("b\n"), Mode: "0644", Owner: owner, Group: group, Expect: s}))
	dir := filepath.Join(h.trialDir, testTrialID)
	if err := os.Rename(filepath.Join(dir, "pending"), filepath.Join(dir, "running")); err != nil {
		t.Fatal(err)
	}
	a := h.entry("sh", "lemano_w_confirm", testTrialID)
	if a.Status != Skipped || !strings.Contains(a.Reason, "undo of the trial has begun") {
		t.Errorf("answer: %+v", a)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Error("the folder of a running undo was removed")
	}
	// And an undo that finds the marker gone does nothing.
	if err := os.Rename(filepath.Join(dir, "running"), filepath.Join(dir, "confirmed")); err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(t.Context(), "sh", filepath.Join(dir, "undo.sh")).CombinedOutput() //nolint:gosec // the script under test
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if h.read(p) != "b\n" {
		t.Error("the undo ran after the trial was confirmed")
	}
}

func TestUndoNow(t *testing.T) {
	h := trialHost(t)
	owner, group := h.owner()
	p := h.path("etc", "a.conf")
	s := h.write(p, []byte("a\n"), 0o644)
	h.apply("sh", h.trialRequest(time.Minute, Write{Path: p, Content: []byte("b\n"), Mode: "0644", Owner: owner, Group: group, Expect: s}))
	a := h.entry("sh", "lemano_w_undo", testTrialID)
	if a.Status != Applied || a.Op != OpUndo {
		t.Fatalf("answer: %+v", a)
	}
	if h.read(p) != "a\n" {
		t.Error("not undone")
	}
	if _, err := os.Stat(filepath.Join(h.trialDir, testTrialID)); err == nil {
		t.Error("the trial folder is still there")
	}
	if a := h.entry("sh", "lemano_w_undo", testTrialID); a.Status != Skipped {
		t.Errorf("a second undo: %+v", a)
	}
}

// Without systemd, at holds the undo; without either the trial is refused
// and nothing at all is written.
func TestTrialWithAtAndWithoutAnyTimer(t *testing.T) {
	h := trialHost(t)
	if _, err := exec.LookPath("at"); err == nil {
		t.Skip("at is installed on this machine")
	}
	if err := os.RemoveAll(h.systemdDir); err != nil {
		t.Fatal(err)
	}
	owner, group := h.owner()
	p := h.path("etc", "a.conf")
	s := h.write(p, []byte("a\n"), 0o644)
	req := h.trialRequest(90*time.Second, Write{Path: p, Content: []byte("b\n"), Mode: "0644", Owner: owner, Group: group, Expect: s}, Reload{Unit: "x.service"})

	res := h.apply("sh", req)
	if a := res.Answers[0]; a.Op != OpTrial || a.Status != Failed || !strings.Contains(a.Reason, "needs a timer on the host") {
		t.Errorf("trial answer: %+v", a)
	}
	for _, a := range res.Answers[1:] {
		if a.Status != Skipped || !strings.Contains(a.Reason, "trial could not be armed") {
			t.Errorf("answer: %+v", a)
		}
	}
	if h.read(p) != "a\n" {
		t.Error("a file was written although the trial could not be armed")
	}
	if _, err := os.Stat(filepath.Join(h.trialDir, testTrialID)); err == nil {
		t.Error("a half-made trial folder is left")
	}

	// With at and a running atd, the job holds the undo.
	h.fake("at", `cat >"$CALLS.job"; printf 'args %s\n' "$*" >>"$CALLS"; echo "job 7 at Tue Oct 27 12:00:00 2026" >&2`)
	h.fake("atrm", `printf 'atrm %s\n' "$*" >>"$CALLS"`)
	h.fake("atq", `echo "7	Tue Oct 27 12:00:00 2026 a root"`)
	sleep := realTool(t, "sleep")
	atd := filepath.Join(h.bin, "atd")
	if err := os.Symlink(sleep, atd); err != nil {
		t.Fatal(err)
	}
	// comm is the name of the executable: copy it, a link would show sleep.
	if err := os.Remove(atd); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(sleep) //nolint:gosec // a system tool
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(atd, b, 0o755); err != nil { //nolint:gosec // a test copy of a system tool
		t.Fatal(err)
	}
	proc := exec.CommandContext(t.Context(), atd, "60") //nolint:gosec // the copy made above
	if err := proc.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proc.Process.Kill(); _ = proc.Wait() })

	res = h.apply("sh", req)
	if a := res.Answers[0]; a.Status != Applied {
		t.Fatalf("trial answer with at: %+v", a)
	}
	dir := filepath.Join(h.trialDir, testTrialID)
	if h.read(h.log+".job") != "/bin/sh '"+dir+"/undo.sh'\n" || !strings.Contains(h.calls(), "args now + 3 minutes") {
		t.Errorf("at job %q, calls %q", h.read(h.log+".job"), h.calls())
	}
	if strings.TrimSpace(h.read(filepath.Join(dir, "atjob"))) != "7" {
		t.Error("the job number was not kept")
	}
	a := h.entry("sh", "lemano_w_confirm", testTrialID)
	if a.Status != Applied || !strings.Contains(h.calls(), "atrm 7") {
		t.Errorf("confirm: %+v, calls %q", a, h.calls())
	}
}

// Without root there is no trial and no sysctl, but the files the login
// account owns can be written.
func TestWithoutRoot(t *testing.T) {
	h := newHost(t)
	h.becomeUser()
	owner, group := h.owner()
	p := h.path("etc", "a.conf")
	s := h.write(p, []byte("a\n"), 0o644)
	if h.asUser != 0 {
		if err := os.Chown(p, h.asUser, h.asUser); err != nil {
			t.Fatal(err)
		}
	}
	write := Write{Path: p, Content: []byte("b\n"), Mode: "0644", Owner: owner, Group: group, Expect: s}
	res := h.apply("sh", h.trialRequest(time.Minute, write, Sysctl{Key: "net.ipv4.ip_forward", Value: "1"}))
	if a := res.Answers[0]; a.Status != Failed || a.Reason != "a trial needs root" {
		t.Errorf("trial: %+v", a)
	}
	for _, a := range res.Answers[1:] {
		if a.Status != Skipped {
			t.Errorf("%+v", a)
		}
	}
	if h.read(p) != "a\n" {
		t.Error("written without the trial")
	}
	if _, err := os.Stat(h.trialDir); err == nil {
		t.Error("a trial folder was made without root")
	}

	// No trial asked: the file is written, the key is not.
	res = h.apply("sh", h.request(write, Sysctl{Key: "net.ipv4.ip_forward", Value: "1"}))
	if a := res.Answers[0]; a.Status != Applied {
		t.Errorf("write: %+v", a)
	}
	if a := res.Answers[1]; a.Status != Skipped || a.Reason != "needs root" {
		t.Errorf("sysctl: %+v", a)
	}
}

func TestTrialIDInUse(t *testing.T) {
	h := trialHost(t)
	owner, group := h.owner()
	p := h.path("etc", "a.conf")
	s := h.write(p, []byte("a\n"), 0o644)
	if err := os.MkdirAll(filepath.Join(h.trialDir, testTrialID), 0o700); err != nil {
		t.Fatal(err)
	}
	res := h.apply("sh", h.trialRequest(time.Minute, Write{Path: p, Content: []byte("b\n"), Mode: "0644", Owner: owner, Group: group, Expect: s}))
	if a := res.Answers[0]; a.Status != Failed || a.Reason != "a trial with this ID exists" {
		t.Errorf("answer: %+v", a)
	}
	if _, err := os.Stat(filepath.Join(h.trialDir, testTrialID)); err != nil {
		t.Error("the folder of the other trial was removed")
	}
}
