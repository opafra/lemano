// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// The tests never control Docker, so the targets that cannot be reached are
// target files that point at addresses chosen for that. What each address
// does, measured on the lab network with a plain TCP dial:
//
//   - a port on the loopback address where nothing listens: the connection is
//     refused at once. This is what the tests use for "unreachable". It works
//     the same on a laptop, in a container and on the virtual machine's tier.
//   - an unused address on the lab's subnet: the dial fails after about three
//     seconds ("no route to host"), the time the kernel takes to give up
//     asking who owns the address.
//   - an address outside the lab's subnet: the network has no route out, so
//     the dial fails at once ("network is unreachable"). On a host with a
//     default route the same address would hang instead, which is why no test
//     depends on it.
//
// None of them holds a connection open. The tests that need a connection
// that hangs (a lock held for a while) use a tarpit, a listener in the test
// process that accepts connections and never says anything: the SSH
// handshake then waits until the target's connect timeout.

// closedPort returns an address on the loopback interface where nothing
// listens: a port that was free a moment ago.
func closedPort(t *testing.T) (host string, port int) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find a free port: %v", err)
	}
	addr, ok := l.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address is %T, want a TCP address", l.Addr())
	}
	if err := l.Close(); err != nil {
		t.Fatalf("release the port: %v", err)
	}
	return "127.0.0.1", addr.Port
}

// tarpit is a listener that accepts connections and then says nothing. A
// client that dials it connects at once and waits for the server's SSH
// banner, which never comes.
type tarpit struct {
	host     string
	port     int
	accepted chan struct{}

	l     net.Listener
	mu    sync.Mutex
	conns []net.Conn
	done  chan struct{}
}

// newTarpit starts a tarpit on the loopback interface. It stops and drops
// its connections when the test ends.
func newTarpit(t *testing.T) *tarpit {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("start the tarpit: %v", err)
	}
	addr, ok := l.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address is %T, want a TCP address", l.Addr())
	}
	p := &tarpit{host: "127.0.0.1", port: addr.Port, accepted: make(chan struct{}, 16), l: l, done: make(chan struct{})}
	go func() {
		defer close(p.done)
		for {
			c, err := l.Accept()
			if err != nil {
				return // the listener was closed
			}
			p.mu.Lock()
			p.conns = append(p.conns, c)
			p.mu.Unlock()
			select {
			case p.accepted <- struct{}{}:
			default:
			}
		}
	}()
	t.Cleanup(func() {
		_ = l.Close()
		<-p.done
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, c := range p.conns {
			_ = c.Close()
		}
	})
	return p
}

// waitConn waits until a client has connected to the tarpit. A lemano pass
// takes the target's lock before it connects, so the lock is held by the
// time this returns.
func (p *tarpit) waitConn(t *testing.T, within time.Duration) {
	t.Helper()
	select {
	case <-p.accepted:
	case <-time.After(within):
		t.Fatalf("nothing connected to the tarpit within %s", within)
	}
}

// TestUnreachableTarget is the first half of acceptance item 14, which
// needs no lab host: a target that cannot be reached gives exit code 3, and
// the pass is logged as unreachable all the same, with a blind window that
// is still open.
func TestUnreachableTarget(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.initStore()
	host, port := closedPort(t)
	e.writeTarget(targetSpec{name: "gone", host: host, port: port, credential: throwawayKey(t)})

	res := e.discover(3, "gone")
	if res.Result != "unreachable" || res.Generation != nil {
		t.Errorf("result = %q, generation = %v; want unreachable and no generation", res.Result, res.Generation)
	}
	if res.Error == nil || res.Error.Reason != "Unreachable" || res.Error.Target != "gone" {
		t.Errorf("error = %+v, want reason Unreachable for gone", res.Error)
	}
	if len(res.Errors) != 1 || res.Errors[0].Kind != "connector" || res.Errors[0].Scope != "connect" {
		t.Errorf("pass errors = %+v, want one connector error in scope connect", res.Errors)
	}

	// The human form: the target and the class of the failure on standard
	// error, nothing on standard output.
	human := e.expect(3, "discover", "gone", "-f", e.targetsDir)
	if !strings.Contains(human.Stderr, "gone") || human.Stdout == "" {
		t.Errorf("human output: stdout = %q, stderr = %q; want a table on stdout and the error on stderr", human.Stdout, human.Stderr)
	}

	hist := e.history("gone", true)
	if len(hist.Generations) != 0 {
		t.Errorf("history: generations = %+v, want none", hist.Generations)
	}
	if len(hist.Passes) != 2 || hist.Passes[0].Result != "unreachable" || hist.Passes[1].Result != "unreachable" {
		t.Fatalf("history --passes: passes = %+v, want two unreachable passes", hist.Passes)
	}
	// Never reached, so not observed yet rather than lost from sight: the
	// passes are listed, and there is no blind window.
	if len(hist.BlindWindows) != 0 {
		t.Errorf("blind windows = %+v, want none for a target never reached", hist.BlindWindows)
	}
	if table := e.expect(0, "history", "gone", "--passes"); !strings.Contains(table.Stdout, "unreachable") {
		t.Errorf("history --passes should show the unreachable passes:\n%s", table.Stdout)
	}

	st := e.target("gone").Status
	if st == nil || st.LastPass == nil || st.LastPass.Result != "unreachable" {
		t.Errorf("get target: status = %+v, want a last pass that is unreachable", st)
	}
}

// TestBlindWindow is acceptance item 14 with a host that was seen before: it
// becomes unreachable, and history --passes shows the window from the last
// pass that saw it to the first one that sees it again.
func TestBlindWindow(t *testing.T) {
	t.Parallel()
	h := pickHost(t, false, "debian-12")
	lease(t, h.name)
	e := firstPass(t, h).env(t)
	// A blind window needs two intervals (an hour each) without a pass: the
	// first pass is made to have run three hours ago.
	e.ageStore(3 * time.Hour)

	// The same target, now at an address where nothing listens.
	host, port := closedPort(t)
	away := specOf(h)
	away.host, away.port = host, port
	e.writeTarget(away)
	res := e.discover(3, h.name)
	if res.Result != "unreachable" || res.Error == nil || res.Error.Reason != "Unreachable" {
		t.Errorf("unreachable pass: result = %q, error = %+v", res.Result, res.Error)
	}
	if got := e.target(h.name).Status; got == nil || got.LastPass == nil || got.LastPass.Result != "unreachable" {
		t.Errorf("get target: status = %+v, want a last pass that is unreachable", got)
	}
	if open := e.history(h.name, true).BlindWindows; len(open) != 1 || open[0].To != nil || open[0].UnreachablePasses != 1 {
		t.Errorf("blind windows while unreachable = %+v, want one open window with one unreachable pass", open)
	}

	// The host is back, at its real address: no new generation, because
	// nothing counted changed, but the window closes.
	e.addHost(h)
	back := e.discover(0, h.name)
	if back.Result != "unchanged" || back.Generation != nil {
		t.Errorf("pass after the host came back: result = %q, generation = %v; want unchanged, no generation", back.Result, back.Generation)
	}
	hist := e.history(h.name, true)
	if len(hist.Generations) != 1 {
		t.Errorf("history: %d generations, want 1", len(hist.Generations))
	}
	var results []string
	for _, p := range hist.Passes {
		results = append(results, p.Result)
	}
	if strings.Join(results, ",") != "changed,unreachable,unchanged" {
		t.Errorf("pass results = %v, want changed, unreachable, unchanged", results)
	}
	if len(hist.BlindWindows) != 1 || hist.BlindWindows[0].To == nil || hist.BlindWindows[0].UnreachablePasses != 1 {
		t.Errorf("blind windows = %+v, want one closed window with one unreachable pass", hist.BlindWindows)
	}
	if table := e.expect(0, "history", h.name, "--passes"); !strings.Contains(table.Stdout, "Blind windows") {
		t.Errorf("history --passes should list the blind windows:\n%s", table.Stdout)
	}
}
