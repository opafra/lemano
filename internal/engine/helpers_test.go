// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/connector/fake"
	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/targets"
	"github.com/opafra/lemano/internal/testutil"
)

// memLocker is an in-memory Locker for tests: one holder per target in
// this process, failing at once as the real one does.
type memLocker struct {
	mu    sync.Mutex
	held  map[string]Holder
	count int
}

func newMemLocker() *memLocker { return &memLocker{held: map[string]Holder{}} }

type memLock struct {
	l      *memLocker
	target string
	h      Holder
}

func (m *memLock) Holder() Holder { return m.h }

func (m *memLock) Release(context.Context) error {
	m.l.mu.Lock()
	defer m.l.mu.Unlock()
	if cur, ok := m.l.held[m.target]; ok && cur.ID == m.h.ID {
		delete(m.l.held, m.target)
	}
	return nil
}

func (l *memLocker) Acquire(_ context.Context, target, command string) (Lock, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if h, ok := l.held[target]; ok {
		return nil, fmt.Errorf("acquire lock: %w", &LockHeldError{Target: target, Holder: h})
	}
	l.count++
	h := Holder{
		ID: fmt.Sprintf("lock-%d", l.count), User: "tester", Hostname: "workstation", PID: 4242,
		Command: command, EngineVersion: "test", AcquiredAt: time.Now().UTC(),
	}
	l.held[target] = h
	return &memLock{l: l, target: target, h: h}, nil
}

func (l *memLocker) ForceUnlock(_ context.Context, target string) (Holder, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h, ok := l.held[target]
	if !ok {
		return Holder{}, fmt.Errorf("unlock %s: %w", target, ErrNotLocked)
	}
	delete(l.held, target)
	return h, nil
}

// harness is an engine on a fresh store in a temporary folder, reaching
// targets through a fake connector.
type harness struct {
	eng    *Engine
	store  *store.Store
	fake   *fake.Connector
	locker *memLocker
	dir    string
	logs   *syncBuffer
}

// syncBuffer is a bytes.Buffer safe for the concurrent writes of a logger.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	keys := KeyOptions{KeyPath: filepath.Join(dir, "config", "key")}
	storePath := filepath.Join(dir, "data", "lemano.db")
	if _, err := Init(t.Context(), storePath, keys); err != nil {
		t.Fatalf("Init: %v", err)
	}
	st, err := OpenStore(t.Context(), storePath, keys)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h := &harness{store: st, fake: fake.New(), locker: newMemLocker(), dir: dir, logs: &syncBuffer{}}
	h.eng, err = New(Config{
		Store:   st,
		Kinds:   sysctlKinds(t),
		Locker:  h.locker,
		Connect: func(bool) (connector.Connector, error) { return testutil.WithPassIDs(h.fake), nil },
		Logger:  slog.New(slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Version: "test",
		Actor:   "tester",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return h
}

// host registers a target that answers with the given streams, in order.
func (h *harness) host(name string, responses ...fake.Response) {
	h.fake.Add(name, fake.Host{
		HostKey:   connector.HostKey{Type: "ssh-ed25519", Fingerprint: testutil.Fingerprint(name)},
		Responses: responses,
	})
}

// ok is a complete response with the given facts.
func ok(facts []testutil.Fact) fake.Response {
	return fake.Response{Stdout: testutil.Stream{Facts: facts}.Bytes()}
}

func target(name string, labels map[string]string) targets.Target {
	return targets.Target{
		Name:   name,
		Labels: labels,
		Connector: targets.Connector{
			Type: targets.ConnectorSSH, Host: "10.0.0.1", Port: 22, User: "lemano", Credential: "agent",
			Timeouts: connector.Timeouts{}.WithDefaults(),
		},
	}
}

// discover runs one discover of the named targets and fails the test on a
// request error.
func (h *harness) discover(t *testing.T, ts []targets.Target, names ...string) []resultView {
	t.Helper()
	resp, err := h.eng.Discover(t.Context(), DiscoverInput{Targets: ts, Names: names})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	out := make([]resultView, len(resp.Results))
	for i, r := range resp.Results {
		v := resultView{Target: r.Target, Result: string(r.Result), Rebooted: r.Rebooted, Privilege: r.Privilege, Generation: -1}
		if r.Generation != nil {
			v.Generation = *r.Generation
		}
		if r.Error != nil {
			v.Reason = string(r.Error.Reason)
			v.Message = r.Error.Message
		}
		out[i] = v
	}
	return out
}

// resultView is the part of a result tests compare.
type resultView struct {
	Target     string
	Result     string
	Generation int64 // -1 for none
	Rebooted   bool
	Privilege  string
	Reason     string
	Message    string
}

// storeBytes returns the content of every file of the store, the
// write-ahead log included.
func (h *harness) storeBytes(t *testing.T) []byte {
	t.Helper()
	var all []byte
	entries, err := os.ReadDir(filepath.Join(h.dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(h.dir, "data", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, b...)
	}
	return all
}

// contentAsked returns the paths a content script asks for, in order.
func contentAsked(script []byte) []string {
	var out []string
	for line := range strings.SplitSeq(string(script), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		ids := f[1:]
		switch f[0] {
		case "lemano_content":
		case "lemano_content_batch":
			ids = ids[1:]
		default:
			continue
		}
		for _, id := range ids {
			p, err := base64.StdEncoding.DecodeString(id)
			if err == nil {
				out = append(out, string(p))
			}
		}
	}
	return out
}
