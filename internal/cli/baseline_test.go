// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
)

func testBaselineStatus() *v1alpha1.BaselineStatus {
	return &v1alpha1.BaselineStatus{
		BaselineRef: v1alpha1.BaselineRef{Seq: 2, TargetUID: "uid", Hash: "sha256:00",
			SetAt: time.Date(2026, 10, 26, 9, 0, 0, 0, time.UTC), SetBy: "alice"},
		Generation: 5, InSync: 1520, Changed: 2, Added: 1,
	}
}

func TestBaselineCommand(t *testing.T) {
	var got []v1alpha1.BaselineRequest
	fc := &fakeClient{t: t, baseline: func(r v1alpha1.BaselineRequest) (*v1alpha1.BaselineResponse, error) {
		got = append(got, r)
		return &v1alpha1.BaselineResponse{Target: r.Name, Set: !r.Show, Baseline: testBaselineStatus()}, nil
	}}
	code, stdout, _ := run(t, fc, "baseline", "web-07", "2")
	if code != ExitOK {
		t.Fatalf("exit code = %d", code)
	}
	want := "Baseline of web-07: generation 2 (accepted now by alice)\n" +
		"Against it, generation 5 has 1520 in sync, 2 changed, 1 added, 0 missing; see: lemano diff web-07 --baseline\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if _, stdout, _ = run(t, fc, "baseline", "web-07", "--show"); !strings.Contains(stdout, "(unchanged, set 2026-10-26T09:00:00Z by alice)") {
		t.Errorf("--show: stdout = %q", stdout)
	}
	if len(got) != 2 || got[0].Seq == nil || *got[0].Seq != 2 || got[0].Show || got[1].Seq != nil || !got[1].Show {
		t.Errorf("requests = %+v", got)
	}
	for _, args := range [][]string{{"baseline"}, {"baseline", "web-07", "2", "3"}, {"baseline", "web-07", "x"}, {"baseline", "web-07", "2", "--show"}} {
		if code, _, _ := run(t, &fakeClient{t: t}, args...); code != ExitUsage {
			t.Errorf("%v: exit code = %d, want %d", args, code, ExitUsage)
		}
	}

	none := &fakeClient{t: t, baseline: func(r v1alpha1.BaselineRequest) (*v1alpha1.BaselineResponse, error) {
		return &v1alpha1.BaselineResponse{Target: r.Name}, nil
	}}
	if _, stdout, _ := run(t, none, "baseline", "web-07", "--show"); !strings.Contains(stdout, "web-07 has no baseline") {
		t.Errorf("--show without a baseline: stdout = %q", stdout)
	}
}

func TestDiffBaseline(t *testing.T) {
	var req v1alpha1.DiffRequest
	fc := &fakeClient{t: t, diff: func(r v1alpha1.DiffRequest) (*v1alpha1.Diff, error) {
		req = r
		d := fieldDiff()
		d.From, d.To = 2, 5
		d.Baseline = &testBaselineStatus().BaselineRef
		d.Objects.Added = []string{"Sysctl/d"}
		d.Objects.Removed = []string{"Sysctl/c"}
		d.States = map[string]string{
			"Sysctl/a": "inSync", "Sysctl/d": "added", "Sysctl/c": "missing",
			"Cron/root/0a1b2c3d4e5f": "changed", "File//etc/ssh/sshd_config": "changed",
		}
		return d, nil
	}}
	code, stdout, _ := run(t, fc, "diff", "web-07", "--baseline")
	if code != ExitOK {
		t.Fatalf("exit code = %d", code)
	}
	if !req.Baseline || req.To != -1 {
		t.Errorf("request = %+v, want the baseline against the latest", req)
	}
	for _, want := range []string{
		"web-07: baseline (generation 2) -> generation 5\n",
		"Objects against the baseline: 1 in sync, 2 changed, 1 added, 1 missing\n",
		"  + Sysctl/d (added)\n",
		"  - Sysctl/c (missing)\n",
		"  ~ Cron/root/0a1b2c3d4e5f (changed)\n      ~ status.command: (sensitive value)\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout)
		}
	}
	if code, _, _ = run(t, fc, "diff", "web-07", "--baseline", "4"); code != ExitOK || req.To != 4 {
		t.Errorf("diff --baseline 4: exit %d, request %+v", code, req)
	}
	for _, args := range [][]string{{"diff", "web-07", "--baseline", "1", "2"}, {"diff", "web-07", "1"}} {
		if code, _, _ := run(t, &fakeClient{t: t}, args...); code != ExitUsage {
			t.Errorf("%v: exit code = %d, want %d", args, code, ExitUsage)
		}
	}
}

// TestNotReadShown checks that diff and target show name a source
// not read and the objects kept for it.
func TestNotReadShown(t *testing.T) {
	nr := []v1alpha1.SourceNotRead{{Kind: "Cron", Source: "/etc/crontab", PassID: "pass-2", Objects: []string{"Cron//etc/crontab/0a1b2c3d4e5f", "Cron//etc/crontab/abcdefabcdef"}}}
	fc := &fakeClient{t: t,
		diff: func(v1alpha1.DiffRequest) (*v1alpha1.Diff, error) {
			return &v1alpha1.Diff{Target: "nosudo", From: 0, To: 1, FromTargetUID: "u", ToTargetUID: "u",
				Objects: v1alpha1.ObjectDiff{Added: []string{}, Removed: []string{}, Changed: []string{}}, NotRead: nr}, nil
		},
		target: func(r v1alpha1.GetTargetRequest) (*v1alpha1.Target, error) {
			return &v1alpha1.Target{Metadata: v1alpha1.ObjectMeta{Name: r.Name}, Status: &v1alpha1.TargetStatus{
				Coverage: &v1alpha1.Coverage{SourcesNotRead: nr}, Conditions: []v1alpha1.Condition{}}}, nil
		},
	}
	line := "Cron /etc/crontab: not read (permission denied) since pass pass-2; 2 object(s) kept unchanged\n"
	_, stdout, _ := run(t, fc, "diff", "nosudo", "0", "1")
	if want := "\nNot read in generation 1 (objects kept from an earlier generation, not compared):\n  " + line +
		"    Cron//etc/crontab/0a1b2c3d4e5f\n    Cron//etc/crontab/abcdefabcdef\n"; !strings.Contains(stdout, want) {
		t.Errorf("diff stdout lacks %q:\n%s", want, stdout)
	}
	if _, stdout, _ = run(t, fc, "target", "show", "nosudo"); !strings.Contains(stdout, line) {
		t.Errorf("target show stdout lacks %q:\n%s", line, stdout)
	}
}

// TestContentNotReadShown: a file listed and not read is named apart from
// the sources whose objects are kept whole, as one whose content fields
// are kept.
func TestContentNotReadShown(t *testing.T) {
	nr := []v1alpha1.SourceNotRead{{Kind: "File", Source: "/etc/crontab", PassID: "pass-2", Kept: v1alpha1.KeptContent, Objects: []string{"File//etc/crontab"}}}
	fc := &fakeClient{t: t,
		diff: func(v1alpha1.DiffRequest) (*v1alpha1.Diff, error) {
			return &v1alpha1.Diff{Target: "nosudo", From: 0, To: 1, FromTargetUID: "u", ToTargetUID: "u",
				Objects: v1alpha1.ObjectDiff{Added: []string{}, Removed: []string{}, Changed: []string{}}, NotRead: nr}, nil
		},
	}
	_, stdout, _ := run(t, fc, "diff", "nosudo", "0", "1")
	want := "\nContent not read in generation 1 (content fields kept from an earlier generation, not compared; mode, owner and size are):\n" +
		"  File /etc/crontab: content not read (permission denied) since pass pass-2; its content fields are kept\n"
	if !strings.Contains(stdout, want) {
		t.Errorf("diff stdout lacks %q:\n%s", want, stdout)
	}
	if strings.Contains(stdout, "Not read in generation") {
		t.Errorf("diff stdout names objects kept whole:\n%s", stdout)
	}
}

func TestGetTargetShowsBaseline(t *testing.T) {
	fc := &fakeClient{t: t, target: func(r v1alpha1.GetTargetRequest) (*v1alpha1.Target, error) {
		return &v1alpha1.Target{
			Metadata: v1alpha1.ObjectMeta{Name: r.Name},
			Status:   &v1alpha1.TargetStatus{Baseline: testBaselineStatus(), Conditions: []v1alpha1.Condition{}},
		}, nil
	}}
	code, stdout, _ := run(t, fc, "target", "show", "web-07")
	if code != ExitOK {
		t.Fatalf("exit code = %d", code)
	}
	if want := "baseline: generation 2; generation 5 has 1520 in sync, 2 changed, 1 added, 0 missing; see: lemano diff web-07 --baseline\n"; !strings.Contains(stdout, want) {
		t.Errorf("stdout lacks %q:\n%s", want, stdout)
	}
}

func TestBaselineCommandTakesObjects(t *testing.T) {
	var got []v1alpha1.BaselineRequest
	fc := &fakeClient{t: t, baseline: func(r v1alpha1.BaselineRequest) (*v1alpha1.BaselineResponse, error) {
		got = append(got, r)
		st := testBaselineStatus()
		st.Accepted = []v1alpha1.AcceptedObject{
			{ID: "File//etc/app.conf", Generation: 4},
			{ID: "Package/nginx", Generation: 5, Absent: true},
		}
		return &v1alpha1.BaselineResponse{Target: r.Name, Set: true, AcceptedNow: []string{"File//etc/app.conf"}, Baseline: st}, nil
	}}
	code, stdout, _ := run(t, fc, "baseline", "web-07", "4", "--only", "/etc/app.conf", "--only", "Package/nginx")
	if code != ExitOK {
		t.Fatalf("exit code = %d", code)
	}
	if len(got) != 1 || got[0].Seq == nil || *got[0].Seq != 4 || len(got[0].Only) != 2 || got[0].Only[0] != "/etc/app.conf" || len(got[0].Skip) != 0 {
		t.Errorf("request = %+v, want generation 4 with two --only names", got)
	}
	for _, want := range []string{
		"Took 1 object into the baseline of web-07:\n  File//etc/app.conf\n",
		"Baseline of web-07: generation 2 (unchanged by alice)\n",
		"2 objects taken from other generations:\n  File//etc/app.conf (as in generation 4)\n  Package/nginx (absent in generation 5)\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout)
		}
	}
	got = nil
	if code, _, _ = run(t, fc, "baseline", "web-07", "--skip", "Sysctl/vm.swappiness"); code != ExitOK ||
		len(got) != 1 || got[0].Seq != nil || len(got[0].Skip) != 1 {
		t.Errorf("--skip: exit %d, requests %+v", code, got)
	}
	for _, args := range [][]string{
		{"baseline", "web-07", "--only", "a", "--skip", "b"},
		{"baseline", "web-07", "--only", "a", "--show"},
		{"baseline", "web-07", "--skip", "a", "--show"},
	} {
		if code, _, _ := run(t, &fakeClient{t: t}, args...); code != ExitUsage {
			t.Errorf("%v: exit code = %d, want %d", args, code, ExitUsage)
		}
	}
}
