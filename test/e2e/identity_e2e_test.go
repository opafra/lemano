// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"slices"
	"strings"
	"testing"
)

// TestIdentityChanged is acceptance item 13: a host whose machine ID was
// rewritten raises IdentityChanged and exit code 4 and gets no ordinary
// generation; confirm-identity gives the target a new targetUid; the next
// pass writes the generation that starts the new life. The raw machine ID
// and boot ID appear nowhere lemano writes or prints. The test rewrites the
// machine ID of a host, so it runs on its own, and it puts the old one back.
func TestIdentityChanged(t *testing.T) {
	h := pickHost(t, true, "debian-12")
	r := newRemote(t, h)
	machineID := r.read(t, "/etc/machine-id")
	bootID := r.read(t, "/proc/sys/kernel/random/boot_id")
	newMachineID := randomHex(t, 16)

	e := newEnv(t)
	e.initStore()
	e.addHost(h)
	e.discover(0, h.name, "--accept-new-host-key")
	before := e.target(h.name).Status
	if before == nil || before.TargetUID == "" || before.Facts == nil {
		t.Fatalf("get target: status = %+v, want a targetUid and facts", before)
	}

	r.restore(t, "printf '%s\\n' "+machineID+" > /etc/machine-id")
	r.must(t, "printf '%s\\n' "+newMachineID+" > /etc/machine-id", true)

	// The identity changed: exit code 4, a condition on the target, and no
	// generation, however often the pass runs.
	for range 2 {
		res := e.discover(4, h.name, "--log-level", "debug")
		if res.Error == nil || res.Error.Reason != "IdentityChanged" {
			t.Fatalf("error = %+v, want reason IdentityChanged", res.Error)
		}
		if res.Generation != nil {
			t.Errorf("a pass with a changed identity wrote generation %d", *res.Generation)
		}
	}
	stuck := e.target(h.name).Status
	if !stuck.hasCondition("IdentityChanged") {
		t.Errorf("conditions = %+v, want IdentityChanged", stuck.Conditions)
	}
	if stuck.TargetUID != before.TargetUID || stuck.Facts.MachineAppID != before.Facts.MachineAppID {
		t.Errorf("the target changed before it was confirmed: targetUid %s -> %s, machineAppId %s -> %s",
			before.TargetUID, stuck.TargetUID, before.Facts.MachineAppID, stuck.Facts.MachineAppID)
	}
	if hist := e.history(h.name, true); len(hist.Generations) != 1 || len(hist.Passes) != 3 {
		t.Errorf("history: %d generations and %d passes, want 1 and 3", len(hist.Generations), len(hist.Passes))
	}
	e.expect(0, "verify", h.name)
	if table := e.expect(0, "get", "targets"); !strings.Contains(table.Stdout, "IdentityChanged") {
		t.Errorf("the table of targets should show the condition:\n%s", table.Stdout)
	}

	// Confirming starts a new life of the target.
	e.expect(0, "target", "confirm-identity", h.name)
	confirmed := e.target(h.name).Status
	if confirmed.TargetUID == "" || confirmed.TargetUID == before.TargetUID {
		t.Errorf("targetUid after confirm-identity = %q, want a new one, not %q", confirmed.TargetUID, before.TargetUID)
	}

	// The next pass records it: generation 1, in the new life, with the new
	// machine identity as the one fact that changed.
	res := e.discover(0, h.name, "--log-level", "debug")
	if res.Result != "changed" || res.Generation == nil || *res.Generation != 1 {
		t.Fatalf("discover after confirm-identity: result = %q, generation = %v; want changed, generation 1", res.Result, res.Generation)
	}
	if !slices.Equal(res.Changed, []string{"machineAppId"}) {
		t.Errorf("changed = %v, want [machineAppId]", res.Changed)
	}
	after := e.target(h.name).Status
	if after.hasCondition("IdentityChanged") || after.TargetUID != confirmed.TargetUID {
		t.Errorf("status after the pass = %+v, want no condition and the confirmed targetUid", after)
	}
	if after.Facts.MachineAppID == before.Facts.MachineAppID {
		t.Errorf("the machine identity did not change in the facts")
	}
	d := e.diff(h.name, "0", "1")
	if d.FromTargetUID != before.TargetUID || d.ToTargetUID != confirmed.TargetUID {
		t.Errorf("diff 0 1: targetUid %s -> %s, want %s -> %s", d.FromTargetUID, d.ToTargetUID, before.TargetUID, confirmed.TargetUID)
	}
	if len(d.Facts) != 1 || d.Facts[0].Name != "machineAppId" {
		t.Errorf("diff 0 1: facts = %+v, want only machineAppId", d.Facts)
	}
	e.expect(0, "verify", h.name)

	// The raw IDs, in either of the ways they are written, are nowhere:
	// not in what lemano printed, not in the store, not in its other files.
	raw := secrets{}
	for label, id := range map[string]string{"machine ID": machineID, "rewritten machine ID": newMachineID, "boot ID": bootID} {
		for form, value := range idForms(id) {
			raw["the raw "+label+" ("+form+")"] = value
		}
	}
	e.scanOutput(raw)
	e.scanFiles(raw, nil, e.configHome, e.dataHome)
}
