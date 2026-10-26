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

func TestGetTargetShowsBaseline(t *testing.T) {
	fc := &fakeClient{t: t, target: func(r v1alpha1.GetTargetRequest) (*v1alpha1.Target, error) {
		return &v1alpha1.Target{
			Metadata: v1alpha1.ObjectMeta{Name: r.Name},
			Status:   &v1alpha1.TargetStatus{Baseline: testBaselineStatus(), Conditions: []v1alpha1.Condition{}},
		}, nil
	}}
	code, stdout, _ := run(t, fc, "get", "target", "web-07")
	if code != ExitOK {
		t.Fatalf("exit code = %d", code)
	}
	if want := "baseline: generation 2; generation 5 has 1520 in sync, 2 changed, 1 added, 0 missing; see: lemano diff web-07 --baseline\n"; !strings.Contains(stdout, want) {
		t.Errorf("stdout lacks %q:\n%s", want, stdout)
	}
}
