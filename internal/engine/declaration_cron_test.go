// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/testutil"
)

// What one resource says never moves what another says: adding a resource
// with another value changes only its own lines, never the group's
// defaults or the other resources, even when the new value becomes the one
// most resources have.
func TestGroupResourcesStableWhenAResourceIsAdded(t *testing.T) {
	k := builtinKind(t, "Cron")
	entry := func(name, user string) v1alpha1.DeclaredResource {
		return v1alpha1.DeclaredResource{Kind: "Cron", Name: name, Spec: map[string]any{
			"user": user, "minute": "0", "hour": "3", "command": name,
		}}
	}
	before := []v1alpha1.DeclaredResource{entry("a", "root"), entry("b", "root"), entry("c", "root")}
	gb := groupResources(k, before)
	for _, added := range []string{"alice", "root"} {
		ga := groupResources(k, append(slices.Clone(before), entry("d", added)))
		if diff := cmp.Diff(gb.Defaults, ga.Defaults); diff != "" {
			t.Errorf("a new entry run by %q moved the defaults (-before +after):\n%s", added, diff)
		}
		if diff := cmp.Diff(gb.Items, ga.Items[:len(gb.Items)]); diff != "" {
			t.Errorf("a new entry run by %q changed the others (-before +after):\n%s", added, diff)
		}
	}
	mixed := []v1alpha1.DeclaredResource{entry("a", "root"), entry("b", "alice"), entry("c", "bob")}
	then := append(slices.Clone(mixed), entry("d", "alice"), entry("e", "alice"))
	gm, gt := groupResources(k, mixed), groupResources(k, then)
	if diff := cmp.Diff(gm.Defaults, gt.Defaults); diff != "" {
		t.Errorf("entries that share a value moved the defaults (-before +after):\n%s", diff)
	}
	if diff := cmp.Diff(gm.Items, gt.Items[:len(gm.Items)]); diff != "" {
		t.Errorf("the entries that were there changed when others came to share a value (-before +after):\n%s", diff)
	}
}

// A schedule field at its default (*) is never written; a script of a
// periodic folder declares its period and no schedule, with no null and no
// comment about a schedule left out; and the group's only default is the
// account.
func TestDeclarationCronSchedulesAndPeriods(t *testing.T) {
	entry := func(file, schedule string) testutil.Object {
		return testutil.Object{Kind: "Cron", ID: file + "/" + strings.Repeat("b", 64), Fields: [][2]string{
			{"source", "cron.d"}, {"user", "root"}, {"file", file}, {"schedule", schedule}, {"command", "/usr/local/bin/job"},
		}}
	}
	periodic := func(period string) testutil.Object {
		file := "/etc/cron." + period + "/job"
		return testutil.Object{Kind: "Cron", ID: file, Fields: [][2]string{
			{"source", "periodic"}, {"user", "root"}, {"file", file}, {"period", period}, {"command", file},
		}}
	}
	h := newBuiltinHarness(t)
	h.host("web-08", inventory(entry("/etc/cron.d/a", "0 3 * * *"), entry("/etc/cron.d/b", "* * * * 1"), periodic("daily"), periodic("hourly")))
	h.discoverFull(t, target("web-08", nil))
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-08"})
	if err != nil {
		t.Fatal(err)
	}
	k := builtinKind(t, "Cron")
	for _, g := range d.Spec.Resources {
		if g.Kind != "Cron" {
			continue
		}
		if diff := cmp.Diff(map[string]any{"user": "root"}, g.Defaults); diff != "" {
			t.Errorf("cron defaults (-want +got):\n%s", diff)
		}
		for _, it := range g.Items {
			for f, v := range it.Spec {
				if v == nil {
					t.Errorf("%s writes %s: null", it.Name, f)
				}
			}
			for _, c := range it.Comments {
				if strings.Contains(c, "schedule not written") {
					t.Errorf("%s: %q", it.Name, c)
				}
			}
		}
	}
	found := map[string]v1alpha1.DeclaredResource{}
	for _, r := range resources(d) {
		if r.Kind != "Cron" {
			continue
		}
		if err := k.ValidateSpec(r.Spec); err != nil {
			t.Errorf("%s: %v", r.Name, err)
		}
		for _, f := range []string{"minute", "hour", "day", "month", "weekday"} {
			if r.Spec[f] == "*" {
				t.Errorf("%s writes %s: *, the default", r.Name, f)
			}
		}
		found[r.Name] = r
	}
	for name, r := range found {
		switch {
		case strings.HasPrefix(name, "/etc/cron.d/a/"):
			want := map[string]any{"user": "root", "minute": "0", "hour": "3", "location": "cron.d"}
			for f, v := range want {
				if r.Spec[f] != v {
					t.Errorf("%s: %s = %v, want %v", name, f, r.Spec[f], v)
				}
			}
			if r.Spec["day"] != nil || r.Spec["month"] != nil || r.Spec["weekday"] != nil {
				t.Errorf("%s writes a field at its default: %v", name, r.Spec)
			}
		case strings.HasPrefix(name, "/etc/cron.d/b/"):
			if r.Spec["weekday"] != "1" || r.Spec["minute"] != nil || r.Spec["hour"] != nil {
				t.Errorf("%s = %v, want only weekday 1 as a schedule", name, r.Spec)
			}
		case name == "/etc/cron.daily/job" || name == "/etc/cron.hourly/job":
			p := strings.TrimSuffix(strings.TrimPrefix(name, "/etc/cron."), "/job")
			if r.Spec["period"] != p || r.Spec["user"] != "root" {
				t.Errorf("%s = %v, want period %s run by root", name, r.Spec, p)
			}
			for _, f := range []string{"minute", "hour", "day", "month", "weekday", "special", "location"} {
				if _, ok := r.Spec[f]; ok {
					t.Errorf("%s writes %s next to its period", name, f)
				}
			}
		}
	}
	if len(found) != 4 {
		t.Errorf("%d cron resources, want 4: %v", len(found), found)
	}
}

// An entry of the system crontab declares its location, with its user.
func TestDeclarationCronSystemCrontab(t *testing.T) {
	h := newBuiltinHarness(t)
	h.host("web-08", inventory(
		fileWithMode("/etc/crontab", "0644", []byte("x\n")),
		testutil.Object{Kind: "Cron", ID: "/etc/crontab/" + strings.Repeat("c", 64), Fields: [][2]string{
			{"source", "crontab"}, {"user", "www-data"}, {"file", "/etc/crontab"}, {"schedule", "17 * * * *"}, {"command", "cd / && run-parts /etc/cron.hourly"},
		}},
	), contentResponse(testutil.Content{Path: "/etc/crontab", Data: []byte("x\n")}))
	h.discoverFull(t, target("web-08", nil))
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-08"})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range resources(d) {
		if r.Kind != "Cron" {
			continue
		}
		want := map[string]any{"user": "www-data", "minute": "17", "location": "crontab", "command": "cd / && run-parts /etc/cron.hourly"}
		if diff := cmp.Diff(want, r.Spec); diff != "" {
			t.Errorf("%s (-want +got):\n%s", r.Name, diff)
		}
		if len(r.Comments) != 0 {
			t.Errorf("%s: comments = %v", r.Name, r.Comments)
		}
		return
	}
	t.Error("the entry of /etc/crontab is not declared")
}
