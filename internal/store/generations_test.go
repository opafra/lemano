// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/internal/canonical"
)

var update = flag.Bool("update", false, "rewrite golden files in testdata")

func TestAppendGenerationChain(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	putTestTarget(t, s, "web-07")
	putTestTarget(t, s, "db-01")

	var gens []Generation
	for i, host := range []string{"web-07", "web-07b", "web-07c"} {
		g := testGeneration("web-07", host, nil)
		g.CreatedAt = testTime.Add(time.Duration(i) * time.Hour)
		gens = append(gens, mustAppend(t, s, g))
	}
	// Another target's chain is separate and starts at 0.
	other := mustAppend(t, s, testGeneration("db-01", "db-01", nil))
	if other.Seq != 0 || other.Parent != nil {
		t.Errorf("first generation of db-01: seq %d, parent %v; want 0, nil", other.Seq, other.Parent)
	}

	for i, g := range gens {
		if g.Seq != int64(i) {
			t.Errorf("generation %d: seq = %d", i, g.Seq)
		}
		if g.Format != Format {
			t.Errorf("generation %d: format = %d, want %d", i, g.Format, Format)
		}
		if i == 0 {
			if g.Parent != nil {
				t.Errorf("generation 0 has parent %+v", g.Parent)
			}
			continue
		}
		want := &Parent{Seq: int64(i - 1), Hash: gens[i-1].Hash}
		if diff := cmp.Diff(want, g.Parent); diff != "" {
			t.Errorf("generation %d parent (-want +got):\n%s", i, diff)
		}
	}

	for i, want := range gens {
		got, err := s.Generation(ctx, "web-07", int64(i))
		if err != nil {
			t.Fatalf("Generation(%d): %v", i, err)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("generation %d read back (-written +read):\n%s", i, diff)
		}
	}
	latest, err := s.LatestGeneration(ctx, "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(gens[2], latest); diff != "" {
		t.Errorf("latest generation (-want +got):\n%s", diff)
	}

	history, err := s.History(ctx, "web-07")
	if err != nil {
		t.Fatal(err)
	}
	var wantHistory []GenerationSummary
	for _, g := range gens {
		wantHistory = append(wantHistory, GenerationSummary{
			Seq: g.Seq, Hash: g.Hash, CreatedAt: g.CreatedAt, Trigger: TriggerDiscover,
			Status: StatusComplete, PassID: g.Observation.PassID,
		})
	}
	if diff := cmp.Diff(wantHistory, history); diff != "" {
		t.Errorf("history (-want +got):\n%s", diff)
	}
}

// TestGenerationGolden pins the stored form of a generation: the JSON
// members and their spelling, and the hash. A change here is a change of
// the generation format. Run with -update to rewrite the file.
func TestGenerationGolden(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	putTestTarget(t, s, "web-07")
	obj, err := s.PutObject(ctx, json.RawMessage(`{"kind":"Package","id":"nginx","status":{"version":"1.22.1-9"}}`))
	if err != nil {
		t.Fatal(err)
	}
	g0 := mustAppend(t, s, testGeneration("web-07", "web-07", map[string]canonical.Digest{"Package/nginx": obj}))
	g1 := testGeneration("web-07", "web-07", map[string]canonical.Digest{"Package/nginx": obj})
	g1.Observation.KindsFailed = []string{"FirewallRule"}
	g1.Status = StatusPartial
	mustAppend(t, s, g1)

	for _, seq := range []int64{0, 1} {
		var doc string
		if err := s.reader.QueryRowContext(ctx, "SELECT document FROM generations WHERE target = 'web-07' AND seq = ?", seq).Scan(&doc); err != nil {
			t.Fatal(err)
		}
		golden := filepath.Join("testdata", "generation-"+strconv.FormatInt(seq, 10)+".json")
		if *update {
			if err := os.WriteFile(golden, []byte(doc+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(golden) //nolint:gosec // the golden files are the package's own testdata
		if err != nil {
			t.Fatalf("read golden file (run with -update to create it): %v", err)
		}
		if diff := cmp.Diff(strings.TrimSuffix(string(want), "\n"), doc); diff != "" {
			t.Errorf("generation %d document (-golden +got):\n%s", seq, diff)
		}
	}
	if g0.Hash.String() != "sha256:"+handHash(t, g0) {
		t.Errorf("the returned hash differs from the stored one")
	}
}

// handHash recomputes a generation's hash by hand: the canonical JSON of
// every member except hash and signatures.
func handHash(t *testing.T, g Generation) string {
	t.Helper()
	b, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	delete(m, "hash")
	delete(m, "signatures")
	c, err := canonical.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimPrefix(canonical.Sum(c).String(), "sha256:")
}

func TestGenerationHashCoverage(t *testing.T) {
	base := testGeneration("web-07", "web-07", nil)
	if err := base.prepare(); err != nil {
		t.Fatal(err)
	}
	baseDoc, err := sealGeneration(&base)
	if err != nil {
		t.Fatal(err)
	}
	baseHash := base.Hash

	changed := []struct {
		name   string
		modify func(g *Generation)
	}{
		{"target", func(g *Generation) { g.Target = "web-08" }},
		{"target uid", func(g *Generation) { g.TargetUID = "019a4b2c-0000-7000-8000-0000000000bb" }},
		{"seq", func(g *Generation) { g.Seq = 1 }},
		{"parent hash", func(g *Generation) { g.Parent = &Parent{Seq: 0, Hash: canonical.Sum([]byte("x"))} }},
		{"created at", func(g *Generation) { g.CreatedAt = g.CreatedAt.Add(time.Second) }},
		{"engine", func(g *Generation) { g.Engine.Version = "0.1.1" }},
		{"trigger", func(g *Generation) { g.Trigger.Type = TriggerImport }},
		{"status", func(g *Generation) { g.Status = StatusPartial }},
		{"facts", func(g *Generation) { g.Observation.Facts = json.RawMessage(`{"hostname":"other"}`) }},
		{"objects", func(g *Generation) {
			g.Objects = map[string]canonical.Digest{"Package/nginx": canonical.Sum([]byte("{}"))}
		}},
		{"changes", func(g *Generation) { g.Changes = []Change{{ID: "Service/ssh", Op: "update", Result: "applied"}} }},
		{"attribution", func(g *Generation) { g.Attribution = []json.RawMessage{json.RawMessage(`{"confidence":"unknown"}`)} }},
	}
	for _, tt := range changed {
		t.Run(tt.name, func(t *testing.T) {
			g := base
			o := *base.Observation
			g.Observation = &o
			tt.modify(&g)
			if _, err := sealGeneration(&g); err != nil {
				t.Fatal(err)
			}
			if g.Hash == baseHash {
				t.Errorf("changing %s left the hash unchanged", tt.name)
			}
		})
	}

	// Signatures and the hash itself are outside the hash.
	var m map[string]json.RawMessage
	if err := json.Unmarshal(baseDoc, &m); err != nil {
		t.Fatal(err)
	}
	m["signatures"] = json.RawMessage(`[{"payloadType":"application/vnd.lemano.generation+json"}]`)
	m["hash"] = json.RawMessage(`"sha256:` + strings.Repeat("0", 64) + `"`)
	signed, err := canonical.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	h, err := generationHash(signed)
	if err != nil {
		t.Fatal(err)
	}
	if h != baseHash {
		t.Errorf("signatures or the hash field changed the hash: %s, want %s", h, baseHash)
	}
}

func TestAppendGenerationRejects(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	putTestTarget(t, s, "web-07")
	tests := []struct {
		name   string
		modify func(g *Generation)
		want   error
	}{
		{"seq set", func(g *Generation) { g.Seq = 4 }, ErrInvalid},
		{"parent set", func(g *Generation) { g.Parent = &Parent{} }, ErrInvalid},
		{"hash set", func(g *Generation) { g.Hash = canonical.Sum(nil) }, ErrInvalid},
		{"signatures set", func(g *Generation) { g.Signatures = []json.RawMessage{json.RawMessage(`{}`)} }, ErrInvalid},
		{"other format", func(g *Generation) { g.Format = 2 }, ErrInvalid},
		{"no target", func(g *Generation) { g.Target = "" }, ErrInvalid},
		{"no target uid", func(g *Generation) { g.TargetUID = "" }, ErrInvalid},
		{"target uid not a UUID", func(g *Generation) { g.TargetUID = "web-07-life-2" }, ErrInvalid},
		{"target uid not canonical", func(g *Generation) { g.TargetUID = "019A4B2C-0000-7000-8000-0000000000AA" }, ErrInvalid},
		{"no time", func(g *Generation) { g.CreatedAt = time.Time{} }, ErrInvalid},
		{"unknown trigger", func(g *Generation) { g.Trigger.Type = "rollback" }, ErrInvalid},
		{"unknown status", func(g *Generation) { g.Status = "done" }, ErrInvalid},
		{"bad identity", func(g *Generation) { g.Objects = map[string]canonical.Digest{"nginx": canonical.Sum(nil)} }, ErrInvalid},
		{"missing object", func(g *Generation) {
			g.Objects = map[string]canonical.Digest{"Package/nginx": canonical.Sum([]byte("{}"))}
		}, ErrNotFound},
		{"invalid facts", func(g *Generation) { g.Observation.Facts = json.RawMessage(`{"a":1,"a":2}`) }, ErrInvalid},
		{"source on a discover", func(g *Generation) { g.Source = &Parent{Seq: 0, Hash: canonical.Sum(nil)} }, ErrInvalid},
		{"source without hash", func(g *Generation) { g.Trigger.Type = TriggerRevert; g.Source = &Parent{Seq: 0} }, ErrInvalid},
		{"trial without trial", func(g *Generation) { g.Trigger.Type = TriggerTrial }, ErrInvalid},
		{"trial on a revert", func(g *Generation) {
			g.Trigger.Type = TriggerRevert
			g.Trial = &Trial{ID: "t", Window: 600, ExpiresAt: testTime, Outcome: TrialPending}
		}, ErrInvalid},
		{"unknown outcome", func(g *Generation) {
			g.Trigger.Type = TriggerTrial
			g.Trial = &Trial{ID: "t", Window: 600, ExpiresAt: testTime, Outcome: "maybe"}
		}, ErrInvalid},
		{"unknown change result", func(g *Generation) {
			g.Trigger.Type = TriggerRevert
			g.Changes = []Change{{ID: "File//etc/hosts", Op: "update", Result: "done"}}
		}, ErrInvalid},
		{"unknown target", func(g *Generation) { g.Target = "nowhere" }, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := testGeneration("web-07", "web-07", nil)
			tt.modify(&g)
			_, err := s.AppendGeneration(ctx, g, nil)
			if err == nil {
				t.Fatal("AppendGeneration accepted it")
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
	if h, err := s.History(ctx, "web-07"); err != nil || len(h) != 0 {
		t.Errorf("rejected generations were written: %d, %v", len(h), err)
	}
}

// A revert and a trial round-trip with their source, trial and change
// reasons, and verify like any generation.
func TestRevertGenerationRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	putTestTarget(t, s, "web-07")
	g0 := mustAppend(t, s, testGeneration("web-07", "web-07", nil))
	g := testGeneration("web-07", "web-07", nil)
	g.Trigger.Type = TriggerTrial
	g.Status = StatusPartial
	g.Source = &Parent{Seq: g0.Seq, Hash: g0.Hash}
	g.Trial = &Trial{ID: "019a4b2c-0000-7000-8000-0000000000ff", Window: 600, ExpiresAt: testTime.Add(10 * time.Minute), Outcome: TrialPending}
	g.Changes = []Change{
		{ID: "File//etc/hosts", Op: "update", Result: ChangeApplied},
		{ID: "File//etc/motd", Op: "update", Result: ChangeSkipped, Reason: "changed since the preview"},
	}
	written := mustAppend(t, s, g)
	got, err := s.Generation(ctx, "web-07", written.Seq)
	if err != nil {
		t.Fatal(err)
	}
	if got.Source == nil || got.Source.Hash != g0.Hash || got.Trial == nil || got.Trial.Outcome != TrialPending ||
		len(got.Changes) != 2 || got.Changes[1].Reason != "changed since the preview" {
		t.Errorf("read back %+v", got)
	}
	if r, err := s.Verify(ctx, "web-07"); err != nil || r.Break != nil {
		t.Errorf("Verify = %+v, %v", r, err)
	}
}

func TestAppendGenerationLeavesCallerValue(t *testing.T) {
	s := newTestStore(t)
	putTestTarget(t, s, "web-07")
	local := time.FixedZone("CET", 3600)
	g := testGeneration("web-07", "web-07", nil)
	g.CreatedAt = g.CreatedAt.In(local)
	g.Observation.StartedAt = g.Observation.StartedAt.In(local)
	got := mustAppend(t, s, g)
	if g.Observation.StartedAt.Location() != local || g.Seq != 0 || !g.Hash.IsZero() {
		t.Error("AppendGeneration changed the caller's value")
	}
	if got.CreatedAt.Location() != time.UTC || got.Observation.StartedAt.Location() != time.UTC {
		t.Error("times are not stored in UTC")
	}
}

func TestAppendGenerationWithPass(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	putTestTarget(t, s, "web-07")

	p := testPass("web-07", PassChanged, testTime)
	g, err := s.AppendGeneration(ctx, testGeneration("web-07", "web-07", nil), &p)
	if err != nil {
		t.Fatal(err)
	}
	if p.Generation == nil || *p.Generation != g.Seq {
		t.Errorf("pass generation = %v, want %d", p.Generation, g.Seq)
	}
	got, err := s.LatestPass(ctx, "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(p, got); diff != "" {
		t.Errorf("pass read back (-want +got):\n%s", diff)
	}

	// A pass that cannot be written takes its generation down with it.
	dup := testPass("web-07", PassChanged, testTime.Add(time.Hour))
	dup.ID = p.ID
	if _, err := s.AppendGeneration(ctx, testGeneration("web-07", "web-07b", nil), &dup); err == nil {
		t.Fatal("a duplicate pass ID was accepted")
	}
	if h, _ := s.History(ctx, "web-07"); len(h) != 1 {
		t.Errorf("history has %d generations after a failed append, want 1", len(h))
	}

	other := testPass("db-01", PassChanged, testTime)
	if _, err := s.AppendGeneration(ctx, testGeneration("web-07", "web-07b", nil), &other); !errors.Is(err, ErrInvalid) {
		t.Errorf("pass for another target: err = %v, want ErrInvalid", err)
	}
}

func TestGenerationNotFound(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	putTestTarget(t, s, "web-07")
	if _, err := s.LatestGeneration(ctx, "web-07"); !errors.Is(err, ErrNotFound) {
		t.Errorf("LatestGeneration: err = %v, want ErrNotFound", err)
	}
	mustAppend(t, s, testGeneration("web-07", "web-07", nil))
	if _, err := s.Generation(ctx, "web-07", 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("Generation(1): err = %v, want ErrNotFound", err)
	}
	if h, err := s.History(ctx, "nowhere"); err != nil || len(h) != 0 {
		t.Errorf("History of an unknown target = %v, %v; want empty", h, err)
	}
}

func TestReadDetectsCorruption(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name   string
		update string
	}{
		{"value changed", "UPDATE generations SET document = replace(document, '\"web-07\",\"os\"', '\"web-0X\",\"os\"')"},
		{"not JSON", "UPDATE generations SET document = substr(document, 2)"},
		{"not canonical", "UPDATE generations SET document = ' ' || document"},
		{"another generation", "UPDATE generations SET document = (SELECT document FROM generations WHERE seq = 0) WHERE seq = 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestStore(t)
			putTestTarget(t, s, "web-07")
			mustAppend(t, s, testGeneration("web-07", "web-07", nil))
			mustAppend(t, s, testGeneration("web-07", "web-07", nil))
			rawExec(t, s, tt.update)
			if _, err := s.Generation(ctx, "web-07", 1); !errors.Is(err, ErrCorrupt) {
				t.Errorf("Generation: err = %v, want ErrCorrupt", err)
			}
		})
	}
}

func TestDecodeGenerationStrict(t *testing.T) {
	g := testGeneration("web-07", "web-07", nil)
	if err := g.prepare(); err != nil {
		t.Fatal(err)
	}
	doc, err := sealGeneration(&g)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeGeneration(doc); err != nil {
		t.Fatalf("decode of a sealed generation: %v", err)
	}

	// Each altered document has a correct hash, but is not what this
	// package writes.
	reseal := func(edit func(m map[string]json.RawMessage)) []byte {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(doc, &m); err != nil {
			t.Fatal(err)
		}
		edit(m)
		b, err := canonical.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		h, err := generationHash(b)
		if err != nil {
			t.Fatal(err)
		}
		m["hash"] = json.RawMessage(`"` + h.String() + `"`)
		b, err = canonical.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	tests := []struct {
		name string
		edit func(m map[string]json.RawMessage)
	}{
		{"unknown member", func(m map[string]json.RawMessage) { m["extra"] = json.RawMessage(`1`) }},
		{"format 2", func(m map[string]json.RawMessage) { m["format"] = json.RawMessage(`2`) }},
		{"time spelled otherwise", func(m map[string]json.RawMessage) { m["createdAt"] = json.RawMessage(`"2026-11-04T09:12:31.000Z"`) }},
		{"null observation", func(m map[string]json.RawMessage) { m["observation"] = json.RawMessage(`null`) }},
		{"no objects", func(m map[string]json.RawMessage) { delete(m, "objects") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := decodeGeneration(reseal(tt.edit)); !errors.Is(err, ErrCorrupt) {
				t.Errorf("err = %v, want ErrCorrupt", err)
			}
		})
	}
}
