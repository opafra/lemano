// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
)

// TestObjectBaseline checks that one object is shown with its status and
// its state against the baseline: in sync, changed with the fields that
// differ, or added; and that an address the generation lacks is refused.
func TestObjectBaseline(t *testing.T) {
	h := newHarness(t)
	h.host("web-07",
		inventory(sysctl("a", "1"), sysctl("b", "1")),
		inventory(sysctl("a", "1"), sysctl("b", "2"), sysctl("d", "1")),
	)
	tg := target("web-07", nil)
	h.discoverFull(t, tg)

	first, err := h.eng.Object(t.Context(), v1alpha1.ObjectRequest{Name: "web-07", Address: "Sysctl/a"})
	if err != nil {
		t.Fatal(err)
	}
	if first.Baseline != nil || first.Item.Status["live"] != "1" || first.Item.Target != "web-07" ||
		first.Item.Generation == nil || *first.Item.Generation != 0 || first.Content != nil {
		t.Errorf("object without a baseline = %+v", first)
	}

	if _, err := h.eng.Baseline(t.Context(), v1alpha1.BaselineRequest{Name: "web-07"}); err != nil {
		t.Fatal(err)
	}
	h.discoverFull(t, tg)
	baseline := func(address string, gen *int64) *v1alpha1.ObjectBaseline {
		t.Helper()
		d, err := h.eng.Object(t.Context(), v1alpha1.ObjectRequest{Name: "web-07", Address: address, Generation: gen})
		if err != nil {
			t.Fatal(err)
		}
		return d.Baseline
	}
	if b := baseline("Sysctl/a", nil); b == nil || b.State != v1alpha1.ObjectInSync || b.Generation != 0 || len(b.Fields) != 0 {
		t.Errorf("unchanged object: baseline = %+v, want in sync", b)
	}
	b := baseline("Sysctl/b", nil)
	wantFields := []v1alpha1.FieldChange{{Path: "/status/live", Op: "replace", From: json.RawMessage(`"1"`), To: json.RawMessage(`"2"`)}}
	if b == nil || b.State != v1alpha1.ObjectChanged || cmp.Diff(wantFields, b.Fields) != "" {
		t.Errorf("changed object: baseline = %+v, want changed with %v", b, wantFields)
	}
	if b := baseline("Sysctl/d", nil); b == nil || b.State != v1alpha1.ObjectAdded {
		t.Errorf("new object: baseline = %+v, want added", b)
	}
	// Generation 0 is the baseline itself.
	if b := baseline("Sysctl/b", seqPtr(0)); b == nil || b.State != v1alpha1.ObjectInSync {
		t.Errorf("object of the baseline's own generation: baseline = %+v, want in sync", b)
	}

	_, err = h.eng.Object(t.Context(), v1alpha1.ObjectRequest{Name: "web-07", Address: "Sysctl/c"})
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "lemano state list web-07") {
		t.Errorf("unknown address: err = %v, want an invalid request that names state list", err)
	}
	if _, err := h.eng.Object(t.Context(), v1alpha1.ObjectRequest{Name: "nowhere", Address: "Sysctl/a"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown target: err = %v, want ErrNotFound", err)
	}
}

// TestState checks that a generation's state holds its facts and every
// object with its status, and that another generation can be asked for.
func TestState(t *testing.T) {
	h := newHarness(t)
	h.host("web-07",
		inventory(sysctl("a", "1"), sysctl("b", "1")),
		inventory(sysctl("a", "1"), sysctl("b", "2"), sysctl("d", "1")),
	)
	tg := target("web-07", nil)
	h.discoverFull(t, tg)
	h.discoverFull(t, tg)

	latest, err := h.eng.State(t.Context(), v1alpha1.StateRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	if latest.Kind != v1alpha1.KindStateList || latest.Target != "web-07" || latest.Generation != 1 ||
		latest.Facts == nil || latest.Facts.Hostname != "web-07" || len(latest.Items) != 3 {
		t.Fatalf("latest state = %+v", latest)
	}
	if it := latest.Items[1]; it.ID != "b" || it.Status["live"] != "2" {
		t.Errorf("second item = %+v, want b with its status", it)
	}
	first, err := h.eng.State(t.Context(), v1alpha1.StateRequest{Name: "web-07", Generation: seqPtr(0)})
	if err != nil || first.Generation != 0 || len(first.Items) != 2 || first.Items[1].Status["live"] != "1" {
		t.Errorf("generation 0 = %+v, %v", first, err)
	}
	if _, err := h.eng.State(t.Context(), v1alpha1.StateRequest{Name: "nowhere"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown target: err = %v, want ErrNotFound", err)
	}
}

// TestObjectFileContent checks that a file's object says why its content
// is withheld and never carries it.
func TestObjectFileContent(t *testing.T) {
	const secret = "db_password=hunter2\n"
	h := changedFile(t, target("web-07", nil), "/etc/app/secret.conf", "0600", []byte(secret), []byte(secret+"x=1\n"))
	d, err := h.eng.Object(t.Context(), v1alpha1.ObjectRequest{Name: "web-07", Address: "File//etc/app/secret.conf"})
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(&v1alpha1.ObjectContent{Reason: v1alpha1.ContentNotShownRestricted}, d.Content); diff != "" {
		t.Errorf("content of a restricted file (-want +got):\n%s", diff)
	}
	h = changedFile(t, target("web-07", nil), "/etc/hosts", "0644", []byte(hostsOld), []byte(hostsNew))
	d, err = h.eng.Object(t.Context(), v1alpha1.ObjectRequest{Name: "web-07", Address: "File//etc/hosts"})
	if err != nil {
		t.Fatal(err)
	}
	if d.Content == nil || d.Content.Reason != "" {
		t.Errorf("content of a plain file = %+v, want no reason", d.Content)
	}
	if out, err := json.Marshal(d); err != nil || strings.Contains(string(out), "127.0.0.1") {
		t.Errorf("the object carries the file's content: %s (%v)", out, err)
	}
}

// TestObjectSensitiveFields checks that the fields a kind keeps sealed are
// named, so that no command prints their keyed hashes.
func TestObjectSensitiveFields(t *testing.T) {
	h := newHarness(t)
	h.eng.kinds = sensitiveKinds(t)
	h.host("web-07", sensitiveStream(""))
	h.discoverFull(t, target("web-07", nil))

	g, err := h.store.Generation(t.Context(), "web-07", 0)
	if err != nil {
		t.Fatal(err)
	}
	var cron string
	for key := range g.Objects {
		if strings.HasPrefix(key, "Cron/root/") {
			cron = key
		}
	}
	d, err := h.eng.Object(t.Context(), v1alpha1.ObjectRequest{Name: "web-07", Address: cron})
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]string{"/status/command"}, d.Sensitive); diff != "" {
		t.Errorf("sensitive fields (-want +got):\n%s", diff)
	}
	if _, ok := d.Item.Status["command"].(string); !ok || strings.Contains(d.Item.Status["command"].(string), markerCron) {
		t.Errorf("stored command = %v, want a keyed hash", d.Item.Status["command"])
	}
}
