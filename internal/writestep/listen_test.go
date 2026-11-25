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

// tcpTable is a kernel table of TCP sockets with one listener on port.
func tcpTable(port string) string {
	return "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n" +
		"   0: 00000000:" + port + " 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1 1 0000000000000000 100 0 0 10 0\n"
}

// listenHost is a trial host whose SSH server listens on port 22 (0016) and,
// once the socket is restarted while the file "moved" exists, on 2299 (08FB).
func listenHost(t *testing.T) (*host, string) {
	t.Helper()
	h := trialHost(t)
	proc := h.path("proc", "net")
	if err := os.MkdirAll(proc, 0o755); err != nil { //nolint:gosec // a test folder
		t.Fatal(err)
	}
	h.write(filepath.Join(proc, "tcp"), []byte(tcpTable("0016")), 0o644)
	h.write(filepath.Join(proc, "tcp.moved"), []byte(tcpTable("08FB")), 0o644)
	h.write(h.path("etc", "moved-marker"), nil, 0o644)
	h.fake("systemctl", `printf 'systemctl %s\n' "$*" >>"$CALLS"
case "$1" in
is-active) [ -e "$ACTIVE" ] || case "$3" in ssh.socket) ;; *) exit 3 ;; esac ;;
restart) if [ -e "$MOVED" ]; then cp "$LEMANO_PROC_NET/tcp.moved" "$LEMANO_PROC_NET/tcp"; fi ;;
esac
exit 0`)
	h.env = append(h.env, "LEMANO_PROC_NET="+proc, "MOVED="+h.path("etc", "moved-marker"), "LEMANO_SSHD_RUN="+h.path("run", "sshd"))
	return h, proc
}

// The host checks, after restarting the SSH server, that it still listens
// where the target connects.
func TestReloadChecksTheListener(t *testing.T) {
	if !isRoot() {
		t.Skip("sysctl needs root")
	}
	eachShell(t, func(t *testing.T, shell string) {
		h, proc := listenHost(t)
		owner, group := h.owner()
		p := h.path("etc", "x.conf")
		pSum := h.write(p, []byte("a\n"), 0o644)
		reload := Reload{Unit: "ssh.service", Port: 22, Address: "127.0.0.1"}

		// It still listens (the marker is gone): applied.
		_ = os.Remove(h.path("etc", "moved-marker"))
		res := h.apply(shell, h.request(Write{Path: p, Content: []byte("b\n"), Mode: "0644", Owner: owner, Group: group, Expect: pSum}, reload))
		if a := res.Answers[1]; a.Status != Applied {
			t.Errorf("a server that still listens: %+v", a)
		}

		// It moved and no trial is armed: failed, said plainly.
		h.write(h.path("etc", "moved-marker"), nil, 0o644)
		res = h.apply(shell, h.request(Write{Path: p, Content: []byte("c\n"), Mode: "0644", Owner: owner, Group: group, Expect: sum([]byte("b\n"))}, reload))
		if a := res.Answers[1]; a.Status != Failed || !strings.Contains(a.Reason, "does not listen on the target port") {
			t.Errorf("a server that moved: %+v", a)
		}

		// The target was never reached on that port (a forwarded port): no
		// check, applied.
		h.write(filepath.Join(proc, "tcp"), []byte(tcpTable("0016")), 0o644)
		res = h.apply(shell, h.request(Write{Path: p, Content: []byte("d\n"), Mode: "0644", Owner: owner, Group: group, Expect: sum([]byte("c\n"))},
			Reload{Unit: "ssh.service", Port: 2200, Address: ""}))
		if a := res.Answers[1]; a.Status != Applied {
			t.Errorf("a port the server did not listen on before: %+v", a)
		}

		// Another address of the host is not the target's.
		h.write(filepath.Join(proc, "tcp"), []byte(strings.Replace(tcpTable("0016"), "00000000:0016", "0100007F:0016", 1)), 0o644)
		res = h.apply(shell, h.request(Write{Path: p, Content: []byte("e\n"), Mode: "0644", Owner: owner, Group: group, Expect: sum([]byte("d\n"))},
			Reload{Unit: "ssh.service", Port: 22, Address: "10.0.0.5"}))
		if a := res.Answers[1]; a.Status != Applied {
			t.Errorf("an address the server did not listen on before: %+v", a)
		}
	})
}

// With a trial armed, a server that no longer listens where the target
// connects is undone by the host at once: the files come back, the timer is
// stopped, the server is restarted by the undo, and the answer says so.
func TestHostUndoesATrialWhenTheServerMoved(t *testing.T) {
	eachShell(t, func(t *testing.T, shell string) {
		h, _ := listenHost(t)
		owner, group := h.owner()
		p := h.path("etc", "ssh.socket.conf")
		pSum := h.write(p, []byte("[Socket]\nListenStream=22\n"), 0o644)
		res := h.apply(shell, h.trialRequest(5*time.Minute,
			Write{Path: p, Content: []byte("[Socket]\nListenStream=2299\n"), Mode: "0644", Owner: owner, Group: group, Expect: pSum},
			Reload{Unit: "ssh.service", Port: 22},
		))
		a := res.Answers[len(res.Answers)-1]
		if a.Status != Failed || !strings.Contains(a.Reason, "the host undid the trial at once") {
			t.Fatalf("the reload answer: %+v", a)
		}
		if h.read(p) != "[Socket]\nListenStream=22\n" {
			t.Errorf("the file after the undo: %q", h.read(p))
		}
		if _, err := os.Stat(filepath.Join(h.trialDir, testTrialID)); err == nil {
			t.Error("the trial folder is still there")
		}
		h.wantNoBootUnit("after the host undid the trial")
		restarts := strings.Count(h.calls(), "systemctl restart -- ssh.socket")
		if restarts != 2 {
			t.Errorf("the socket was restarted %d times, want 2 (the write and the undo):\n%s", restarts, h.calls())
		}
	})
}

// The undo applies what it restores even when sshd -t, as the server does
// once its service is stopped, refuses to run without its privilege
// separation directory.
func TestUndoTestsSSHDWithItsRunDirectory(t *testing.T) {
	h, _ := listenHost(t)
	owner, group := h.owner()
	h.fake("sshd", `printf 'sshd %s\n' "$*" >>"$CALLS"; [ -d "$LEMANO_SSHD_RUN" ] || exit 255`)
	if err := os.MkdirAll(h.path("run"), 0o755); err != nil { //nolint:gosec // a test folder
		t.Fatal(err)
	}
	p := h.path("etc", "ssh", "sshd_config")
	pSum := h.write(p, []byte("Port 22\n"), 0o644)
	_ = os.Remove(h.path("etc", "moved-marker"))
	h.apply("sh", h.trialRequest(5*time.Minute,
		Write{Path: p, Content: []byte("Port 2299\n"), Mode: "0644", Owner: owner, Group: group, Expect: pSum},
		Reload{Unit: "ssh.service"},
	))
	_ = os.Remove(h.log)
	cmd := exec.CommandContext(t.Context(), "sh", filepath.Join(h.trialDir, testTrialID, "undo.sh")) //nolint:gosec // the script under test
	cmd.Env = h.env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("undo.sh: %v\n%s", err, out)
	}
	if h.read(p) != "Port 22\n" {
		t.Errorf("sshd_config after the undo: %q", h.read(p))
	}
	if n := strings.Count(h.calls(), "systemctl restart -- ssh.socket"); n != 1 {
		t.Errorf("the undo restarted the socket %d times, want 1:\n%s", n, h.calls())
	}
	if _, err := os.Stat(h.path("run", "sshd")); err == nil {
		t.Error("the run directory made for sshd -t was left behind")
	}
}
