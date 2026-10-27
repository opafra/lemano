// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/targets"
	"github.com/opafra/lemano/internal/testutil"
)

// passwordSession reports that both passwords were used.
type passwordSession struct{ connector.Session }

func (passwordSession) PasswordsUsed() (bool, bool) { return true, true }

type passwordConnector struct{ connector.Connector }

func (c passwordConnector) Open(ctx context.Context, t connector.Target) (connector.Session, error) {
	s, err := c.Connector.Open(ctx, t)
	if err != nil {
		return nil, err
	}
	return passwordSession{s}, nil
}

// TestPasswordsRecorded checks that a pass records which passwords it
// used, by kind only: never the variable, the path or the password.
func TestPasswordsRecorded(t *testing.T) {
	h := newHarness(t)
	h.host("web", ok(testutil.DebianFacts("web")))
	h.eng.connect = func(bool) (connector.Connector, error) {
		return passwordConnector{testutil.WithPassIDs(h.fake)}, nil
	}
	tg := target("web", nil)
	tg.Connector.Password = "env:SECRET_VAR_NAME"
	tg.Connector.SudoPassword = "file:/very/secret/path"
	resp, err := h.eng.Discover(t.Context(), DiscoverInput{Targets: []targets.Target{tg}})
	if err != nil {
		t.Fatal(err)
	}
	c := resp.Results[0].Connection
	if c == nil || c.Password != "env" || c.SudoPassword != "file" {
		t.Fatalf("connection = %+v, want the kinds env and file", c)
	}
	got, err := h.eng.GetTarget(t.Context(), "web")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status.Connection == nil || got.Status.Connection.SudoPassword != "file" || got.Spec.Connector.Password != "env" {
		t.Errorf("stored target = %+v / %+v", got.Spec.Connector, got.Status.Connection)
	}
	if b := string(h.storeBytes(t)); strings.Contains(b, "SECRET_VAR_NAME") || strings.Contains(b, "/very/secret/path") {
		t.Error("the store holds a password reference's variable or path")
	}
}

// Recording the passwords a pass used keeps what the pass recorded about
// the target: its first identity and its targetUid. A second pass of an
// unchanged host then writes no generation, and stays in the same life.
func TestPasswordsKeepTheTargetsIdentity(t *testing.T) {
	h := newHarness(t)
	h.host("web", ok(testutil.DebianFacts("web")), ok(testutil.DebianFacts("web")))
	h.eng.connect = func(bool) (connector.Connector, error) {
		return passwordConnector{testutil.WithPassIDs(h.fake)}, nil
	}
	tg := target("web", nil)
	tg.Connector.SudoPassword = "file:/very/secret/path"
	for i := range 2 {
		resp, err := h.eng.Discover(t.Context(), DiscoverInput{Targets: []targets.Target{tg}})
		if err != nil {
			t.Fatal(err)
		}
		if r := resp.Results[0]; i == 1 && r.Generation != nil {
			t.Errorf("the second pass of an unchanged host wrote generation %d", *r.Generation)
		}
		st, err := h.store.Target(t.Context(), "web")
		if err != nil {
			t.Fatal(err)
		}
		if st.UID == "" || st.MachineAppID == "" {
			t.Errorf("after pass %d the target has targetUid %q, machine identity %q", i, st.UID, st.MachineAppID)
		}
	}
}
