// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
)

// importResponse is what an import into a file of 15 hosts answers: one
// added, one updated, one gone, one kept.
func importResponse() *v1alpha1.ImportAnsibleResponse {
	return &v1alpha1.ImportAnsibleResponse{
		Out: "targets/ansible-hosts.yaml", Source: "ansible-inventory --list", Written: true, Hosts: 9,
		Added: []string{"new-01"}, Updated: []string{"db-01"}, Unchanged: []string{"web-01", "web-02"},
		Removed: []string{"bare-01"}, Retained: []string{"web-09"},
		Renamed: []v1alpha1.ImportRename{
			{Inventory: "Web_01", Name: "web-01-1bcc", Reason: "another inventory name maps to the same target name: a hash of this one is added", Label: true},
			{Inventory: "My Host", Name: "my-host", Reason: "made a valid target name", Label: false},
		},
		Skipped: []v1alpha1.ImportSkip{
			{Host: "win-01", Name: "win-01", Reason: "ansible_connection is winrm, not SSH", Kind: v1alpha1.ImportSkipNotSSH},
			{Host: "tmpl-01", Name: "tmpl-01", Reason: "Ansible could not evaluate its variables: 'x' is undefined", Kind: v1alpha1.ImportSkipFailed},
		},
		Warnings: []v1alpha1.ImportWarning{
			{Host: "db-01", Variable: "ansible_ssh_pass", Message: "is set and is never stored"},
			{Host: "web-02", Variable: "ansible_ssh_pass", Message: "is set and is never stored"},
			{Host: "db-01", Variable: "StrictHostKeyChecking", Message: "ssh option ignored: Lemano always pins and checks host keys itself"},
		},
		Referenced: []v1alpha1.ImportReference{
			{Host: "web-01", Variable: "ansible_password", Message: "password taken from the inventory at each run, never stored"},
			{Host: "web-02", Variable: "ansible_password", Message: "password taken from the inventory at each run, never stored"},
		},
		BadGroups: []v1alpha1.ImportBadGroup{{Group: "legacy_", Hosts: 1, Reason: "a label name must end with a letter or a digit"}, {Group: "a b", Hosts: 3, Reason: "x"}},
		Unchecked: []string{"targets/broken.yaml:3:1: spec: required field is missing"},
	}
}

func TestTargetImportAnsibleWritesAFile(t *testing.T) {
	var got v1alpha1.ImportAnsibleRequest
	fc := &fakeClient{t: t, importAnsible: func(r v1alpha1.ImportAnsibleRequest) (*v1alpha1.ImportAnsibleResponse, error) {
		got = r
		return importResponse(), nil
	}}
	code, stdout, stderr := run(t, fc, "target", "import", "ansible", "-i", "prod/hosts", "-i", "extra.ini", "--limit", "web:&eu",
		"--out", "targets/ansible-hosts.yaml", "--prune")
	if code != ExitPartial || stderr != "" {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	want := v1alpha1.ImportAnsibleRequest{
		Inventories: []string{"prod/hosts", "extra.ini"}, Limit: "web:&eu", Out: "targets/ansible-hosts.yaml", Prune: true,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("request (-want +got):\n%s", diff)
	}
	for _, line := range []string{
		"Wrote targets/ansible-hosts.yaml: 1 added, 1 updated, 2 unchanged, 1 gone from the inventory (9 hosts in the inventory)",
		"  added (1): new-01",
		"  updated (1): db-01",
		"  gone from the inventory (kept in the file; --prune drops them) (1): bare-01",
		"  kept as they are: still in the inventory, not imported this time (1): web-09",
		"names changed to valid target names (2):",
		"  Web_01 -> web-01-1bcc (another inventory name maps to the same target name: a hash of this one is added; inventory name in the label ansible.lemano.host)",
		"  My Host -> my-host (made a valid target name; inventory name in a comment: it cannot be a label value)",
		"not reached over SSH, so not targets (1):",
		"  win-01: ansible_connection is winrm, not SSH",
		"could not be imported: fix the inventory, or the value named (1):",
		"  tmpl-01: Ansible could not evaluate its variables: 'x' is undefined",
		"groups that cannot be a label, left out of the labels (2):",
		"  legacy_ (1 host): a label name must end with a letter or a digit",
		"  a b (3 hosts): x",
		"in the targets as ansible:// references:",
		"  ansible_password: password taken from the inventory at each run, never stored (web-01, web-02)",
		"  ansible_ssh_pass: is set and is never stored (db-01, web-02)",
		"  StrictHostKeyChecking: ssh option ignored: Lemano always pins and checks host keys itself (db-01)",
		"not checked for name conflicts, because they do not load (1):",
		"  targets/broken.yaml:3:1: spec: required field is missing",
		"Each host's key is pinned the first time it is discovered: lemano discover -f targets/ansible-hosts.yaml",
	} {
		if !strings.Contains(stdout, line+"\n") {
			t.Errorf("stdout lacks the line %q:\n%s", line, stdout)
		}
	}
	if !fc.closed {
		t.Error("client not closed")
	}
}

func TestTargetImportAnsiblePreviewPrintsTheTargetsAndReportsBeside(t *testing.T) {
	var got v1alpha1.ImportAnsibleRequest
	fc := &fakeClient{t: t, importAnsible: func(r v1alpha1.ImportAnsibleRequest) (*v1alpha1.ImportAnsibleResponse, error) {
		got = r
		r2 := importResponse()
		r2.Out, r2.Written, r2.Removed, r2.Retained = "", false, nil, nil
		r2.Content = "# Generated by \"lemano target import ansible\".\n---\napiVersion: lemano.dev/v1alpha1\n"
		return r2, nil
	}}
	code, stdout, stderr := run(t, fc, "target", "import", "ansible", "-i", "hosts.ini")
	if code != ExitPartial {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if got.Out != "" || got.Prune {
		t.Errorf("request = %+v", got)
	}
	// The targets alone are on standard output, so that they can be piped.
	if stdout != "# Generated by \"lemano target import ansible\".\n---\napiVersion: lemano.dev/v1alpha1\n" {
		t.Errorf("stdout = %q", stdout)
	}
	for _, want := range []string{
		"Preview: 1 targets from the 9 hosts of the inventory; nothing was written (give --out FILE to write them)\n",
		"names changed to valid target names (2):\n",
		"not reached over SSH, so not targets (1):\n",
		"ansible_ssh_pass: is set and is never stored (db-01, web-02)\n",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
	if strings.Contains(stderr, "lemano discover") || strings.Contains(stderr, "added (") {
		t.Errorf("the report of a preview talks of a file:\n%s", stderr)
	}
}

func TestTargetImportAnsibleTableVariants(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*v1alpha1.ImportAnsibleResponse)
		want   []string
		not    []string
	}{
		{"nothing written", func(r *v1alpha1.ImportAnsibleResponse) {
			*r = v1alpha1.ImportAnsibleResponse{Out: "h.yaml", Hosts: 2, Unchanged: []string{"a", "b"}}
		}, []string{"Left unchanged h.yaml: 0 added, 0 updated, 2 unchanged, 0 gone from the inventory (2 hosts in the inventory)"}, []string{"lemano discover", "skipped", "not stored", "names changed"}},
		{"pruned", func(r *v1alpha1.ImportAnsibleResponse) { r.Pruned = true },
			[]string{"gone from the inventory (dropped from the file) (1): bare-01"}, []string{"--prune drops"}},
		{"many names", func(r *v1alpha1.ImportAnsibleResponse) {
			r.Added = nil
			for i := range 12 {
				r.Added = append(r.Added, "h"+string(rune('a'+i)))
			}
		}, []string{"added (12): ha, hb, hc, hd, he, hf, hg, hh and 4 more"}, nil},
		{"many renames", func(r *v1alpha1.ImportAnsibleResponse) {
			r.Renamed = nil
			for i := range 30 {
				r.Renamed = append(r.Renamed, v1alpha1.ImportRename{Inventory: "H_" + string(rune('a'+i%26)) + string(rune('a'+i/26)), Name: "h", Label: true})
			}
		}, []string{"names changed to valid target names (30):", "  and 5 more"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeClient{t: t, importAnsible: func(v1alpha1.ImportAnsibleRequest) (*v1alpha1.ImportAnsibleResponse, error) {
				r := importResponse()
				tc.change(r)
				return r, nil
			}}
			code, stdout, _ := run(t, fc, "target", "import", "ansible", "--out", "x.yaml")
			want := ExitPartial // the response holds a host that could not be imported
			if tc.name == "nothing written" {
				want = ExitOK
			}
			if code != want {
				t.Fatalf("exit %d, want %d", code, want)
			}
			for _, w := range tc.want {
				if !strings.Contains(stdout, w) {
					t.Errorf("stdout lacks %q:\n%s", w, stdout)
				}
			}
			for _, n := range tc.not {
				if strings.Contains(stdout, n) {
					t.Errorf("stdout has %q:\n%s", n, stdout)
				}
			}
		})
	}
}

func TestTargetImportAnsibleExitCode(t *testing.T) {
	skip := func(kind string) []v1alpha1.ImportSkip {
		return []v1alpha1.ImportSkip{{Host: "h", Name: "h", Reason: "r", Kind: kind}}
	}
	for _, tc := range []struct {
		name    string
		skipped []v1alpha1.ImportSkip
		args    []string
		want    int
	}{
		{"nothing left out", nil, []string{"--out", "x.yaml"}, ExitOK},
		{"a host that is not SSH", skip(v1alpha1.ImportSkipNotSSH), []string{"--out", "x.yaml"}, ExitOK},
		{"a host that could not be imported", skip(v1alpha1.ImportSkipFailed), []string{"--out", "x.yaml"}, ExitPartial},
		{"the same, in a preview", skip(v1alpha1.ImportSkipFailed), nil, ExitPartial},
		{"the same, as JSON", skip(v1alpha1.ImportSkipFailed), []string{"--out", "x.yaml", "-o", "json"}, ExitPartial},
		{"one of each", append(skip(v1alpha1.ImportSkipNotSSH), skip(v1alpha1.ImportSkipFailed)...), []string{"--out", "x.yaml"}, ExitPartial},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeClient{t: t, importAnsible: func(r v1alpha1.ImportAnsibleRequest) (*v1alpha1.ImportAnsibleResponse, error) {
				return &v1alpha1.ImportAnsibleResponse{Out: r.Out, Written: r.Out != "", Content: "# c\n", Added: []string{"a"}, Skipped: tc.skipped}, nil
			}}
			code, stdout, stderr := run(t, fc, append([]string{"target", "import", "ansible"}, tc.args...)...)
			if code != tc.want {
				t.Errorf("exit %d, want %d", code, tc.want)
			}
			// The exit code is not an error message: all was printed already.
			if strings.Contains(stderr, "error:") || stdout+stderr == "" {
				t.Errorf("stdout %q, stderr %q", stdout, stderr)
			}
		})
	}
}

func TestTargetImportAnsibleStructuredOutput(t *testing.T) {
	fc := &fakeClient{t: t, importAnsible: func(v1alpha1.ImportAnsibleRequest) (*v1alpha1.ImportAnsibleResponse, error) {
		return importResponse(), nil
	}}
	_, stdout, _ := run(t, fc, "target", "import", "ansible", "--from-json", "inv.json", "--out", "x.yaml", "-o", "json")
	var back v1alpha1.ImportAnsibleResponse
	if err := json.Unmarshal([]byte(stdout), &back); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, stdout)
	}
	if diff := cmp.Diff(*importResponse(), back); diff != "" {
		t.Errorf("JSON round trip (-want +got):\n%s", diff)
	}
	code, stdout, _ := run(t, fc, "target", "import", "ansible", "--from-json", "inv.json", "--out", "x.yaml", "-o", "yaml")
	if code != ExitPartial || !strings.Contains(stdout, "written: true\n") || !strings.Contains(stdout, "variable: ansible_ssh_pass\n") {
		t.Errorf("exit %d, yaml:\n%s", code, stdout)
	}

	// A preview in JSON carries the content, and nothing else goes to stdout.
	pv := &fakeClient{t: t, importAnsible: func(v1alpha1.ImportAnsibleRequest) (*v1alpha1.ImportAnsibleResponse, error) {
		return &v1alpha1.ImportAnsibleResponse{Content: "# Generated\n", Added: []string{"a"}}, nil
	}}
	_, stdout, stderr := run(t, pv, "target", "import", "ansible", "-o", "json")
	var preview v1alpha1.ImportAnsibleResponse
	if err := json.Unmarshal([]byte(stdout), &preview); err != nil || preview.Content != "# Generated\n" || stderr != "" {
		t.Errorf("preview JSON: %v, stderr %q\n%s", err, stderr, stdout)
	}
}

func TestTargetImportAnsibleErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code int
	}{
		{"import failed", &v1alpha1.Error{Reason: v1alpha1.ReasonImportFailed, Message: "ansible-inventory was not found on PATH"}, ExitError},
		{"interrupted", &v1alpha1.Error{Reason: v1alpha1.ReasonCanceled, Message: "import interrupted: nothing was written"}, ExitInterrupted},
		{"invalid", &v1alpha1.Error{Reason: v1alpha1.ReasonInvalid, Message: "a saved inventory is read as it is"}, ExitUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeClient{t: t, importAnsible: func(v1alpha1.ImportAnsibleRequest) (*v1alpha1.ImportAnsibleResponse, error) {
				return nil, tc.err
			}}
			code, stdout, stderr := run(t, fc, "target", "import", "ansible")
			if code != tc.code || stdout != "" || !strings.Contains(stderr, "error: "+tc.err.Error()) {
				t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
			}
		})
	}
}

func TestTargetImportAnsibleUsageErrors(t *testing.T) {
	for name, args := range map[string][]string{
		"from-json with -i":        {"target", "import", "ansible", "--from-json", "x", "-i", "y"},
		"from-json with --limit":   {"target", "import", "ansible", "--from-json", "x", "--limit", "y"},
		"prune without a file":     {"target", "import", "ansible", "--prune"},
		"out without a value":      {"target", "import", "ansible", "--out"},
		"bad output format":        {"target", "import", "ansible", "-o", "xml"},
		"no source":                {"target", "import"},
		"unknown source":           {"target", "import", "terraform"},
		"an argument":              {"target", "import", "ansible", "hosts.ini"},
		"target without a command": {"target"},
	} {
		t.Run(name, func(t *testing.T) {
			code, _, stderr := run(t, &fakeClient{t: t}, args...)
			if code != ExitUsage || !strings.HasPrefix(stderr, "error: ") {
				t.Errorf("exit %d, stderr %q", code, stderr)
			}
		})
	}
}

func TestTargetImportAnsibleHelpStatesWhatItDoes(t *testing.T) {
	code, stdout, _ := run(t, &fakeClient{t: t}, "target", "import", "ansible", "--help")
	if code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{
		"Passwords are never stored", "ansible://HOST?config=FILE&inventory=SOURCE", "ansible-inventory --list", "--from-json", "runs on this\n                 machine", "--prune",
		"Without --out the\ntargets are printed", "templates rendered and vault values\ndecrypted", "ansible.lemano.host",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("help lacks %q", want)
		}
	}
}
