// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/opafra/lemano/api/v1alpha1"
)

func obj(kind, id string, status map[string]any) v1alpha1.ObjectItem {
	return v1alpha1.ObjectItem{Kind: kind, ID: id, Status: status}
}

func withOwner(it v1alpha1.ObjectItem, pkg string) v1alpha1.ObjectItem {
	it.Status["packageOwner"] = pkg
	return it
}

func file(path, mode, ownership string, modified bool) v1alpha1.ObjectItem {
	return obj("File", path, map[string]any{"type": "file", "owner": "root", "group": "root", "mode": mode,
		"ownership": ownership, "packageModified": modified})
}

const (
	appConf     = "listen 8080\n"
	sudoRule    = "deploy ALL=(ALL) NOPASSWD: /usr/bin/systemctl\n"
	cronFile    = "0 3 * * * root /usr/local/bin/backup\n"
	sysctlConf  = "vm.swappiness = 10\n"
	dropIn      = "[Service]\nLimitNOFILE=65536\n"
	keysContent = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExample deploy@laptop\n"
	secretConf  = "db_password=hunter2\n"
)

// fixtureHost is a host with one hand change of each kind, and the system
// objects an export must leave out.
func fixtureHost(name string) ExportHost {
	items := []v1alpha1.ObjectItem{
		obj("Package", "dpkg", map[string]any{"version": "1.21", "installedWithSystem": true, "manual": true}),
		obj("Package", "libssl3", map[string]any{"version": "3.0", "section": "libs", "manual": true}),
		obj("Package", "tree", map[string]any{"version": "2.1", "manual": true, "origin": "http://deb.debian.org/debian bookworm/main"}),
		obj("Package", "nginx", map[string]any{"version": "1.22", "manual": true, "origin": "http://deb.debian.org/debian bookworm/main"}),
		obj("Package", "mytool", map[string]any{"version": "0.1", "manual": true, "origin": "local"}),
		obj("Package", "zlib1g", map[string]any{"version": "1.2", "manual": false}),
		file("/etc/app/app.conf", "0644", "none", false),
		file("/etc/app/secret.conf", "0600", "none", false),
		withOwner(file("/etc/nginx/nginx.conf", "0644", "package", true), "nginx"),
		file("/etc/big.bin", "0644", "none", false),
		file("/etc/passwd", "0644", "package", true),
		file("/etc/network/interfaces", "0644", "none", false),
		file("/etc/sudoers.d/deploy", "0440", "none", false),
		file("/etc/cron.d/backup", "0644", "none", false),
		file("/etc/sysctl.d/90-app.conf", "0644", "none", false),
		file("/etc/systemd/system/nginx.service.d/override.conf", "0644", "none", false),
		withOwner(file("/usr/lib/systemd/system/nginx.service", "0644", "package", false), "nginx"),
		obj("File", "/etc/sudoers.d", map[string]any{"type": "dir", "owner": "root", "group": "root", "mode": "0750"}),
		file("/home/deploy/.ssh/authorized_keys", "0600", "none", false),
		obj("File", "/home/deploy/.ssh", map[string]any{"type": "dir", "owner": "deploy", "group": "deploy", "mode": "0700"}),
		obj("Service", "nginx.service", map[string]any{"fragmentPath": "/usr/lib/systemd/system/nginx.service",
			"dropIns": []any{"/etc/systemd/system/nginx.service.d/override.conf"}, "unitFileState": "enabled", "activeState": "active"}),
		obj("Service", "cron.service", map[string]any{"fragmentPath": "/usr/lib/systemd/system/cron.service", "unitFileState": "enabled", "activeState": "active"}),
		obj("User", "root", map[string]any{"uid": 0, "gid": 0, "home": "/root", "shell": "/bin/bash", "system": true}),
		obj("User", "deploy", map[string]any{"uid": 1001, "gid": 1001, "home": "/home/deploy", "shell": "/bin/bash", "system": false, "groups": []any{"ops"}}),
		obj("Group", "deploy", map[string]any{"gid": 1001}),
		obj("Group", "ops", map[string]any{"gid": 1500, "members": []any{"deploy"}}),
		obj("Group", "daemon", map[string]any{"gid": 1}),
		obj("SshAuthorizedKey", "deploy/SHA256:abc", map[string]any{"file": "/home/deploy/.ssh/authorized_keys"}),
		obj("SudoRule", "/etc/sudoers.d/deploy", map[string]any{"entries": 1}),
		obj("Cron", "/etc/cron.d/backup#1", map[string]any{"file": "/etc/cron.d/backup"}),
		obj("Sysctl", "vm.swappiness", map[string]any{"source": "/etc/sysctl.d/90-app.conf"}),
		obj("FirewallRule", "ufw/allow-80", map[string]any{"entry": "rule", "backend": "ufw"}),
		obj("FirewallRule", "in/tcp/22/10.0.0.0/8", map[string]any{"entry": "rule", "backend": "ufw", "action": "accept",
			"direction": "in", "protocol": "tcp", "port": "22", "source": "10.0.0.0/8", "family": "ip",
			"expression": "allow tcp 22 0.0.0.0/0 any 10.0.0.0/8 in", "enabled": true}),
		obj("FirewallRule", "in/tcp/6000-6010/", map[string]any{"entry": "rule", "backend": "ufw", "action": "limit",
			"direction": "in", "protocol": "tcp", "port": "6000-6010", "family": "ip6", "comment": "x11",
			"expression": "limit tcp 6000:6010 ::/0 any ::/0 in"}),
		obj("FirewallRule", "in/tcp/23/", map[string]any{"entry": "rule", "backend": "ufw", "action": "drop",
			"direction": "in", "protocol": "tcp", "port": "23", "family": "ip",
			"expression": "deny tcp 23 0.0.0.0/0 any 0.0.0.0/0 in"}),
		obj("FirewallRule", "out/udp/5353/", map[string]any{"entry": "rule", "backend": "ufw", "action": "reject",
			"direction": "out", "protocol": "udp", "port": "5353", "family": "ip",
			"expression": "reject udp 5353 0.0.0.0/0 any 0.0.0.0/0 out"}),
		obj("FirewallRule", "in/tcp/22/#3", map[string]any{"entry": "rule", "backend": "ufw", "action": "accept",
			"direction": "in", "protocol": "tcp", "port": "22", "family": "ip", "enabled": true,
			"expression": "allow tcp 22 0.0.0.0/0 any 0.0.0.0/0 OpenSSH - in"}),
		obj("FirewallRule", "ufw/incoming", map[string]any{"entry": "policy", "backend": "ufw", "chain": "incoming", "policy": "drop", "enabled": true}),
		obj("FirewallRule", "ufw/outgoing", map[string]any{"entry": "policy", "backend": "ufw", "chain": "outgoing", "policy": "accept", "enabled": true}),
		obj("FirewallRule", "forward/tcp/80/", map[string]any{"entry": "rule", "backend": "ufw", "action": "accept",
			"direction": "forward", "protocol": "tcp", "port": "80", "family": "ip",
			"expression": "route:allow tcp 80 0.0.0.0/0 any 0.0.0.0/0 in"}),
		obj("FirewallRule", "firewalld/public/5da6a6703306", map[string]any{"entry": "rule", "backend": "firewalld",
			"zone": "public", "expression": "service https", "action": "accept"}),
		obj("FirewallRule", "firewalld/public/0aaaaaaaaaaa", map[string]any{"entry": "rule", "backend": "firewalld",
			"zone": "public", "expression": "masquerade"}),
		obj("FirewallRule", "inet/filter/input/abc", map[string]any{"entry": "rule", "backend": "nftables"}),
		file("/etc/firewalld/zones/public.xml", "0644", "none", false),
	}
	// Generated objects carry their kind/ID order.
	sort.Slice(items, func(i, j int) bool { return items[i].Kind+items[i].ID < items[j].Kind+items[j].ID })
	return ExportHost{
		Host:    name,
		Objects: &v1alpha1.ObjectList{Target: name, Generation: 4, Items: items},
		Contents: map[string]v1alpha1.FileContent{
			"/etc/app/app.conf":                                 {Data: []byte(appConf)},
			"/etc/app/secret.conf":                              {Reason: v1alpha1.ContentNotShownRestricted},
			"/etc/nginx/nginx.conf":                             {Data: []byte("worker_processes 4;\n")},
			"/etc/big.bin":                                      {Reason: v1alpha1.ContentNotShownBinary},
			"/etc/network/interfaces":                           {Data: []byte("auto eth0\n")},
			"/etc/sudoers.d/deploy":                             {Reason: v1alpha1.ContentNotShownSensitive},
			"/etc/cron.d/backup":                                {Reason: v1alpha1.ContentNotShownSensitive},
			"/etc/sysctl.d/90-app.conf":                         {Data: []byte(sysctlConf)},
			"/etc/firewalld/zones/public.xml":                   {Data: []byte("<zone/>\n")},
			"/etc/systemd/system/nginx.service.d/override.conf": {Data: []byte(dropIn)},
			"/home/deploy/.ssh/authorized_keys":                 {Reason: v1alpha1.ContentNotShownRestricted},
		},
		Address: "10.0.0.5", User: "lemano",
	}
}

// withSecrets gives a host the content of its secret files, as a read in
// the mode ContentAll does.
func withSecrets(h ExportHost) ExportHost {
	c := map[string]v1alpha1.FileContent{}
	for k, v := range h.Contents {
		c[k] = v
	}
	c["/etc/app/secret.conf"] = v1alpha1.FileContent{Data: []byte(secretConf)}
	c["/etc/sudoers.d/deploy"] = v1alpha1.FileContent{Data: []byte(sudoRule)}
	c["/etc/cron.d/backup"] = v1alpha1.FileContent{Data: []byte(cronFile)}
	c["/home/deploy/.ssh/authorized_keys"] = v1alpha1.FileContent{Data: []byte(keysContent)}
	h.Contents = c
	return h
}

func mustExport(t *testing.T, opts ExportOptions, hosts ...ExportHost) *Project {
	t.Helper()
	p, err := Export(hosts, opts)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	for name, b := range p.Files {
		if strings.HasSuffix(name, ".yml") {
			var v any
			if err := yaml.Unmarshal(b, &v); err != nil {
				t.Errorf("%s is not valid YAML: %v\n%s", name, err, b)
			}
		}
	}
	return p
}

func TestExportLayout(t *testing.T) {
	p := mustExport(t, ExportOptions{}, fixtureHost("web1"))
	var names []string
	for n := range p.Files {
		names = append(names, n)
	}
	sort.Strings(names)
	want := []string{
		"README.md", "ansible.cfg", "group_vars/all.yml", "host_vars/web1.yml", "inventory.yml",
		"requirements.yml", // no zone file: the zone's rules are tasks
		"roles/files/defaults/main.yml", "roles/files/files/etc/app/app.conf", "roles/files/tasks/main.yml",
		"roles/nginx/files/etc/nginx/nginx.conf", "roles/nginx/files/etc/systemd/system/nginx.service.d/override.conf",
		"roles/firewall/defaults/main.yml", "roles/firewall/tasks/main.yml",
		"roles/nginx/defaults/main.yml", "roles/nginx/handlers/main.yml", "roles/nginx/tasks/main.yml", "roles/nginx/tasks/start.yml",
		"roles/packages/defaults/main.yml", "roles/packages/tasks/main.yml",
		"roles/system/defaults/main.yml", "roles/system/files/etc/sysctl.d/90-app.conf", "roles/system/handlers/main.yml",
		"roles/system/tasks/main.yml",
		"roles/users/defaults/main.yml", "roles/users/tasks/main.yml",
		"site.yml",
	}
	sort.Strings(want)
	if !slices.Equal(names, want) {
		t.Errorf("files:\n got %q\nwant %q", names, want)
	}
	if got := p.Summary.Roles; !slices.Equal(got, []string{"packages", "users", "files", "nginx", "system", "firewall"}) {
		t.Errorf("roles = %q", got)
	}
	site := string(p.Files["site.yml"])
	for _, s := range []string{"role: packages", "tags: role_users", "become: true"} {
		if !strings.Contains(site, s) {
			t.Errorf("site.yml lacks %q:\n%s", s, site)
		}
	}
	if strings.Contains(site, "in host_roles") {
		t.Errorf("a single host's roles all run everywhere:\n%s", site)
	}
	if inv := string(p.Files["inventory.yml"]); !strings.Contains(inv, "ansible_host: 10.0.0.5") || !strings.Contains(inv, "ansible_user: lemano") {
		t.Errorf("inventory:\n%s", inv)
	}
}

// The play checks sudo with pipelining before anything else, turns
// pipelining off where sudo requires a terminal, says so, and only then
// gathers facts; any other failure of the check stays a failure.
func TestExportFallsBackFromPipelining(t *testing.T) {
	p := mustExport(t, ExportOptions{}, fixtureHost("web1"))
	var plays []struct {
		Become      bool             `yaml:"become"`
		GatherFacts *bool            `yaml:"gather_facts"`
		PreTasks    []map[string]any `yaml:"pre_tasks"`
	}
	if err := yaml.Unmarshal(p.Files["site.yml"], &plays); err != nil || len(plays) != 1 {
		t.Fatalf("site.yml: %v\n%s", err, p.Files["site.yml"])
	}
	play := plays[0]
	if !play.Become || play.GatherFacts == nil || *play.GatherFacts {
		t.Fatalf("the play gathers facts before the check, or runs without become:\n%s", p.Files["site.yml"])
	}
	if len(play.PreTasks) < 4 {
		t.Fatalf("pre_tasks: %v", play.PreTasks)
	}
	check, off, say, facts := play.PreTasks[0], play.PreTasks[1], play.PreTasks[2], play.PreTasks[3]
	if _, ok := check["ansible.builtin.ping"]; !ok || check["register"] != becomeCheck {
		t.Errorf("first task: %v", check)
	}
	fw, _ := check["failed_when"].([]any)
	if len(fw) != 2 || fw[0] != becomeCheck+".failed | default(false)" || fw[1] != "not ("+needsTTY+")" {
		t.Errorf("only a refusal for want of a terminal is let through: %v", check["failed_when"])
	}
	if sf, _ := off["ansible.builtin.set_fact"].(map[string]any); sf["ansible_pipelining"] != false || off["when"] != needsTTY {
		t.Errorf("second task: %v", off)
	}
	if say["when"] != needsTTY || !strings.Contains(fmt.Sprint(say["ansible.builtin.debug"]), "Pipelining is off for {{ inventory_hostname }}") {
		t.Errorf("third task: %v", say)
	}
	if _, ok := facts["ansible.builtin.setup"]; !ok {
		t.Errorf("fourth task: %v", facts)
	}
	for _, task := range play.PreTasks[:4] {
		if task["tags"] != "always" {
			t.Errorf("a run with --tags skips %v", task["name"])
		}
	}
	if !strings.Contains(needsTTY, "'must have a tty' in (("+becomeCheck+".module_stderr") {
		t.Errorf("needsTTY = %s", needsTTY)
	}
}

func TestExportPackages(t *testing.T) {
	p := mustExport(t, ExportOptions{}, fixtureHost("web1"))
	d := string(p.Files["roles/packages/defaults/main.yml"])
	if !strings.Contains(d, "- tree") {
		t.Errorf("tree is not exported:\n%s", d)
	}
	for _, sys := range []string{"dpkg", "libssl3", "zlib1g", "mytool", "nginx"} {
		if strings.Contains(d, "- "+sys) {
			t.Errorf("%s is in the packages role:\n%s", sys, d)
		}
	}
	if !strings.Contains(string(p.Files["roles/nginx/defaults/main.yml"]), "- nginx") {
		t.Error("the nginx role does not install nginx")
	}
	readme := string(p.Files["README.md"])
	if !strings.Contains(readme, "Package/mytool: "+NotExportedLocalPackage) {
		t.Errorf("the local package is not listed in the README:\n%s", readme)
	}
	pinned := mustExport(t, ExportOptions{PinVersions: true}, fixtureHost("web1"))
	if d := string(pinned.Files["roles/packages/defaults/main.yml"]); !strings.Contains(d, "- tree=2.1") {
		t.Errorf("--pin-versions:\n%s", d)
	}
}

func TestExportNeverWritesASecret(t *testing.T) {
	for _, vault := range []bool{false, true} {
		h := fixtureHost("web1")
		opts := ExportOptions{}
		if vault {
			h = withSecrets(h)
			opts.Vault = func(b []byte) (string, error) { return VaultEncrypt([]byte("pw"), b) }
		}
		p := mustExport(t, opts, h)
		for name, b := range p.Files {
			for _, s := range []string{"hunter2", "NOPASSWD", "/usr/local/bin/backup", "AAAAC3Nza"} {
				if bytes.Contains(b, []byte(s)) {
					t.Errorf("vault %v: %s holds %q in plain text", vault, name, s)
				}
			}
		}
		users := string(p.Files["roles/users/defaults/main.yml"])
		if !strings.Contains(users, "users_content_etc_sudoers_d_deploy: '{{ undef(hint=") {
			t.Errorf("vault %v: the sudo rule is not a variable with a hint:\n%s", vault, users)
		}
		hv := string(p.Files["host_vars/web1.yml"])
		if vault != strings.Contains(hv, "users_content_etc_sudoers_d_deploy: !vault |") {
			t.Errorf("vault %v: host_vars:\n%s", vault, hv)
		}
		if !strings.Contains(string(p.Files["README.md"]), "`files_content_etc_app_secret_conf` | /etc/app/secret.conf | web1") {
			t.Errorf("vault %v: README lacks the secret variable:\n%s", vault, p.Files["README.md"])
		}
	}
}

func TestExportFilesNotKept(t *testing.T) {
	p := mustExport(t, ExportOptions{}, fixtureHost("web1"))
	readme := string(p.Files["README.md"])
	if !strings.Contains(readme, "### Files to copy by hand") || !strings.Contains(readme, "File//etc/big.bin: content not kept: binary content") {
		t.Errorf("README:\n%s", readme)
	}
	for n := range p.Files {
		if strings.Contains(n, "passwd") || strings.Contains(n, "big.bin") {
			t.Errorf("%s exported", n)
		}
	}
	if !strings.Contains(readme, "FirewallRule/ufw/allow-80") {
		t.Errorf("the firewall rule is not listed:\n%s", readme)
	}
}

func TestExportServiceRole(t *testing.T) {
	p := mustExport(t, ExportOptions{}, fixtureHost("web1"))
	tasks := string(p.Files["roles/nginx/tasks/main.yml"])
	for _, s := range []string{"ansible.builtin.systemd_service:", "name: nginx", "daemon_reload: true", "notify: Restart nginx",
		"dest: /etc/systemd/system/nginx.service.d/override.conf", "dest: /etc/nginx/nginx.conf"} {
		if !strings.Contains(tasks, s) {
			t.Errorf("nginx tasks lack %q:\n%s", s, tasks)
		}
	}
	if d := string(p.Files["roles/nginx/defaults/main.yml"]); !strings.Contains(d, "nginx_enabled: true") || !strings.Contains(d, "nginx_state: started") {
		t.Errorf("nginx defaults:\n%s", d)
	}
	if _, ok := p.Files["roles/cron/tasks/main.yml"]; ok {
		t.Error("a unit from its package with nothing written on the host has a role")
	}
}

// A unit started on demand has no recorded state: its role neither starts
// nor stops it.
func TestExportServiceStartedOnDemand(t *testing.T) {
	h := fixtureHost("web1")
	drop := "/etc/systemd/system/systemd-hostnamed.service.d/override.conf"
	h.Objects.Items = append(h.Objects.Items,
		file(drop, "0644", "none", false),
		obj("Service", "systemd-hostnamed.service", map[string]any{"fragmentPath": "/usr/lib/systemd/system/systemd-hostnamed.service",
			"dropIns": []any{drop}, "unitFileState": "static", "subState": "running"}))
	h.Contents[drop] = v1alpha1.FileContent{Data: []byte(dropIn)}
	p := mustExport(t, ExportOptions{}, h)
	found := false
	for name, b := range p.Files {
		text := string(b)
		if !strings.Contains(text, "systemd-hostnamed") && !strings.Contains(text, "systemd_hostnamed") {
			continue
		}
		found = true
		if strings.Contains(text, "systemd_hostnamed_state") || strings.Contains(text, "state: stopped") {
			t.Errorf("%s gives the unit started on demand a state:\n%s", name, text)
		}
	}
	if !found {
		t.Fatal("the unit changed by a drop-in is not exported")
	}
}

func TestExportFirewallRules(t *testing.T) {
	p := mustExport(t, ExportOptions{}, fixtureHost("web1"))
	tasks := string(p.Files["roles/firewall/tasks/main.yml"])
	for _, s := range []string{"community.general.ufw:", "ansible.posix.firewalld:", "permanent: true", "name: '{{ item.name | default(omit) }}'",
		"route: '{{ item.route | default(omit) }}'", "default: '{{ item.default }}'"} {
		if !strings.Contains(tasks, s) {
			t.Errorf("firewall tasks lack %q:\n%s", s, tasks)
		}
	}
	// One ufw rule of the host is left out: ufw stays off.
	if strings.Contains(tasks, "Enable ufw") {
		t.Errorf("ufw is enabled with a rule of the host left out:\n%s", tasks)
	}
	if !strings.Contains(string(p.Files["README.md"]), "FirewallRule/ufw: "+NotExportedUfwOff) {
		t.Error("the README does not say why ufw is left off")
	}
	d := string(p.Files["roles/firewall/defaults/main.yml"])
	var defaults map[string]any
	if err := yaml.Unmarshal(p.Files["roles/firewall/defaults/main.yml"], &defaults); err != nil {
		t.Fatal(err)
	}
	rules := map[string]string{}
	for _, r := range defaults["firewall_ufw_rules"].([]any) {
		m := r.(map[string]any)
		dir, port := fmt.Sprint(m["direction"]), fmt.Sprint(m["port"])
		if m["route"] == true {
			dir = "route"
		}
		if n, ok := m["name"]; ok {
			port = fmt.Sprint(n)
		}
		rules[dir+"/"+fmt.Sprint(m["proto"])+"/"+port] = fmt.Sprint(m["rule"])
	}
	want := map[string]string{"in/tcp/22": "allow", "in/tcp/6000:6010": "limit", "in/tcp/23": "deny", "out/udp/5353": "reject",
		"route/tcp/80": "allow", "in/<nil>/OpenSSH": "allow"}
	if !maps.Equal(rules, want) {
		t.Errorf("ufw rules = %v, want %v", rules, want)
	}
	var pols []string
	for _, r := range defaults["firewall_ufw_policies"].([]any) {
		m := r.(map[string]any)
		pols = append(pols, fmt.Sprint(m["direction"], "=", m["default"]))
	}
	if want := []string{"incoming=deny", "outgoing=allow"}; !slices.Equal(pols, want) {
		t.Errorf("ufw policies = %v, want %v", pols, want)
	}
	for _, s := range []string{"from_ip: 10.0.0.0/8", "port: \"6000:6010\"", "rule: limit", "comment: x11", "service: https", "zone: public"} {
		if !strings.Contains(d, s) {
			t.Errorf("firewall defaults lack %q:\n%s", s, d)
		}
	}
	readme := string(p.Files["README.md"])
	for _, s := range []string{"FirewallRule/firewalld/public/0aaaaaaaaaaa: " + NotExportedFirewalld, "FirewallRule/ufw/allow-80: " + NotExportedFirewallUfw} {
		if !strings.Contains(readme, s) {
			t.Errorf("README lacks %q", s)
		}
	}
	if strings.Contains(readme, "inet/filter/input/abc") {
		t.Error("a live kernel rule is listed without --all")
	}
	req := string(p.Files["requirements.yml"])
	if !strings.Contains(req, "ansible.posix") || !strings.Contains(req, "community.general") {
		t.Errorf("requirements.yml:\n%s", req)
	}
}

// TestExportEnablesUfwLast: when every ufw rule and policy of the host is
// exported, ufw is enabled, after the rules and then the policies.
func TestExportEnablesUfwLast(t *testing.T) {
	h := fixtureHost("web1")
	var items []v1alpha1.ObjectItem
	for _, it := range h.Objects.Items {
		if it.ID != "ufw/allow-80" {
			items = append(items, it)
		}
	}
	h.Objects = &v1alpha1.ObjectList{Target: "web1", Generation: 4, Items: items}
	p := mustExport(t, ExportOptions{}, h)
	tasks := string(p.Files["roles/firewall/tasks/main.yml"])
	rules, pols, on := strings.Index(tasks, "Add the ufw rules"), strings.Index(tasks, "Set the ufw default policies"), strings.Index(tasks, "Enable ufw")
	if rules < 0 || pols <= rules || on <= pols {
		t.Errorf("ufw tasks at %d, %d, %d: want the rules, then the policies, then Enable:\n%s", rules, pols, on, tasks)
	}
}

// TestClaimsOfAWholeFileWithoutEntries: a changed task that writes a
// whole cron file, on a host whose file holds no cron entry, reports the
// file missing and nothing else.
func TestClaimsOfAWholeFileWithoutEntries(t *testing.T) {
	objs := &v1alpha1.ObjectList{Target: "web1", Items: []v1alpha1.ObjectItem{}}
	task := TaskResult{Name: "Write", Action: "ansible.builtin.copy", Args: map[string]string{"dest": "/etc/cron.d/backup"}, Changed: true}
	hc := Compare("web1", objs, []TaskResult{task}, nil, "")
	var got []string
	for _, o := range hc.Objects {
		got = append(got, o.ID+" "+o.State)
	}
	if want := []string{"File//etc/cron.d/backup missing"}; !slices.Equal(got, want) {
		t.Errorf("objects = %q, want %q", got, want)
	}
}

func TestClaimsOfAPinnedPackage(t *testing.T) {
	objs := &v1alpha1.ObjectList{Target: "web1", Items: []v1alpha1.ObjectItem{
		obj("Package", "nginx", map[string]any{"manual": true}), obj("Package", "python3-libs", map[string]any{"manual": true})}}
	tasks := []TaskResult{
		{Name: "dnf", Action: "ansible.builtin.dnf", Args: map[string]string{"name": "nginx-1.24.0-1.el9,python3-libs-3.9.18"}},
		{Name: "apt", Action: "ansible.builtin.apt", Args: map[string]string{"name": "nginx=1.24.0-1"}},
	}
	hc := Compare("web1", objs, tasks, nil, "")
	for _, o := range hc.Objects {
		if o.State != StateInSync {
			t.Errorf("%s is %s, want inSync", o.ID, o.State)
		}
	}
	if hc.Counts.InSync != 2 {
		t.Errorf("in sync = %d, want 2: %+v", hc.Counts.InSync, hc.Objects)
	}
}

func TestExportAll(t *testing.T) {
	p := mustExport(t, ExportOptions{All: true}, fixtureHost("web1"))
	d := string(p.Files["roles/packages/defaults/main.yml"])
	for _, s := range []string{"- zlib1g", "- libssl3"} {
		if !strings.Contains(d, s) {
			t.Errorf("--all lacks %s:\n%s", s, d)
		}
	}
	if _, ok := p.Files["roles/files/files/etc/passwd"]; ok {
		t.Error("--all exports a file the system writes")
	}
}

// TestExportClaims checks the export against the check: the tasks a host
// runs claim exactly the objects the export says it manages.
func TestExportClaims(t *testing.T) {
	h := fixtureHost("web1")
	p := mustExport(t, ExportOptions{}, h)
	byID := map[string]*v1alpha1.ObjectItem{}
	for i := range h.Objects.Items {
		it := &h.Objects.Items[i]
		byID[it.Kind+"/"+it.ID] = it
	}
	claimed := map[string]bool{}
	for _, task := range p.Tasks["web1"] {
		cs, why := Claims(task)
		if why != "" {
			t.Errorf("task %s %v is not tracked: %s", task.Action, task.Args, why)
		}
		for _, c := range cs {
			for _, id := range matchClaim(c, h.Objects.Items, byID) {
				if byID[id] != nil {
					claimed[id] = true
				}
			}
		}
	}
	var got []string
	for id := range claimed {
		got = append(got, id)
	}
	sort.Strings(got)
	if want := p.Exported["web1"]; !slices.Equal(got, want) {
		t.Errorf("claimed:\n got %q\nwant %q", got, want)
	}
	// And the check finds nothing forgotten among what was exported.
	var tasks []TaskResult
	tasks = append(tasks, p.Tasks["web1"]...)
	hc := Compare("web1", h.Objects, tasks, nil, "")
	for _, o := range hc.Objects {
		if o.State == StateForgotten && slices.Contains(p.Exported["web1"], o.ID) {
			t.Errorf("%s exported but forgotten", o.ID)
		}
	}
}

func TestExportTwoHosts(t *testing.T) {
	a, b := fixtureHost("web1"), fixtureHost("web2")
	// web2: another app.conf, no nginx, one more package.
	b.Contents["/etc/app/app.conf"] = v1alpha1.FileContent{Data: []byte("listen 9090\n")}
	var items []v1alpha1.ObjectItem
	for _, it := range b.Objects.Items {
		if it.ID == "nginx.service" || it.ID == "nginx" {
			continue
		}
		items = append(items, it)
	}
	items = append(items, obj("Package", "htop", map[string]any{"version": "3", "manual": true, "origin": "http://deb.debian.org/debian bookworm/main"}))
	b.Objects = &v1alpha1.ObjectList{Target: "web2", Generation: 2, Items: items}
	p := mustExport(t, ExportOptions{}, a, b)

	if _, ok := p.Files["roles/system/files/etc/sysctl.d/90-app.conf"]; !ok {
		t.Error("the same sysctl file is not shared")
	}
	for _, h := range []string{"web1", "web2"} {
		if _, ok := p.Files["host_files/"+h+"/etc/app/app.conf"]; !ok {
			t.Errorf("the differing file is not in host_files/%s", h)
		}
		if _, ok := p.Files["host_files/"+h+"/etc/network/interfaces"]; ok {
			t.Errorf("the network file of %s is exported", h)
		}
	}
	if _, ok := p.Files["roles/files/files/etc/app/app.conf"]; ok {
		t.Error("a differing file is shared")
	}
	if _, ok := p.Files["roles/files/files/etc/network/interfaces"]; ok {
		t.Error("a host-specific file is shared")
	}
	site := string(p.Files["site.yml"])
	if !strings.Contains(site, "when: '''nginx'' in host_roles'") {
		t.Errorf("the host-only role has no condition:\n%s", site)
	}
	hv1, hv2 := string(p.Files["host_vars/web1.yml"]), string(p.Files["host_vars/web2.yml"])
	if !strings.Contains(hv1, "- nginx") || strings.Contains(hv2, "- nginx") {
		t.Errorf("host_roles:\n%s\n%s", hv1, hv2)
	}
	if !strings.Contains(hv2, "packages_names_host:\n  - htop") {
		t.Errorf("web2's own package:\n%s", hv2)
	}
	if d := string(p.Files["roles/packages/defaults/main.yml"]); !strings.Contains(d, "- tree") || strings.Contains(d, "htop") {
		t.Errorf("shared packages:\n%s", d)
	}
	for _, h := range []string{"web1", "web2"} {
		if _, ok := p.Exported[h]; !ok {
			t.Errorf("no objects for %s", h)
		}
	}
}

// vaultDecrypt decrypts an Ansible Vault 1.1 payload, for the test.
func vaultDecrypt(t *testing.T, password []byte, text string) []byte {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if lines[0] != vaultHeader {
		t.Fatalf("header %q", lines[0])
	}
	inner, err := hex.DecodeString(strings.Join(lines[1:], ""))
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(string(inner), "\n")
	salt, _ := hex.DecodeString(parts[0])
	mac, _ := hex.DecodeString(parts[1])
	ct, _ := hex.DecodeString(parts[2])
	keys, _ := pbkdf2.Key(sha256.New, string(password), salt, 10000, 80)
	m := hmac.New(sha256.New, keys[32:64])
	_, _ = m.Write(ct)
	if !hmac.Equal(m.Sum(nil), mac) {
		t.Fatal("HMAC does not match")
	}
	block, _ := aes.NewCipher(keys[:32])
	pt := make([]byte, len(ct))
	cipher.NewCTR(block, keys[64:80]).XORKeyStream(pt, ct)
	return pt[:len(pt)-int(pt[len(pt)-1])]
}

func TestVaultEncrypt(t *testing.T) {
	for _, plain := range []string{"", "x", "exactly sixteen!", secretConf} {
		v, err := VaultEncrypt([]byte("correct horse"), []byte(plain))
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range strings.Split(strings.TrimSpace(v), "\n") {
			if len(l) > 80 {
				t.Errorf("line longer than 80: %q", l)
			}
		}
		if got := string(vaultDecrypt(t, []byte("correct horse"), v)); got != plain {
			t.Errorf("round trip = %q, want %q", got, plain)
		}
	}
	if _, err := VaultEncrypt(nil, []byte("x")); err == nil {
		t.Error("an empty password is accepted")
	}
}

// The README names the users whose own files were not read, and a file
// that holds credentials is listed to move by hand, never exported.
func TestExportUsersFilesAndCredentials(t *testing.T) {
	h := fixtureHost("web1")
	h.Objects.Items = append(h.Objects.Items, file("/etc/app/id_ed25519", "0600", "none", false))
	h.Contents["/etc/app/id_ed25519"] = v1alpha1.FileContent{Reason: v1alpha1.ContentNotShownCredentials}
	for _, vault := range []bool{false, true} {
		opts := ExportOptions{}
		if vault {
			opts.Vault = func([]byte) (string, error) { return "$ANSIBLE_VAULT;1.1;AES256\n00", nil }
		}
		p := mustExport(t, opts, h)
		readme := string(p.Files["README.md"])
		for _, want := range []string{"## Users' own files", "- web1: deploy\n", "spec.discovery.userFiles",
			"File//etc/app/id_ed25519: content not kept: it holds credentials"} {
			if !strings.Contains(readme, want) {
				t.Errorf("vault %v: README lacks %q:\n%s", vault, want, readme)
			}
		}
		for n, b := range p.Files {
			if n != "README.md" && strings.Contains(n+string(b), "id_ed25519") {
				t.Errorf("vault %v: the key is exported in %s", vault, n)
			}
		}
	}

	h.Objects.Items = append(h.Objects.Items, file("/home/deploy/.bashrc", "0644", "none", false))
	h.Contents["/home/deploy/.bashrc"] = v1alpha1.FileContent{Data: []byte("alias ll='ls -l'\n")}
	if readme := string(mustExport(t, ExportOptions{}, h).Files["README.md"]); strings.Contains(readme, "## Users' own files") {
		t.Errorf("a user whose files were read is named:\n%s", readme)
	}
}

// A user's own files the target adds are exported with their owner,
// group and mode, after the users role, with the folders on their way
// made outer first; one only its owner may read is a secret.
func TestExportUserFiles(t *testing.T) {
	h := fixtureHost("web1")
	added := func(id string, st map[string]any) v1alpha1.ObjectItem {
		st["added"] = true
		st["owner"], st["group"] = "deploy", "deploy"
		return obj("File", id, st)
	}
	h.Objects.Items = append(h.Objects.Items,
		added("/home/deploy/.config", map[string]any{"type": "dir", "mode": "0755"}),
		added("/home/deploy/.config/git", map[string]any{"type": "dir", "mode": "0700"}),
		added("/home/deploy/.config/git/config", map[string]any{"type": "file", "mode": "0644", "ownership": "none"}),
		added("/home/deploy/.ssh/config", map[string]any{"type": "file", "mode": "0600", "ownership": "none"}),
		added("/home/deploy/.ssh/id_ed25519", map[string]any{"type": "file", "mode": "0600", "ownership": "none", "credentials": true}),
	)
	h.Contents["/home/deploy/.config/git/config"] = v1alpha1.FileContent{Data: []byte("[user]\n\tname = Deploy\n")}
	h.Contents["/home/deploy/.ssh/config"] = v1alpha1.FileContent{Reason: v1alpha1.ContentNotShownRestricted}
	p := mustExport(t, ExportOptions{}, h)
	var all strings.Builder
	for n, b := range p.Files {
		all.WriteString(n + "\n" + string(b) + "\n")
	}
	out := all.String()
	if !strings.Contains(out, "name = Deploy") {
		t.Errorf("the git settings are not exported:\n%s", out)
	}
	if strings.Contains(out, "User deploy") {
		t.Errorf("a file only its owner may read is exported in plain text")
	}
	vars := string(p.Files["roles/files/defaults/main.yml"]) + string(p.Files["host_vars/web1.yml"])
	outer, inner := strings.Index(vars, "path: /home/deploy/.config\n"), strings.Index(vars, "path: /home/deploy/.config/git\n")
	if outer < 0 || inner < outer {
		t.Errorf("folders not made outer first:\n%s", vars)
	}
	tasks := string(p.Files["roles/files/tasks/main.yml"])
	if i := strings.Index(tasks, "dest: /home/deploy/.ssh/config"); i < 0 || !strings.Contains(tasks[i:], "owner: deploy") || !strings.Contains(tasks[i:], `mode: "0600"`) {
		t.Errorf("owner or mode lost:\n%s", tasks)
	}
	site := string(p.Files["site.yml"])
	if u, f := strings.Index(site, "role: users"), strings.Index(site, "role: files"); u < 0 || f < u {
		t.Errorf("files do not come after users:\n%s", site)
	}
	readme := string(p.Files["README.md"])
	if !strings.Contains(readme, "/home/deploy/.ssh/config") {
		t.Errorf("README does not list the secret file")
	}
	if !strings.Contains(readme, "File//home/deploy/.ssh/id_ed25519: "+NotExportedCredentials) || strings.Contains(tasks, "id_ed25519") {
		t.Errorf("the key is not listed to move by hand, or is exported:\n%s", readme)
	}
}

// Only the users' files the target adds are in a check's scope, and
// never one that holds credentials.
func TestMeaningfulUserFiles(t *testing.T) {
	for _, tc := range []struct {
		st   map[string]any
		want bool
	}{
		{map[string]any{"type": "file", "added": true}, true},
		{map[string]any{"type": "file"}, false},
		{map[string]any{"type": "file", "added": true, "credentials": true}, false},
		{map[string]any{"type": "dir", "added": true}, false},
	} {
		it := obj("File", "/home/a/.bashrc", tc.st)
		if got, _ := meaningfulFile(&it); got != tc.want {
			t.Errorf("%v: meaningful = %v, want %v", tc.st, got, tc.want)
		}
	}
}
