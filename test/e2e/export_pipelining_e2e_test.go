// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestAnsibleExportPipelining runs a module with privilege through the
// SSH settings of an exported project's ansible.cfg on every lab host
// with sudo and Python (a host without Python runs no module at all):
// pipelining works with each host's own sudoers, and no module is copied
// to a host first. It changes nothing on the hosts. The export tests
// apply whole projects the same way on Ubuntu with sudo-rs and on the
// RHEL family.
func TestAnsibleExportPipelining(t *testing.T) {
	requirePlaybook(t)
	t.Parallel()
	var all []labHost
	for _, h := range labHosts(t) {
		if h.privilege != "user" {
			all = append(all, h)
		}
	}
	names := make([]string, len(all))
	for i, h := range all {
		names[i] = h.name
	}
	lease(t, names...)

	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	inventory := func(hosts []labHost) string {
		var b strings.Builder
		b.WriteString("all:\n  hosts:\n")
		for _, h := range hosts {
			b.WriteString(inventoryEntry(t, h))
		}
		return write("hosts.yml", b.String())
	}
	cfg := write("ansible.cfg", ansibleCfgOfExport(t, all[0]))
	ansible := func(hostsFile string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "ansible", append([]string{"all", "-i", hostsFile}, args...)...) //nolint:gosec // the test's own Ansible program and arguments
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "HOME="+dir, "ANSIBLE_CONFIG="+cfg, "ANSIBLE_HOST_KEY_CHECKING=False", "ANSIBLE_NOCOLOR=1")
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("ansible %s: %v\n%s", strings.Join(args, " "), err, tail(string(b), 60))
		}
		return string(b)
	}

	probe := ansible(inventory(all), "-m", "ansible.builtin.raw", "-a", "test -x /usr/bin/python3 && echo python || echo none")
	var hosts []labHost
	for _, h := range all {
		if regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(h.name) + ` \| CHANGED \| rc=0 >>\s*python\s*$`).MatchString(probe) {
			hosts = append(hosts, h)
		} else {
			t.Logf("%s has no Python: left out", h.name)
		}
	}
	if len(hosts) == 0 {
		t.Fatalf("no lab host with sudo has Python:\n%s", probe)
	}

	out := ansible(inventory(hosts), "--become", "-vvv", "-m", "ansible.builtin.command", "-a", "id -u")
	for _, h := range hosts {
		if !regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(h.name) + ` \| CHANGED \| rc=0 >>\n0$`).MatchString(out) {
			t.Errorf("%s: the module did not run as root:\n%s", h.name, tail(out, 60))
		}
	}
	// A module copied to the host first shows as a PUT.
	if n := regexp.MustCompile(`(?m)\bPUT \S+ TO `).FindAllString(out, -1); len(n) != 0 {
		t.Errorf("%d modules were copied to the hosts: pipelining is off", len(n))
	}
}

// inventoryEntry returns h as a host of an inventory's all group.
func inventoryEntry(t *testing.T, h labHost) string {
	t.Helper()
	port := h.conn.Port
	if port == 0 {
		port = 22
	}
	return fmt.Sprintf("    %s:\n      ansible_host: %s\n      ansible_port: %d\n      ansible_user: %s\n      ansible_ssh_private_key_file: %s\n",
		h.name, h.conn.Host, port, h.conn.User, credentialPath(t, h.conn.Credential))
}

// ansibleCfgOfExport returns the ansible.cfg that lemano ansible export
// writes, from a project exported from h.
func ansibleCfgOfExport(t *testing.T, h labHost) string {
	t.Helper()
	e := newEnv(t)
	inv := filepath.Join(e.home, "hosts.yml")
	if err := os.WriteFile(inv, []byte("all:\n  hosts:\n"+inventoryEntry(t, h)), 0o600); err != nil {
		t.Fatal(err)
	}
	e.expect(0, "ansible", "discover", "--accept-new-host-key", "-i", inv, h.name)
	out := filepath.Join(e.home, "exported")
	e.expect(0, "ansible", "export", "-i", inv, "--out", out)
	return readFile(t, filepath.Join(out, "ansible.cfg"))
}
