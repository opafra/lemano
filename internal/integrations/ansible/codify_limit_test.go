// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"path/filepath"
	"strings"
	"testing"
)

// When hosts outside the check run the tasks (a limited run), codify
// changes no place they share: values go to the checked hosts'
// host_vars, nothing is removed or added, and the preview names the
// hosts it left alone.
func TestCodifyLimitProtectsOtherHosts(t *testing.T) {
	root := codifyProject(t)
	h := codifyHost(root, "web1", "9090")
	var places []string
	for _, tr := range h.Tasks {
		places = append(places, tr.Path)
	}
	plan, err := Codify([]CodifyHost{h}, CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")},
		Plays: []ScanPlay{{Hosts: []string{"web1", "web2", "web3"}, Tasks: places}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"roles/app/defaults/main.yml", "roles/app/tasks/main.yml"} {
		if _, ok := plan.Files[p]; ok {
			t.Errorf("%s, shared with hosts outside the check, was edited", p)
		}
	}
	if hv := string(plan.Files["host_vars/web1.yml"].New); !strings.Contains(hv, "app_port: ") {
		t.Errorf("host_vars/web1.yml:\n%s", hv)
	}
	text := CodifyText(plan, []CodifyHost{h}, nil)
	for _, s := range []string{"host_vars/web1.yml app_port (also used by web2, web3: not changed there)",
		"not patched: the task is also used by web2, web3: not changed there"} {
		if !strings.Contains(text, s) {
			t.Errorf("preview lacks %q:\n%s", s, text)
		}
	}
}
