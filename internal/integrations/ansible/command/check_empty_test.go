// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/opafra/lemano/client"
	"github.com/opafra/lemano/internal/integrations/ansible"
)

// A host the run reached with no task that ran is not compared (which
// would call everything on it forgotten): the report says so, with what to
// do, and the check exits 7.
func TestCheckWithNoTask(t *testing.T) {
	cases := map[string][]RecordHost{
		"no result":          nil,
		"facts only":         {{Host: "web1", Tasks: []ansible.TaskResult{{Name: "Gathering Facts", Action: "ansible.builtin.gather_facts"}}}},
		"every task skipped": {{Host: "web1", Tasks: []ansible.TaskResult{{Name: "a", Action: "ansible.builtin.apt", Skipped: true, Args: map[string]string{"name": "nginx"}}}}},
	}
	for name, hosts := range cases {
		t.Run(name, func(t *testing.T) {
			a := &app{opts: Options{Stderr: &bytes.Buffer{}, NewClient: func() (client.Interface, error) { return &checkFake{}, nil }}}
			r, err := a.compareRun(context.Background(), CheckRequest{Playbooks: []string{"empty.yml"}, Hosts: hosts},
				map[string]RecordHostResult{"web1": {Host: "web1", Target: "web1", Recorded: true}}, []string{"web1"})
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Hosts) != 0 || len(r.NotRead) != 1 {
				t.Fatalf("hosts %+v, not read %+v: want web1 not compared", r.Hosts, r.NotRead)
			}
			text := strings.Join(notReadText(r.NotRead), "\n")
			if text != "web1: not compared: no task ran on web1: nothing to compare; add tasks or check with your site playbook" {
				t.Errorf("text = %q", text)
			}
		})
	}
}

// The check command exits 7 when no task ran on a host.
func TestCheckCommandWithNoTask(t *testing.T) {
	var ran []string
	a, out, _ := checkApp(nil, &ran)
	a.opts.RunPlaybook = func(_ context.Context, _, env []string) (int, error) {
		for _, e := range env {
			if v, ok := strings.CutPrefix(e, EnvCheckResults+"="); ok {
				return 0, os.WriteFile(v, []byte(`{"hosts":[{"host":"web1"}]}`), 0o600)
			}
		}
		return 0, nil
	}
	err := a.runCheck(checkCmd(), []string{"empty.yml", "--no-refresh"})
	if exitCode(err) != ExitPartial {
		t.Fatalf("err = %v, want exit %d", err, ExitPartial)
	}
	if !strings.Contains(out.String(), "web1: not compared: no task ran on web1: nothing to compare") {
		t.Errorf("output:\n%s", out.String())
	}
}
