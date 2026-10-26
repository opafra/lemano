// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"database/sql"
	"strings"
	"testing"
	"uuid"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/connector/fake"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/targets"
	"github.com/opafra/lemano/internal/testutil"
)

// generationUID returns the targetUid generation seq of web-07 records.
func (h *harness) generationUID(t *testing.T, seq int64) string {
	t.Helper()
	g, err := h.store.Generation(t.Context(), "web-07", seq)
	if err != nil {
		t.Fatal(err)
	}
	return g.TargetUID
}

// After a re-pinned host key, a changed machine identity still needs its
// own confirmation: the two proofs of identity are confirmed separately.
func TestIdentityChangedAfterNewHostKey(t *testing.T) {
	h := newHarness(t)
	facts := testutil.DebianFacts("web-07")
	h.host("web-07", ok(facts))
	ts := []targets.Target{target("web-07", nil)}
	h.discover(t, ts)
	reinstalled := testutil.SetFact(facts, discovery.FactMachineAppID, "6c1f4a2e-9b3d-4e5f-a1b2-c3d4e5f60718")
	h.fake.Add("web-07", fake.Host{
		HostKey:   connector.HostKey{Type: "ssh-ed25519", Fingerprint: testutil.Fingerprint("re-pinned")},
		Responses: []fake.Response{ok(reinstalled)},
	})
	got := h.discover(t, ts)
	if got[0].Reason != string(v1alpha1.ReasonIdentityChanged) || got[0].Generation != -1 {
		t.Errorf("result = %+v, want IdentityChanged and no generation", got[0])
	}
	if !strings.Contains(got[0].Message, "lemano target confirm-identity web-07") {
		t.Errorf("message %q does not name confirm-identity", got[0].Message)
	}
}

func TestTargetUIDMarksEachLife(t *testing.T) {
	h := newHarness(t)
	facts := testutil.DebianFacts("web-07")
	renamed := testutil.SetFact(facts, discovery.FactHostname, "web-08")
	reinstalled := testutil.SetFact(renamed, discovery.FactMachineAppID, "6c1f4a2e-9b3d-4e5f-a1b2-c3d4e5f60718")
	h.host("web-07", ok(facts), ok(facts), ok(renamed), ok(reinstalled), ok(reinstalled))
	ts := []targets.Target{target("web-07", nil)}

	// The first discovery sets the UID, a version 7 UUID.
	h.discover(t, ts)
	first := h.generationUID(t, 0)
	u, err := uuid.Parse(first)
	if err != nil || u[6]>>4 != 7 {
		t.Fatalf("targetUid %q is not a version 7 UUID (%v)", first, err)
	}
	tgt, err := h.eng.GetTarget(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if tgt.Status.TargetUID != first || tgt.Status.LatestGeneration.TargetUID != first {
		t.Errorf("status targetUid %q, latest generation %q, want %q", tgt.Status.TargetUID, tgt.Status.LatestGeneration.TargetUID, first)
	}

	// Ordinary passes keep it.
	h.discover(t, ts)
	if got := h.discover(t, ts); got[0].Generation != 1 {
		t.Fatalf("hostname change = %+v, want generation 1", got[0])
	}
	if uid := h.generationUID(t, 1); uid != first {
		t.Errorf("generation 1 targetUid = %q, want %q", uid, first)
	}

	// A changed machine identity keeps it until it is confirmed.
	h.discover(t, ts)
	tgt, err = h.eng.GetTarget(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if tgt.Status.TargetUID != first {
		t.Errorf("targetUid changed before confirmation: %q", tgt.Status.TargetUID)
	}
	resp, err := h.eng.ConfirmIdentity(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	second := resp.TargetUID
	if second == first || resp.PreviousTargetUID != first {
		t.Fatalf("confirm = %+v, want a new targetUid replacing %s", resp, first)
	}
	tgt, err = h.eng.GetTarget(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if tgt.Status.TargetUID != second {
		t.Errorf("status targetUid after confirmation = %q, want %q", tgt.Status.TargetUID, second)
	}

	// The generation written after the confirmation carries the new UID.
	if got := h.discover(t, ts); got[0].Generation != 2 {
		t.Fatalf("after confirmation = %+v, want generation 2", got[0])
	}
	if uid := h.generationUID(t, 2); uid != second {
		t.Errorf("generation 2 targetUid = %q, want %q", uid, second)
	}

	hist, err := h.eng.History(t.Context(), "web-07", false)
	if err != nil {
		t.Fatal(err)
	}
	var uids []string
	for _, g := range hist.Generations {
		uids = append(uids, g.TargetUID)
	}
	if uids[0] != first || uids[1] != first || uids[2] != second {
		t.Errorf("history targetUids = %v", uids)
	}
	if s := hist.Generations[1].Summary; strings.Contains(s, "new machine identity") {
		t.Errorf("generation 1 summary = %q, want no new life", s)
	}
	if s := hist.Generations[2].Summary; !strings.HasPrefix(s, "new machine identity, targetUid "+second) {
		t.Errorf("generation 2 summary = %q", s)
	}

	d, err := h.eng.Diff(t.Context(), "web-07", 1, 2, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if d.FromTargetUID != first || d.ToTargetUID != second {
		t.Errorf("diff targetUids %q -> %q, want %q -> %q", d.FromTargetUID, d.ToTargetUID, first, second)
	}
	d, err = h.eng.Diff(t.Context(), "web-07", 0, 1, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if d.FromTargetUID != d.ToTargetUID {
		t.Errorf("diff within one life: %q -> %q", d.FromTargetUID, d.ToTargetUID)
	}

	// The chain verifies across the change of life.
	res, err := h.eng.Verify(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.Generations != 3 {
		t.Fatalf("verify = %+v (break %+v), want 3 generations verified", res, res.Break)
	}

	// The UID is covered by the hash: altering it breaks the chain.
	db, err := sql.Open("sqlite", h.store.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(),
		`UPDATE generations SET document = replace(document, ?, ?) WHERE target = 'web-07' AND seq = 2`,
		`"targetUid":"`+second+`"`, `"targetUid":"`+first+`"`); err != nil {
		t.Fatal(err)
	}
	res, err = h.eng.Verify(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || res.Break == nil || res.Break.Seq != 2 || res.Break.Kind != string(store.BreakHashMismatch) {
		t.Errorf("altered targetUid: verify = %+v (break %+v), want a hash mismatch at generation 2", res, res.Break)
	}
}
