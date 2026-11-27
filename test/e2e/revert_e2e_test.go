// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/connector/ssh"
	"github.com/opafra/lemano/internal/writestep"
)

// The revert tests run the write step on hosts of their own, which lab/up.sh
// starts new every time and no other test uses: a revert changes files,
// sysctl values and, in a trial, the sshd configuration. They send the
// step's script through the connector, as the engine does, and look at the
// host as root with a second connection.

// revertDir is the folder the scenarios create on a revert host.
const revertDir = "/etc/lemano-revert-test"

// revertLab holds the addresses of the revert hosts.
type revertLab struct {
	addr  map[string]string
	state string
}

func newRevertLab(t *testing.T) revertLab {
	t.Helper()
	state := stateDir(t)
	f, err := os.Open(filepath.Join(state, "revert", "addresses")) //nolint:gosec // the lab state the person running the tests names
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("the lab has no revert hosts: restart it with `make lab-up`")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	l := revertLab{addr: map[string]string{}, state: state}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		name, addr, _ := strings.Cut(sc.Text(), "=")
		l.addr[name] = addr
		hostAddrs.Store(containerAddrKey(addr), name)
	}
	return l
}

// revertHost is one revert host and a way to reach it.
type revertHost struct {
	t      *testing.T
	name   string
	target connector.Target
	conn   *ssh.Connector
	// unit is the name of the sshd service on this family.
	unit string
}

// host describes how to reach the revert host called name. change adjusts
// the target (a jump host, a sudo password).
func (l revertLab) host(t *testing.T, name string, change func(*connector.Target)) *revertHost {
	t.Helper()
	needLease(t, name, true)
	addr, ok := l.addr[name]
	if !ok && name == hostRevertUbuntu {
		t.Skip("the lab has no revert-ubuntu-26-04: its systemd needs a Docker daemon on cgroup v2")
	}
	if !ok {
		t.Fatalf("lab/.state/revert/addresses has no %s", name)
	}
	key := privateKeyCopy(t, "file:"+filepath.Join(l.state, "id_ed25519"))
	target := connector.Target{
		Name: name, Host: addr, Port: 22, User: "lemano", Credential: key,
		Timeouts: connector.Timeouts{Connect: 20 * time.Second, Command: time.Minute, Pass: 3 * time.Minute},
	}
	if change != nil {
		change(&target)
	}
	c, err := ssh.New(ssh.Config{
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"), AcceptNewHostKey: true,
		Passwords: connector.NewPasswords(nil, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	h := &revertHost{t: t, name: name, target: target, conn: c, unit: "ssh.service"}
	if name == hostRevertRocky {
		h.unit = "sshd.service"
	}
	return h
}

// with returns the host bound to t, the test of the goroutine that uses it.
func (h *revertHost) with(t *testing.T) *revertHost {
	c := *h
	c.t = t
	return &c
}

func (h *revertHost) open(ctx context.Context) (connector.Session, error) {
	return h.conn.Open(ctx, h.target)
}

// rootCtx runs a script as root and returns its standard output.
func (h *revertHost) rootCtx(ctx context.Context, script string) (string, error) {
	// sshd refuses connections for a moment while it reloads, which a
	// reload in a scenario causes. Only that is retried.
	var s connector.Session
	var err error
	for attempt := 0; ; attempt++ {
		s, err = h.open(ctx)
		if err == nil || !errors.Is(err, connector.ErrUnreachable) || attempt >= 10 {
			break
		}
		time.Sleep(time.Second)
	}
	if err != nil {
		return "", err
	}
	defer func() { _ = s.Close() }()
	var out strings.Builder
	res, err := s.Run(ctx, connector.Request{Script: []byte("set -eu\n" + script), Sudo: connector.SudoRequired, Stdout: &out})
	if err != nil {
		return "", err
	}
	if res.ExitStatus != 0 {
		return out.String(), fmt.Errorf("script exited with status %d; stderr: %q", res.ExitStatus, res.Stderr)
	}
	return out.String(), nil
}

// root runs a script as root and fails the test if it does not succeed.
func (h *revertHost) root(script string) string {
	h.t.Helper()
	out, err := h.rootCtx(h.t.Context(), script)
	if err != nil {
		h.t.Fatalf("%s: %v", h.name, err)
	}
	return out
}

// cleanup runs a script as root when the test ends. A host that cannot be
// put right is a failure: the tests after this one would run against it.
func (h *revertHost) cleanup(script string) {
	h.t.Helper()
	needLease(h.t, h.name, true)
	h.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := h.rootCtx(ctx, script); err != nil {
			h.t.Errorf("clean up %s: %v", h.name, err)
		}
	})
}

// apply sends a request through the connector, as the engine does.
func (h *revertHost) apply(req writestep.Request) *writestep.Result {
	h.t.Helper()
	res, err := h.tryApply(h.t.Context(), req)
	if err != nil {
		h.t.Fatalf("%s: %v", h.name, err)
	}
	return res
}

func (h *revertHost) tryApply(ctx context.Context, req writestep.Request) (*writestep.Result, error) {
	s, err := h.open(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = s.Close() }()
	return writestep.Run(ctx, s, req, connector.SudoRequired)
}

// sha returns the SHA-256 the host computes for a file.
func (h *revertHost) sha(path string) string {
	h.t.Helper()
	return strings.Fields(h.root("sha256sum " + path))[0]
}

// stat returns "owner:group mode" of a file.
func (h *revertHost) stat(path string) string {
	h.t.Helper()
	return strings.TrimSpace(h.root("stat -c '%U:%G %a' " + path))
}

// content returns a file's content.
func (h *revertHost) content(path string) string {
	h.t.Helper()
	return h.root("cat " + path)
}

func hexSum(s string) string {
	d := sha256.Sum256([]byte(s))
	return hex.EncodeToString(d[:])
}

func expectAnswer(t *testing.T, res *writestep.Result, i int, status writestep.Status, reasonPart string) {
	t.Helper()
	a := res.Answers[i]
	if a.Status != status || !strings.Contains(a.Reason, reasonPart) {
		t.Errorf("answer %d (%s %s): %s %q; want %s mentioning %q", i, a.Op, a.Subject, a.Status, a.Reason, status, reasonPart)
	}
}

// noLeftovers fails the test if a temporary file of the step is left in the
// folder.
func (h *revertHost) noLeftovers(dir string) {
	h.t.Helper()
	if out := strings.TrimSpace(h.root("find " + dir + " -name '.lemano-*' | head")); out != "" {
		h.t.Errorf("temporary files left on %s: %s", h.name, out)
	}
}

// trialLeftovers lists what a trial leaves on the host: the folder, the
// timer and the service, and the unit that undoes it at boot with its link.
func (h *revertHost) trialLeftovers() string {
	h.t.Helper()
	return strings.TrimSpace(h.root(`if [ -e /var/lib/lemano ]; then echo "folder: $(ls -A /var/lib/lemano | tr '\n' ' ')"; fi
systemctl list-units --all --plain --no-legend 'lemano-trial-*' | cat
ls /etc/systemd/system/lemano-trial-* /etc/systemd/system/*.wants/lemano-trial-* 2>/dev/null | cat`))
}

// TestRevertDebian, TestRevertRocky and TestRevertUbuntu run the same
// scenarios on the two families, and on Ubuntu 26.04, whose sudo is
// sudo-rs.
func TestRevertDebian(t *testing.T) {
	t.Parallel()
	leaseExclusive(t, hostRevertDebian)
	runRevertScenarios(t, newRevertLab(t).host(t, hostRevertDebian, nil))
}

func TestRevertUbuntu(t *testing.T) {
	t.Parallel()
	leaseExclusive(t, hostRevertUbuntu)
	runRevertScenarios(t, newRevertLab(t).host(t, hostRevertUbuntu, nil))
}

func TestRevertRocky(t *testing.T) {
	t.Parallel()
	leaseExclusive(t, hostRevertRocky)
	runRevertScenarios(t, newRevertLab(t).host(t, hostRevertRocky, nil))
}

func runRevertScenarios(t *testing.T, h *revertHost) {
	h.root("rm -rf " + revertDir + " /etc/sudoers.d/90-lemano-revert-test && mkdir -p " + revertDir)
	h.cleanup("rm -rf " + revertDir + " /etc/sudoers.d/90-lemano-revert-test /usr/local/sbin/restorecon /usr/local/sbin/selinuxenabled /tmp/restorecon.calls")
	t.Run("files", func(t *testing.T) { revertFiles(t, h) })
	t.Run("validators", func(t *testing.T) { revertValidators(t, h) })
	t.Run("sysctl", func(t *testing.T) { revertSysctl(t, h) })
	t.Run("selinux", func(t *testing.T) { revertSELinux(t, h) })
	t.Run("trial confirmed", func(t *testing.T) { revertTrialConfirmed(t, h) })
	t.Run("trial undone by the timer", func(t *testing.T) { revertTrialUndone(t, h) })
	t.Run("trial undone at boot", func(t *testing.T) { revertTrialBootUnit(t, h) })
}

// A world-readable file and a mode-600 file are put back with their owner,
// group and mode; a deleted file is recreated; an added file is deleted; a
// file that changed after the preview is refused while the others are
// written.
func revertFiles(t *testing.T, h *revertHost) {
	h = h.with(t)
	h.root(fmt.Sprintf(`cd %s
printf 'public v1\n' >pub.conf; chmod 0644 pub.conf; chown root:root pub.conf
printf 'secret v1\n' >secret.conf; chmod 0600 secret.conf; chown daemon:daemon secret.conf
printf 'stale v1\n' >stale.conf; chmod 0644 stale.conf
printf 'other v1\n' >other.conf; chmod 0644 other.conf
printf 'added by hand\n' >added.conf`, revertDir))
	// The drift the revert undoes.
	pubDrift, secretDrift := "public DRIFT\n", "secret DRIFT\n"
	h.root(fmt.Sprintf(`cd %s
printf '%%s' 'public DRIFT
' >pub.conf; chmod 0666 pub.conf; chown lemano:lemano pub.conf
printf '%%s' 'secret DRIFT
' >secret.conf; chmod 0644 secret.conf; chown root:root secret.conf`, revertDir))
	staleSum := h.sha(revertDir + "/stale.conf")
	otherSum := h.sha(revertDir + "/other.conf")
	addedSum := h.sha(revertDir + "/added.conf")
	// Someone edits stale.conf after the preview.
	h.root("printf 'edited behind the preview\\n' >" + revertDir + "/stale.conf")

	res := h.apply(writestep.Request{Changes: []writestep.Change{
		writestep.Write{Path: revertDir + "/pub.conf", Content: []byte("public v1\n"), Mode: "0644", Owner: "root", Group: "root", Expect: hexSum(pubDrift)},
		writestep.Write{Path: revertDir + "/secret.conf", Content: []byte("secret v1\n"), Mode: "0600", Owner: "daemon", Group: "daemon", Expect: hexSum(secretDrift)},
		writestep.Write{Path: revertDir + "/gone.conf", Content: []byte("recreated\n"), Mode: "0640", Owner: "root", Group: "daemon", Expect: writestep.Absent},
		writestep.Delete{Path: revertDir + "/added.conf", Expect: addedSum},
		writestep.Write{Path: revertDir + "/stale.conf", Content: []byte("stale v1\n"), Mode: "0644", Owner: "root", Group: "root", Expect: staleSum},
		writestep.Write{Path: revertDir + "/other.conf", Content: []byte("other v2\n"), Mode: "0644", Owner: "root", Group: "root", Expect: otherSum},
	}})
	for i, want := range []struct {
		status writestep.Status
		reason string
	}{
		{writestep.Applied, ""}, {writestep.Applied, ""}, {writestep.Applied, ""}, {writestep.Applied, ""},
		{writestep.Skipped, "changed since the preview"}, {writestep.Applied, ""},
	} {
		expectAnswer(t, res, i, want.status, want.reason)
	}
	for _, c := range []struct{ file, owner, content string }{
		{"pub.conf", "root:root 644", "public v1\n"},
		{"secret.conf", "daemon:daemon 600", "secret v1\n"},
		{"gone.conf", "root:daemon 640", "recreated\n"},
		{"other.conf", "root:root 644", "other v2\n"},
	} {
		if got := h.stat(revertDir + "/" + c.file); got != c.owner {
			t.Errorf("%s: owner and mode %q, want %q", c.file, got, c.owner)
		}
		if got := h.content(revertDir + "/" + c.file); got != c.content {
			t.Errorf("%s: content %q, want %q", c.file, got, c.content)
		}
	}
	if a := res.Answers[0]; a.SHA256 != hexSum("public v1\n") {
		t.Errorf("reported SHA-256 %s", a.SHA256)
	}
	if out := h.root("test -e " + revertDir + "/added.conf && echo present || echo gone"); strings.TrimSpace(out) != "gone" {
		t.Error("the added file is still there")
	}
	if got := h.content(revertDir + "/stale.conf"); got != "edited behind the preview\n" {
		t.Errorf("the stale file was overwritten: %q", got)
	}
	h.noLeftovers(revertDir)
}

// A validator that refuses the new file leaves the live one untouched; one
// that accepts lets it in.
func revertValidators(t *testing.T, h *revertHost) {
	h = h.with(t)
	live := revertDir + "/sshd_test_config"
	h.root("printf 'Port 22\\n' >" + live + " && chmod 0600 " + live)
	liveSum := h.sha(live)

	res := h.apply(writestep.Request{Changes: []writestep.Change{
		writestep.Write{Path: live, Content: []byte("ThisIsNotAnSshdOption yes\n"), Mode: "0600", Owner: "root", Group: "root", Expect: liveSum, Validator: writestep.ValidatorSSHD},
	}})
	expectAnswer(t, res, 0, writestep.Failed, "sshd validator refused the file")
	if strings.Contains(res.Answers[0].Reason, "ThisIsNot") {
		t.Errorf("the validator's words reached the answer: %q", res.Answers[0].Reason)
	}
	if got := h.content(live); got != "Port 22\n" {
		t.Errorf("a refused file replaced the live one: %q", got)
	}

	res = h.apply(writestep.Request{Changes: []writestep.Change{
		writestep.Write{Path: live, Content: []byte("Port 2222\n"), Mode: "0600", Owner: "root", Group: "root", Expect: liveSum, Validator: writestep.ValidatorSSHD},
	}})
	expectAnswer(t, res, 0, writestep.Applied, "")
	if got := h.content(live); got != "Port 2222\n" {
		t.Errorf("an accepted file was not written: %q", got)
	}

	sudoers := "/etc/sudoers.d/90-lemano-revert-test"
	res = h.apply(writestep.Request{Changes: []writestep.Change{
		writestep.Write{Path: sudoers, Content: []byte("this is not a sudoers file\n"), Mode: "0440", Owner: "root", Group: "root", Expect: writestep.Absent, Validator: writestep.ValidatorSudoers},
	}})
	expectAnswer(t, res, 0, writestep.Failed, "sudoers validator refused the file")
	if out := h.root("test -e " + sudoers + " && echo present || echo absent"); strings.TrimSpace(out) != "absent" {
		t.Error("a refused sudoers file was written")
	}
	res = h.apply(writestep.Request{Changes: []writestep.Change{
		writestep.Write{Path: sudoers, Content: []byte("Defaults:nobody !lecture\n"), Mode: "0440", Owner: "root", Group: "root", Expect: writestep.Absent, Validator: writestep.ValidatorSudoers},
	}})
	expectAnswer(t, res, 0, writestep.Applied, "")
	if got := h.stat(sudoers); got != "root:root 440" {
		t.Errorf("sudoers file: %s", got)
	}
	h.noLeftovers(revertDir)
	h.noLeftovers("/etc/sudoers.d")
}

// A sysctl value is set live. net.ipv4.ip_forward belongs to the host's own
// network namespace, so the lab's Docker host is not touched.
func revertSysctl(t *testing.T, h *revertHost) {
	h = h.with(t)
	const key = "net.ipv4.ip_forward"
	was := strings.TrimSpace(h.root("sysctl -n " + key))
	want := "1"
	if was == "1" {
		want = "0"
	}
	h.cleanup("sysctl -w " + key + "=" + was)
	res := h.apply(writestep.Request{Changes: []writestep.Change{writestep.Sysctl{Key: key, Value: want}}})
	expectAnswer(t, res, 0, writestep.Applied, "")
	if got := strings.TrimSpace(h.root("sysctl -n " + key)); got != want {
		t.Errorf("%s = %s, want %s", key, got, want)
	}
	res = h.apply(writestep.Request{Changes: []writestep.Change{writestep.Sysctl{Key: "no.such.key.at.all", Value: "1"}}})
	expectAnswer(t, res, 0, writestep.Failed, "sysctl -w refused the value")
}

// The labs have no SELinux, so restorecon is tested against a fake that
// records its calls; the real one is for the virtual machine suite.
func revertSELinux(t *testing.T, h *revertHost) {
	h = h.with(t)
	h.root(`mkdir -p /usr/local/sbin
cat >/usr/local/sbin/selinuxenabled <<'EOF'
#!/bin/sh
exit 0
EOF
cat >/usr/local/sbin/restorecon <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >>/tmp/restorecon.calls
EOF
chmod 0755 /usr/local/sbin/selinuxenabled /usr/local/sbin/restorecon`)
	h.cleanup("rm -f /usr/local/sbin/restorecon /usr/local/sbin/selinuxenabled /tmp/restorecon.calls")
	p := revertDir + "/labelled.conf"
	res := h.apply(writestep.Request{Changes: []writestep.Change{
		writestep.Write{Path: p, Content: []byte("x\n"), Mode: "0644", Owner: "root", Group: "root", Expect: writestep.Absent},
	}})
	expectAnswer(t, res, 0, writestep.Applied, "")
	if got := strings.TrimSpace(h.root("cat /tmp/restorecon.calls")); got != "-- "+p {
		t.Errorf("restorecon calls: %q", got)
	}
}

// A trial that is confirmed leaves nothing on the host.
func revertTrialConfirmed(t *testing.T, h *revertHost) {
	h = h.with(t)
	p := revertDir + "/trial-confirmed.conf"
	h.root("printf 'before\\n' >" + p + " && chmod 0644 " + p)
	id, err := writestep.NewTrialID()
	if err != nil {
		t.Fatal(err)
	}
	res := h.apply(writestep.Request{
		Trial: &writestep.Trial{ID: id, Window: 5 * time.Minute},
		Changes: []writestep.Change{
			writestep.Write{Path: p, Content: []byte("after\n"), Mode: "0644", Owner: "root", Group: "root", Expect: h.sha(p)},
		},
	})
	expectAnswer(t, res, 0, writestep.Applied, "")
	expectAnswer(t, res, 1, writestep.Applied, "")

	// While it waits: a root-only folder with the old file, an undo script
	// and a timer.
	dir := "/var/lib/lemano/trial/" + id
	if got := strings.TrimSpace(h.root("stat -c '%U:%G %a' " + dir + " /var/lib/lemano/trial")); got != "root:root 700\nroot:root 700" {
		t.Errorf("trial folder modes: %q", got)
	}
	if got := h.content(dir + "/e1.data"); got != "before\n" {
		t.Errorf("the saved copy: %q", got)
	}
	if got := strings.TrimSpace(h.root("systemctl is-active lemano-trial-" + id + ".timer")); got != "active" {
		t.Errorf("the timer is %q", got)
	}
	// And the unit that undoes it at boot, which a reboot does not remove.
	boot := "lemano-trial-boot-" + id + ".service"
	if got := strings.TrimSpace(h.root("systemctl is-enabled " + boot)); got != "enabled" {
		t.Errorf("the boot unit is %q", got)
	}
	if got := strings.TrimSpace(h.root("stat -c '%U:%G %a' /etc/systemd/system/" + boot)); got != "root:root 644" {
		t.Errorf("the boot unit file: %q", got)
	}
	before := h.root("systemctl show -p Before --value " + boot)
	// Debian's sshd.service is an alias of ssh.service and shows under that name.
	for _, u := range []string{"sysinit.target", "systemd-sysctl.service", h.unit, "ssh.socket", "sshd.socket",
		"ufw.service", "nftables.service", "firewalld.service", "netfilter-persistent.service", "iptables.service", "ip6tables.service"} {
		if !strings.Contains(" "+strings.TrimSpace(before)+" ", " "+u+" ") {
			t.Errorf("the boot unit is not ordered before %s: %q", u, before)
		}
	}

	s, err := h.open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	a, err := writestep.Confirm(t.Context(), s, id, connector.SudoRequired)
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != writestep.Applied {
		t.Fatalf("confirm: %+v", a)
	}
	if left := h.trialLeftovers(); left != "" {
		t.Errorf("a confirmed trial left: %q", left)
	}
	if got := h.content(p); got != "after\n" {
		t.Errorf("confirming undid the change: %q", got)
	}
	// Confirming twice is not an error but says the trial is gone.
	a, err = writestep.Confirm(t.Context(), s, id, connector.SudoRequired)
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != writestep.Skipped {
		t.Errorf("second confirm: %+v", a)
	}
}

// A trial that nobody confirms is undone by the host's own timer: files,
// the created file, the sysctl value and the reload.
func revertTrialUndone(t *testing.T, h *revertHost) {
	h = h.with(t)
	old, created := revertDir+"/trial-undone.conf", revertDir+"/trial-created.conf"
	const key = "net.ipv4.conf.default.forwarding"
	h.root("printf 'before\\n' >" + old + " && chmod 0640 " + old + " && chown daemon:daemon " + old)
	was := strings.TrimSpace(h.root("sysctl -n " + key))
	want := "1"
	if was == "1" {
		want = "0"
	}
	h.cleanup("sysctl -w " + key + "=" + was)
	id, err := writestep.NewTrialID()
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	res := h.apply(writestep.Request{
		Trial: &writestep.Trial{ID: id, Window: 8 * time.Second},
		Changes: []writestep.Change{
			writestep.Write{Path: old, Content: []byte("after\n"), Mode: "0600", Owner: "root", Group: "root", Expect: h.sha(old)},
			writestep.Write{Path: created, Content: []byte("new\n"), Mode: "0644", Owner: "root", Group: "root", Expect: writestep.Absent},
			writestep.Sysctl{Key: key, Value: want},
			writestep.Reload{Unit: h.unit},
		},
	})
	for i := range res.Answers {
		expectAnswer(t, res, i, writestep.Applied, "")
	}
	// The written content can only be seen while the window is open: on a
	// loaded machine the write and the reload can outlast it, and the
	// timer has already put the old content back. The answers above say
	// it was written either way, and the undo is checked below.
	if got := h.content(old); got != "after\n" && time.Since(start) < 7*time.Second {
		t.Fatalf("not written: %q", got)
	}

	// Within the window and a margin the host undoes it by itself.
	deadline := start.Add(8*time.Second + 45*time.Second)
	for {
		out := h.root(fmt.Sprintf("cat %s; test -e %s && echo created || echo absent", old, created))
		if out == "before\nabsent\n" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the timer did not undo the trial in time; the host has %q", out)
		}
		time.Sleep(time.Second)
	}
	if took := time.Since(start); took < 6*time.Second {
		t.Errorf("undone after %s, before the window of 8s", took)
	}
	if got := h.stat(old); got != "daemon:daemon 640" {
		t.Errorf("owner, group and mode after the undo: %s", got)
	}
	if got := strings.TrimSpace(h.root("sysctl -n " + key)); got != was {
		t.Errorf("%s = %s after the undo, want %s", key, got, was)
	}
	if left := h.trialLeftovers(); left != "" {
		t.Errorf("an undone trial left: %q", left)
	}
	if failed := strings.TrimSpace(h.root("systemctl list-units --all --failed --plain --no-legend 'lemano-trial-*' | cat")); failed != "" {
		t.Errorf("a failed trial unit: %s", failed)
	}
	// A confirmation that comes too late is told so.
	s, err := h.open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	a, err := writestep.Confirm(t.Context(), s, id, connector.SudoRequired)
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != writestep.Skipped || !strings.Contains(a.Reason, "undone by the timer") {
		t.Errorf("late confirm: %+v", a)
	}
	h.noLeftovers(revertDir)
}

// TestRevertThroughTheBastion writes on a host that only the bastion
// reaches, with the bastion's key pinned like the host's.
func TestRevertThroughTheBastion(t *testing.T) {
	t.Parallel()
	leaseExclusive(t, hostRevertInner)
	l := newRevertLab(t)
	bastion := newJumpLab(t).bastion
	h := l.host(t, hostRevertInner, func(tg *connector.Target) { tg.ProxyJump = "lemano@" + bastion })
	h.root("rm -rf " + revertDir + " && mkdir -p " + revertDir)
	h.cleanup("rm -rf " + revertDir)
	p := revertDir + "/through.conf"
	res := h.apply(writestep.Request{Changes: []writestep.Change{
		writestep.Write{Path: p, Content: []byte("via the bastion\n"), Mode: "0644", Owner: "root", Group: "root", Expect: writestep.Absent},
	}})
	expectAnswer(t, res, 0, writestep.Applied, "")
	if got := h.content(p); got != "via the bastion\n" {
		t.Errorf("content %q", got)
	}
}

// TestRevertWithSudoPassword writes under sudo with a password, on a host
// whose only sudo rule asks for one.
func TestRevertWithSudoPassword(t *testing.T) {
	t.Parallel()
	leaseExclusive(t, hostRevertPassword)
	l := newRevertLab(t)
	pw, err := os.ReadFile(filepath.Join(l.state, "revert", "password"))
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("the lab has no revert password host: restart it with `make lab-up`")
	}
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "sudo-password")
	if err := os.WriteFile(file, []byte(strings.TrimSpace(string(pw))+"\n"), 0o600); err != nil { //nolint:gosec // a file in the test's own folder
		t.Fatal(err)
	}
	h := l.host(t, hostRevertPassword, func(tg *connector.Target) { tg.SudoPassword = "file:" + file })
	h.root("rm -rf " + revertDir + " && mkdir -p " + revertDir)
	h.cleanup("rm -rf " + revertDir)
	p := revertDir + "/pw.conf"

	s, err := h.open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	res, err := writestep.Run(t.Context(), s, writestep.Request{Changes: []writestep.Change{
		writestep.Write{Path: p, Content: []byte("written under a sudo password\n"), Mode: "0600", Owner: "root", Group: "root", Expect: writestep.Absent},
	}}, connector.SudoRequired)
	if err != nil {
		t.Fatal(err)
	}
	expectAnswer(t, res, 0, writestep.Applied, "")
	if _, sudo := s.(connector.AuthReporter).PasswordsUsed(); !sudo {
		t.Error("the write did not go through the sudo password")
	}
	if got := h.content(p); got != "written under a sudo password\n" {
		t.Errorf("content %q", got)
	}

	// A trial armed under the sudo password is confirmed in a later run,
	// after sudo -K cleared the cached password: the timer, a root job of
	// the host, does not depend on it.
	id, err := writestep.NewTrialID()
	if err != nil {
		t.Fatal(err)
	}
	res, err = writestep.Run(t.Context(), s, writestep.Request{
		Trial: &writestep.Trial{ID: id, Window: 5 * time.Minute},
		Changes: []writestep.Change{
			writestep.Write{Path: p, Content: []byte("trial\n"), Mode: "0600", Owner: "root", Group: "root", Expect: hexSum("written under a sudo password\n")},
		},
	}, connector.SudoRequired)
	if err != nil {
		t.Fatal(err)
	}
	expectAnswer(t, res, 0, writestep.Applied, "")
	expectAnswer(t, res, 1, writestep.Applied, "")
	if got := strings.TrimSpace(h.root("systemctl is-active lemano-trial-" + id + ".timer")); got != "active" {
		t.Errorf("the timer is %q", got)
	}
	a, err := writestep.Confirm(t.Context(), s, id, connector.SudoRequired)
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != writestep.Applied {
		t.Errorf("confirm: %+v", a)
	}
	if left := h.trialLeftovers(); left != "" {
		t.Errorf("a confirmed trial left: %q", left)
	}
}

// TestRevertTrialLockout is the case a trial exists for: the new sshd
// configuration refuses the login, the engine cannot reach the host, and
// the host undoes the change by itself within the window. It runs on a host
// no other test uses, since a failed undo would leave it unreachable.
func TestRevertTrialLockout(t *testing.T) {
	t.Parallel()
	leaseExclusive(t, hostRevertLockout)
	h := newRevertLab(t).host(t, hostRevertLockout, nil)
	const lock = "/etc/ssh/sshd_config.d/00-lemano-revert-lock.conf"
	// Make sure the host is reachable before the test starts.
	h.root("true")
	id, err := writestep.NewTrialID()
	if err != nil {
		t.Fatal(err)
	}
	const window = 25 * time.Second
	start := time.Now()
	res := h.apply(writestep.Request{
		Trial: &writestep.Trial{ID: id, Window: window},
		Changes: []writestep.Change{
			writestep.Write{Path: lock, Content: []byte("DenyUsers lemano\n"), Mode: "0644", Owner: "root", Group: "root", Expect: writestep.Absent, Validator: writestep.ValidatorSSHD},
			writestep.Reload{Unit: "ssh.service"},
		},
	})
	for i := range res.Answers {
		expectAnswer(t, res, i, writestep.Applied, "")
	}

	// The fresh login the engine makes now fails: this is the lockout.
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if s, err := h.open(ctx); err == nil {
		_ = s.Close()
		t.Fatal("a fresh login worked although the new configuration denies the user")
	}
	if time.Since(start) >= window {
		t.Skip("the machine was too slow: the window ended before the lockout could be seen")
	}

	// The host's timer puts the configuration back and reloads sshd.
	deadline := start.Add(window + 60*time.Second)
	for {
		out, err := h.rootCtx(t.Context(), "test -e "+lock+" && echo present || echo absent")
		if err == nil && strings.TrimSpace(out) == "absent" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the host did not undo the lockout in time (last answer %q, error %v)", out, err)
		}
		time.Sleep(2 * time.Second)
	}
	if left := h.trialLeftovers(); left != "" {
		t.Errorf("the undone trial left: %q", left)
	}
}

// A trial whose machine restarted before the window ended is undone by its
// boot unit. The lab cannot reboot, so the reboot is made by hand: the
// transient timer goes (it does not survive one) and the unit is started
// as systemd does at boot. The virtual machine suite does the real reboot.
func revertTrialBootUnit(t *testing.T, h *revertHost) {
	h = h.with(t)
	old, created := revertDir+"/trial-boot.conf", revertDir+"/trial-boot-created.conf"
	h.root("printf 'before\\n' >" + old + " && chmod 0640 " + old + " && chown daemon:daemon " + old)
	id, err := writestep.NewTrialID()
	if err != nil {
		t.Fatal(err)
	}
	// Whatever happens, the unit and the folder do not outlive the test.
	h.cleanup("systemctl stop lemano-trial-" + id + ".timer lemano-trial-boot-" + id + ".service 2>/dev/null || true; rm -f /etc/systemd/system/lemano-trial-boot-" + id + ".service /etc/systemd/system/*.wants/lemano-trial-boot-" + id + ".service; systemctl daemon-reload; rm -rf /var/lib/lemano/trial/" + id + "; rmdir /var/lib/lemano/trial /var/lib/lemano 2>/dev/null || true")
	res := h.apply(writestep.Request{
		Trial: &writestep.Trial{ID: id, Window: 30 * time.Minute},
		Changes: []writestep.Change{
			writestep.Write{Path: old, Content: []byte("after\n"), Mode: "0600", Owner: "root", Group: "root", Expect: h.sha(old)},
			writestep.Write{Path: created, Content: []byte("new\n"), Mode: "0644", Owner: "root", Group: "root", Expect: writestep.Absent},
		},
	})
	for i := range res.Answers {
		expectAnswer(t, res, i, writestep.Applied, "")
	}
	boot := "lemano-trial-boot-" + id + ".service"
	if got := h.content(old); got != "after\n" {
		t.Fatalf("not written: %q", got)
	}

	// The reboot: nothing of /run is left, the units on disk are.
	h.root("systemctl stop lemano-trial-" + id + ".timer")
	h.root("systemctl start " + boot)
	// The manager of a real boot starts without the unit, which the boot
	// undo does not tell it about; here the running one is told.
	h.root("systemctl daemon-reload")

	if got := h.root(fmt.Sprintf("cat %s; test -e %s && echo created || echo absent", old, created)); got != "before\nabsent\n" {
		t.Errorf("the boot unit did not undo the trial; the host has %q", got)
	}
	if got := h.stat(old); got != "daemon:daemon 640" {
		t.Errorf("owner, group and mode after the undo: %s", got)
	}
	if left := h.trialLeftovers(); left != "" {
		t.Errorf("a trial undone at boot left: %q", left)
	}
	if got := strings.TrimSpace(h.root("systemctl list-unit-files --no-legend 'lemano-trial-boot-*' | cat")); got != "" {
		t.Errorf("the boot unit is still known to systemd: %q", got)
	}
	h.noLeftovers(revertDir)
}
