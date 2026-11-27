// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/client"
	"github.com/opafra/lemano/internal/integrations/ansible"
)

func TestSplitCheckArgs(t *testing.T) {
	c, err := splitCheckArgs([]string{"site.yml", "-i", "hosts.yml", "-ihosts2.yml", "--limit", "web*", "-e", "x=1",
		"--vault-password-file", "pw", "--check", "--diff", "--allow-unsafe-tasks", "--no-refresh", "-o", "json", "--detailed-exitcode"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.playbooks, []string{"site.yml"}) || !slices.Equal(c.inventories, []string{"hosts.yml", "hosts2.yml"}) ||
		c.limit != "web*" || !slices.Equal(c.extra, []string{"-e", "x=1", "--vault-password-file", "pw"}) ||
		!c.allowUnsafe || !c.noRefresh || c.output != "json" || !c.detailed {
		t.Errorf("split = %+v", c)
	}
	for _, args := range [][]string{{}, {"-i", "h"}, {"site.yml", "-o", "xml"}, {"site.yml", "--limit"}} {
		if _, err := splitCheckArgs(args); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
}

func TestCallbacksEnabled(t *testing.T) {
	for _, c := range []struct {
		env        string
		configured []string
		want       string
	}{
		{"", nil, "lemano.lemano.record"},
		{"", []string{"profile_tasks"}, "profile_tasks,lemano.lemano.record"},
		{"timer, profile_tasks", nil, "timer,profile_tasks,lemano.lemano.record"},
		{"timer", []string{"timer", "profile_tasks"}, "timer,profile_tasks,lemano.lemano.record"},
		{"lemano.lemano.record", nil, "lemano.lemano.record"},
	} {
		if got := callbacksEnabled(c.env, c.configured); got != c.want {
			t.Errorf("callbacksEnabled(%q, %v) = %q, want %q", c.env, c.configured, got, c.want)
		}
	}
}

// checkFake is a store whose target web1 has a generation with nginx in
// it.
type checkFake struct{ recordFake }

func (f *checkFake) GetTargets(context.Context, v1alpha1.GetTargetsRequest) (*v1alpha1.TargetList, error) {
	t := v1alpha1.Target{}
	t.Metadata.Name = "web1"
	return &v1alpha1.TargetList{Items: []v1alpha1.Target{t}}, nil
}

func (f *checkFake) GetObjects(_ context.Context, req v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error) {
	return &v1alpha1.ObjectList{Target: req.Name, Generation: 3, Items: []v1alpha1.ObjectItem{
		{Kind: "Package", ID: "nginx", Status: map[string]any{"manual": true}},
		{Kind: "Package", ID: "htop", Status: map[string]any{"manual": true}},
	}}, nil
}

func (f *checkFake) Diff(context.Context, v1alpha1.DiffRequest) (*v1alpha1.Diff, error) {
	return nil, &v1alpha1.Error{Reason: v1alpha1.ReasonNotFound, Message: "no baseline"}
}

// checkApp runs check with a scan that finds findings, and a playbook run
// that writes results.
func checkApp(findings []ansible.ScanFinding, ran *[]string) (*app, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	return &app{opts: Options{
		Stdout: &out, Stderr: &errOut,
		NewClient: func() (client.Interface, error) { return &checkFake{}, nil },
		Scan: func(context.Context, ansible.ScanRequest, string) (*ansible.ScanResult, error) {
			return &ansible.ScanResult{Findings: findings}, nil
		},
		ConfiguredCallbacks: func(context.Context, string) []string { return nil },
		RunPlaybook: func(_ context.Context, args, env []string) (int, error) {
			*ran = append(*ran, args...)
			var file string
			for _, e := range env {
				if v, ok := strings.CutPrefix(e, EnvCheckResults+"="); ok {
					file = v
				}
			}
			req := CheckRequest{Hosts: []RecordHost{{Host: "web1", Tasks: []ansible.TaskResult{
				{Name: "Install nginx", Action: "ansible.builtin.apt", Args: map[string]string{"name": "nginx"}},
			}}}}
			b, _ := json.Marshal(req)
			return 0, os.WriteFile(file, b, 0o600)
		},
	}}, &out, &errOut
}

// TestCheckRefusesUnsafeTasks: a task that runs for real in check mode
// or an include that cannot be inspected stops the check before anything
// runs, with exit 2, unless --allow-unsafe-tasks is given.
func TestCheckRefusesUnsafeTasks(t *testing.T) {
	unsafe := []ansible.ScanFinding{
		{Name: "Write it anyway", Action: "ansible.builtin.copy", Path: "/p/site.yml:12", Why: ansible.UnsafeCheckMode},
		{Name: "Per OS", Action: "ansible.builtin.include_tasks", Path: "/p/site.yml:20", Why: ansible.UnsafeTemplated},
	}
	var ran []string
	a, _, errOut := checkApp(unsafe, &ran)
	err := a.runCheck(checkCmd(), []string{"site.yml", "--no-refresh"})
	if exitCode(err) != ExitUsage || ran != nil {
		t.Fatalf("exit %d, ran %v", exitCode(err), ran)
	}
	for _, s := range []string{`/p/site.yml:12: task "Write it anyway" (ansible.builtin.copy) sets check_mode: false`,
		`/p/site.yml:20: task "Per OS" (ansible.builtin.include_tasks) includes a file whose name is templated`} {
		if !strings.Contains(errOut.String(), s) {
			t.Errorf("no %q in:\n%s", s, errOut)
		}
	}

	a, out, _ := checkApp(unsafe, &ran)
	err = a.runCheck(checkCmd(), []string{"site.yml", "--no-refresh", "--allow-unsafe-tasks", "--detailed-exitcode"})
	if exitCode(err) != ExitChanged {
		t.Fatalf("exit %d: %v", exitCode(err), err)
	}
	if !slices.Contains(ran, "--check") || !slices.Contains(ran, "--diff") || ran[len(ran)-1] != "site.yml" {
		t.Errorf("ansible-playbook args %v", ran)
	}
	for _, s := range []string{"warning: ran with --allow-unsafe-tasks: /p/site.yml:12",
		"web1: 1 in sync, 0 drifted, 0 missing, 1 forgotten, 0 not tracked (coverage 50%)", "forgotten Package/htop"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("no %q in:\n%s", s, out)
		}
	}
}

// TestCheckStopsOnAMaskedValue: a task result that holds the placeholder
// ansible-core puts in place of a secret stops the check with an error that
// names the host and the task, and prints no report.
func TestCheckStopsOnAMaskedValue(t *testing.T) {
	var ran []string
	a, out, _ := checkApp(nil, &ran)
	a.opts.RunPlaybook = func(_ context.Context, _, env []string) (int, error) {
		var file string
		for _, e := range env {
			if v, ok := strings.CutPrefix(e, EnvCheckResults+"="); ok {
				file = v
			}
		}
		req := CheckRequest{Hosts: []RecordHost{{Host: "web1", Tasks: []ansible.TaskResult{
			{Name: "Key", Action: "ansible.builtin.copy", Args: map[string]string{"dest": "/home/$REDACTED$/key"}},
		}}}}
		b, _ := json.Marshal(req)
		return 0, os.WriteFile(file, b, 0o600)
	}

	err := a.runCheck(checkCmd(), []string{"site.yml", "--no-refresh"})

	if err == nil || !errors.Is(err, ansible.ErrMasked) || !strings.Contains(err.Error(), `host web1, task "Key"`) {
		t.Fatalf("error = %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("a report was printed:\n%s", out)
	}
}

func checkCmd() *cobra.Command {
	c := &cobra.Command{}
	c.SetContext(context.Background())
	return c
}

func TestCheckJSON(t *testing.T) {
	var ran []string
	a, out, _ := checkApp(nil, &ran)
	if err := a.runCheck(checkCmd(), []string{"site.yml", "--no-refresh", "-o", "json"}); err != nil {
		t.Fatal(err)
	}
	var r CheckReport
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	if len(r.Hosts) != 1 || r.Hosts[0].Counts.Forgotten != 1 || r.Hosts[0].Target != "web1" {
		t.Errorf("report %+v", r)
	}
}
