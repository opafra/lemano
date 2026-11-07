// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/integrations/ansible/command"
)

// TestAnsibleExportUfw adds ufw rules by hand on the Ubuntu revert host
// and enables ufw, exports the host, resets ufw to a clean state, applies
// the firewall role of the project and checks the host against it: the
// rules are in sync, nothing drifted or missing.
//
// Enabling ufw loads kernel modules that change the nf_log settings of
// every network namespace, so the test holds every lab host and forgets
// the shared first discoveries, as TestUfwEnabled does.
func TestAnsibleExportUfw(t *testing.T) {
	requirePlaybook(t)
	lab := newRevertLab(t)
	// Two other hosts play the addresses the order of the rules decides
	// about: one is denied before the port is allowed to everybody.
	all := []string{hostRevertUbuntu, hostRevertDebian, hostRevertRocky}
	for _, l := range labHosts(t) {
		all = append(all, l.name)
	}
	leaseExclusive(t, all...)
	t.Cleanup(forgetBaselines)
	h := lab.host(t, hostRevertUbuntu, nil)
	denied := lab.host(t, hostRevertDebian, nil)
	allowed := lab.host(t, hostRevertRocky, nil)

	const saved, tables, sysctls = "/var/tmp/lemano-export-ufw.tar", "/var/tmp/lemano-export-tables", "/var/tmp/lemano-export-sysctl"
	h.cleanup("if [ -f " + saved + " ]; then\n" +
		"ufw --force disable >/dev/null\nrm -rf /etc/ufw\ntar -C /etc -xpf " + saved + "\nrm -f " + saved + "\n" +
		"for t in 'ip filter' 'ip6 filter'; do\n" +
		"if nft list tables | grep -qx \"table $t\" && ! grep -qx \"table $t\" " + tables + "; then nft delete table $t; fi\n" +
		"done\nrm -f " + tables + "\n" +
		"sysctl -q -p " + sysctls + "\nrm -f " + sysctls + "\nfi")
	h.root("nft list tables > " + tables + "\n" +
		"sed -n 's/^\\([a-z][^= ]*\\) *=.*/\\1/p' /etc/ufw/sysctl.conf | while read -r key; do\n" +
		"printf '%s=%s\\n' \"$key\" \"$(sysctl -n \"$key\")\"\ndone > " + sysctls + "\n" +
		"tar -C /etc -cpf " + saved + " ufw\n" +
		// SSH, which the test itself uses, is allowed first, through the
		// application profile openssh-server installs: no rule names
		// port 22, so an export that left the profile out would shut the
		// apply out.
		"ufw allow OpenSSH >/dev/null && ufw default deny incoming >/dev/null && ufw allow 8080/tcp >/dev/null && " +
		"ufw deny 2323/tcp >/dev/null && ufw --force enable >/dev/null")
	// A pair where the order decides: port 8080 is allowed to everybody
	// (above), and one address is denied that port by a rule in front of
	// it. ufw takes the first rule that matches, so that address stays
	// out; written after the allow, the deny would never be reached.
	h.cleanup("systemctl stop lemano-e2e-listen 2>/dev/null || true")
	h.root("systemd-run --quiet --unit=lemano-e2e-listen -- python3 -m http.server 8080 --bind 0.0.0.0 --directory /tmp")
	h.root("ufw insert 1 deny from " + denied.target.Host + " to any port 8080 proto tcp >/dev/null")
	order := ufwOrder(h)
	t.Logf("ufw status numbered on the source:\n%s", strings.Join(order, "\n"))
	if len(order) < 4 || !strings.Contains(order[0], denied.target.Host) || !strings.Contains(order[0], "DENY") {
		t.Fatalf("the deny is not the first rule: %q", order)
	}
	probe := func(when string) {
		t.Helper()
		if tcpOpen(denied, h.target.Host, 8080) {
			t.Errorf("%s: %s reached port 8080, the deny in front of the allow did not hold", when, denied.name)
		}
		if !tcpOpen(allowed, h.target.Host, 8080) {
			t.Errorf("%s: %s could not reach port 8080, which is allowed to everybody else", when, allowed.name)
		}
	}
	probe("on the source")

	e := newEnv(t)
	key := credentialPath(t, h.target.Credential)
	w := newRecordWorld(t, e, fmt.Sprintf("all:\n  vars:\n    ansible_user: lemano\n    ansible_ssh_private_key_file: %s\n  hosts:\n    rec:\n      ansible_host: %s\n",
		key, h.target.Host))
	inv := filepath.Join(w.dir, "hosts.yml")
	e.expect(0, "ansible", "discover", "--accept-new-host-key", "-i", inv, "rec")
	w.write("vault-pass", "correct horse battery staple\n")
	pw := filepath.Join(w.dir, "vault-pass")
	out := filepath.Join(w.dir, "exported")
	r := e.expect(0, "ansible", "export", "-i", inv, "--out", out, "--with-secrets", "--vault-password-file", pw)
	t.Logf("lemano ansible export:\n%s", r.Stdout)
	for _, f := range []string{"roles/firewall/tasks/main.yml", "roles/firewall/defaults/main.yml"} {
		t.Logf("%s:\n%s", f, readFile(t, filepath.Join(out, f)))
	}
	d := readFile(t, filepath.Join(out, "roles", "firewall", "defaults", "main.yml"))
	if tasks := readFile(t, filepath.Join(out, "roles", "firewall", "tasks", "main.yml")); !strings.Contains(tasks, "name: Enable ufw") {
		t.Errorf("ufw is not enabled by the project:\n%s", tasks)
	}
	for _, s := range []string{"port: \"8080\"", "port: \"2323\"", "rule: deny", "rule: allow", "name: OpenSSH", "default: deny"} {
		if !strings.Contains(d, s) {
			t.Errorf("the firewall role lacks %q", s)
		}
	}

	// The clean state: ufw reset, its rules gone and ufw off.
	h.root("ufw --force reset >/dev/null")
	w.write("apply.cfg", "[defaults]\nhost_key_checking = False\n")
	applied := w.run([]string{"ANSIBLE_CONFIG=" + filepath.Join(w.dir, "apply.cfg")}, 0, "ansible-playbook", "-i", inv,
		filepath.Join(out, "site.yml"), "--tags", "role_firewall", "--vault-password-file", pw)
	t.Logf("ansible-playbook --tags role_firewall:\n%s", applied)
	if got := h.root("ufw status | head -1"); !strings.Contains(got, "Status: active") {
		t.Errorf("ufw after the apply: %q, want active", got)
	}
	// The rules stand in the order of the source, and the deny in front of
	// the allow still holds.
	if got := ufwOrder(h); !slices.Equal(got, order) {
		t.Errorf("ufw status numbered after the apply:\n%s\nwant the order of the source:\n%s", strings.Join(got, "\n"), strings.Join(order, "\n"))
	}
	probe("after the apply")

	e.setenv("ANSIBLE_CONFIG", filepath.Join(w.dir, "ansible.cfg"))
	rc := e.expect(0, "ansible", "check", filepath.Join(out, "site.yml"), "-i", inv, "--tags", "role_firewall",
		"--vault-password-file", pw, "-o", "json")
	var report command.CheckReport
	if err := json.Unmarshal([]byte(rc.Stdout), &report); err != nil {
		t.Fatalf("%v:\n%s", err, rc.Stdout)
	}
	text := e.expect(0, "ansible", "check", filepath.Join(out, "site.yml"), "-i", inv, "--tags", "role_firewall",
		"--vault-password-file", pw, "--no-refresh")
	t.Logf("lemano ansible check --tags role_firewall:\n%s", text.Stdout)
	hc := report.Hosts[0]
	if hc.Counts.Drifted != 0 || hc.Counts.Missing != 0 {
		t.Errorf("drifted %d, missing %d: %+v", hc.Counts.Drifted, hc.Counts.Missing, hc.Objects)
	}
	inSync := 0
	for _, o := range hc.Objects {
		if strings.HasPrefix(o.ID, "FirewallRule/") && o.State == "inSync" {
			inSync++
		}
	}
	t.Logf("%d firewall objects in sync", inSync)
	for _, port := range []string{"8080", "2323"} {
		n := 0
		for _, o := range hc.Objects {
			if strings.HasPrefix(o.ID, "FirewallRule/in/tcp/"+port+"/") {
				n++
				if o.State != "inSync" {
					t.Errorf("%s is %s, want inSync", o.ID, o.State)
				}
			}
		}
		if n == 0 {
			t.Errorf("no ufw rule for port %s compared: %+v", port, hc.Objects)
		}
	}
}

// ufwOrder returns the rules of ufw status numbered in the order ufw
// evaluates them, without their numbers and with single spaces.
func ufwOrder(h *revertHost) []string {
	h.t.Helper()
	var rules []string
	for _, line := range strings.Split(h.root("ufw status numbered"), "\n") {
		if i := strings.Index(line, "] "); strings.HasPrefix(line, "[") && i > 0 {
			rules = append(rules, strings.Join(strings.Fields(line[i+2:]), " "))
		}
	}
	return rules
}

// tcpOpen reports whether from can open a TCP connection to addr:port.
func tcpOpen(from *revertHost, addr string, port int) bool {
	from.t.Helper()
	out := from.root(fmt.Sprintf("timeout 4 bash -c 'exec 3<>/dev/tcp/%s/%d' 2>/dev/null && echo open || echo blocked", addr, port))
	return strings.TrimSpace(out) == "open"
}
