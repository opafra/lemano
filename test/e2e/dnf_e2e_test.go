// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"encoding/json"
	"testing"

	"github.com/opafra/lemano/internal/engine"
)

// records returns the status of each object of the latest generation the
// world's store holds, by "Kind/identity". No command shows an object's
// fields yet, so the test reads the store with the engine's own code and
// the world's key.
func (e *env) records(keys ...string) map[string]map[string]any {
	e.t.Helper()
	st, err := engine.OpenStore(e.t.Context(), e.storePath(), engine.KeyOptions{KeyPath: e.keyPath()})
	if err != nil {
		e.t.Fatalf("open the store: %v", err)
	}
	defer func() { _ = st.Close() }()
	names, err := st.Targets(e.t.Context())
	if err != nil || len(names) != 1 {
		e.t.Fatalf("targets = %v, %v; want one", names, err)
	}
	g, err := st.LatestGeneration(e.t.Context(), names[0].Name)
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[string]map[string]any{}
	for _, key := range keys {
		h, ok := g.Objects[key]
		if !ok {
			e.t.Errorf("generation %d has no %s", g.Seq, key)
			continue
		}
		doc, err := st.Object(e.t.Context(), h)
		if err != nil {
			e.t.Fatal(err)
		}
		var rec struct {
			Status map[string]any `json:"status"`
		}
		if err := json.Unmarshal(doc, &rec); err != nil {
			e.t.Fatal(err)
		}
		out[key] = rec.Status
	}
	return out
}

// TestDnfManual is acceptance item 8 of L1.2: on Rocky, the packages the
// lab's image installed by name are manual, their dependencies are not,
// from dnf's history with its write-ahead log; dnf never runs on the host.
// The packages the lab added after the image's build (procps-ng,
// nftables, cronie) are in the last transaction.
func TestDnfManual(t *testing.T) {
	var h labHost
	for _, c := range rootHosts(t) {
		if platforms[c.name].family == "rhel" {
			h = c
		}
	}
	if h.name == "" {
		t.Skip("the lab has no host of the RHEL family with sudo")
	}
	e := firstPass(t, h).env(t)
	want := map[string]bool{
		"Package/procps-ng": true, "Package/nftables": true, "Package/cronie": true,
		"Package/openssh-server": true, "Package/sudo": true, "Package/bash": true,
		"Package/cronie-anacron": false, "Package/glibc": false, "Package/openssh": false,
	}
	var keys []string
	for k := range want {
		keys = append(keys, k)
	}
	for key, st := range e.records(keys...) {
		if st["manual"] != want[key] {
			t.Errorf("%s: manual = %v, want %v", key, st["manual"], want[key])
		}
		if u, _ := st["unavailable"].(map[string]any); u["manual"] != nil {
			t.Errorf("%s: manual unavailable (%v)", key, u["manual"])
		}
	}
}
