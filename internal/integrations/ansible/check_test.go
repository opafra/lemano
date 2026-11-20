// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"reflect"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

func TestClaims(t *testing.T) {
	cases := []struct {
		name string
		task TaskResult
		want []Claim
		why  string
	}{
		{"apt", TaskResult{Action: "ansible.builtin.apt", Args: map[string]string{"name": "nginx,curl=7.88"}},
			[]Claim{{Kind: "Package", ID: "nginx"}, {Kind: "Package", ID: "curl"}}, ""},
		{"dnf absent", TaskResult{Action: "dnf", Args: map[string]string{"name": "telnet", "state": "absent"}},
			[]Claim{{Kind: "Package", ID: "telnet", Absent: true}}, ""},
		{"package from a file", TaskResult{Action: "ansible.builtin.apt", Args: map[string]string{"name": "/tmp/x.deb"}},
			nil, NotTrackedNoName},
		{"copy", TaskResult{Action: "ansible.builtin.copy", Args: map[string]string{"dest": "/etc/app//app.conf"}},
			[]Claim{{Kind: "File", ID: "/etc/app/app.conf"}}, ""},
		{"copy to a folder", TaskResult{Action: "copy", Args: map[string]string{"dest": "/etc/app/"}}, nil, NotTrackedNoName},
		{"template sudoers", TaskResult{Action: "ansible.builtin.template", Args: map[string]string{"dest": "/etc/sudoers.d/ops"}},
			[]Claim{{Kind: "File", ID: "/etc/sudoers.d/ops"}, {Kind: "SudoRule", ID: "/etc/sudoers.d/ops"}}, ""},
		{"copy cron file", TaskResult{Action: "ansible.builtin.copy", Args: map[string]string{"dest": "/etc/cron.d/backup"}},
			[]Claim{{Kind: "File", ID: "/etc/cron.d/backup"}, {Kind: "Cron", File: "/etc/cron.d/backup", Optional: true}}, ""},
		{"copy authorized keys", TaskResult{Action: "ansible.builtin.copy", Args: map[string]string{"dest": "/home/deploy/.ssh/authorized_keys"}},
			[]Claim{{Kind: "File", ID: "/home/deploy/.ssh/authorized_keys"}, {Kind: "SshAuthorizedKey", File: "/home/deploy/.ssh/authorized_keys", Optional: true}}, ""},
		{"copy sysctl file", TaskResult{Action: "ansible.builtin.copy", Args: map[string]string{"dest": "/etc/sysctl.d/90-app.conf"}},
			[]Claim{{Kind: "File", ID: "/etc/sysctl.d/90-app.conf"}, {Kind: "Sysctl", File: "/etc/sysctl.d/90-app.conf", Optional: true}}, ""},
		{"file absent", TaskResult{Action: "ansible.builtin.file", Args: map[string]string{"path": "/etc/old", "state": "absent"}},
			[]Claim{{Kind: "File", ID: "/etc/old", Absent: true}}, ""},
		{"lineinfile", TaskResult{Action: "ansible.builtin.lineinfile", Args: map[string]string{"path": "/etc/ssh/sshd_config"}},
			[]Claim{{Kind: "File", ID: "/etc/ssh/sshd_config", Part: true}}, ""},
		{"blockinfile", TaskResult{Action: "ansible.builtin.blockinfile", Args: map[string]string{"path": "/etc/hosts", "state": "absent"}},
			[]Claim{{Kind: "File", ID: "/etc/hosts", Part: true}}, ""},
		{"lineinfile sudoers", TaskResult{Action: "lineinfile", Args: map[string]string{"path": "/etc/sudoers"}},
			[]Claim{{Kind: "File", ID: "/etc/sudoers", Part: true}, {Kind: "SudoRule", ID: "/etc/sudoers", Part: true}}, ""},
		{"service", TaskResult{Action: "ansible.builtin.systemd_service", Args: map[string]string{"name": "nginx.service"}},
			[]Claim{{Kind: "Service", ID: "nginx"}}, ""},
		{"user", TaskResult{Action: "ansible.builtin.user", Args: map[string]string{"name": "deploy"}},
			[]Claim{{Kind: "User", ID: "deploy"}}, ""},
		{"group", TaskResult{Action: "ansible.builtin.group", Args: map[string]string{"name": "ops", "state": "absent"}},
			[]Claim{{Kind: "Group", ID: "ops", Absent: true}}, ""},
		{"authorized_key", TaskResult{Action: "ansible.posix.authorized_key", Args: map[string]string{"user": "deploy", "fingerprint": "SHA256:abc"}},
			[]Claim{{Kind: "SshAuthorizedKey", ID: "deploy/SHA256:abc"}}, ""},
		{"cron file", TaskResult{Action: "ansible.builtin.cron", Args: map[string]string{"name": "backup", "cron_file": "backup"}},
			[]Claim{{Kind: "Cron", File: "/etc/cron.d/backup", Part: true}, {Kind: "File", ID: "/etc/cron.d/backup", Part: true}}, ""},
		{"cron user", TaskResult{Action: "cron", Args: map[string]string{"name": "x", "user": "deploy"}},
			[]Claim{{Kind: "Cron", File: "/var/spool/cron/crontabs/deploy", Part: true}, {Kind: "Cron", File: "/var/spool/cron/deploy", Part: true}}, ""},
		{"ufw with comment", TaskResult{Action: "community.general.ufw", Args: map[string]string{"comment": "web"}},
			[]Claim{{Kind: "FirewallRule", Comment: "web"}}, ""},
		{"firewalld without comment", TaskResult{Action: "ansible.posix.firewalld", Args: map[string]string{}}, nil, NotTrackedNoName},
		{"ufw tuple", TaskResult{Action: "community.general.ufw", Args: map[string]string{"rule": "allow", "to_port": "6000:6010",
			"proto": "tcp", "from_ip": "10.0.0.0/8"}},
			[]Claim{{Kind: "FirewallRule", Fields: map[string]string{"backend": "ufw", "entry": "rule", "action": "accept",
				"direction": "in", "protocol": "tcp", "port": "6000-6010", "source": "10.0.0.0/8", "destination": ""}}}, ""},
		{"ufw any port", TaskResult{Action: "ufw", Args: map[string]string{"rule": "deny", "direction": "outgoing", "from_ip": "any"}},
			[]Claim{{Kind: "FirewallRule", Fields: map[string]string{"backend": "ufw", "entry": "rule", "action": "drop",
				"direction": "out", "protocol": "", "port": "", "source": "", "destination": ""}}}, ""},
		{"ufw deny, deleted", TaskResult{Action: "community.general.ufw", Args: map[string]string{"rule": "deny", "to_port": "23", "proto": "tcp", "delete": "true"}},
			[]Claim{{Kind: "FirewallRule", Absent: true, Fields: map[string]string{"backend": "ufw", "entry": "rule", "action": "drop",
				"direction": "in", "protocol": "tcp", "port": "23", "source": "", "destination": ""}}}, ""},
		{"ufw reject out", TaskResult{Action: "community.general.ufw", Args: map[string]string{"rule": "reject", "direction": "out", "to_port": "5353", "proto": "udp"}},
			[]Claim{{Kind: "FirewallRule", Fields: map[string]string{"backend": "ufw", "entry": "rule", "action": "reject",
				"direction": "out", "protocol": "udp", "port": "5353", "source": "", "destination": ""}}}, ""},
		{"ufw profile", TaskResult{Action: "community.general.ufw", Args: map[string]string{"rule": "allow", "name": "OpenSSH"}},
			[]Claim{{Kind: "FirewallRule", Fields: map[string]string{"backend": "ufw", "entry": "rule", "action": "accept",
				"direction": "in", "profile": "OpenSSH", "source": "", "destination": ""}}}, ""},
		{"ufw route", TaskResult{Action: "community.general.ufw", Args: map[string]string{"rule": "allow", "route": "true", "to_port": "80", "proto": "tcp"}},
			[]Claim{{Kind: "FirewallRule", Fields: map[string]string{"backend": "ufw", "entry": "rule", "action": "accept",
				"direction": "forward", "protocol": "tcp", "port": "80", "source": "", "destination": ""}}}, ""},
		{"ufw default policy", TaskResult{Action: "community.general.ufw", Args: map[string]string{"default": "deny", "direction": "incoming"}},
			[]Claim{{Kind: "FirewallRule", Fields: map[string]string{"backend": "ufw", "entry": "policy", "chain": "incoming", "policy": "drop"}}}, ""},
		{"ufw state only", TaskResult{Action: "community.general.ufw", Args: map[string]string{"state": "enabled"}},
			[]Claim{{Kind: "File", ID: ufwConf, Part: true}}, ""},
		{"firewalld service", TaskResult{Action: "ansible.posix.firewalld", Args: map[string]string{"zone": "dmz", "service": "https"}},
			[]Claim{{Kind: "FirewallRule", Fields: map[string]string{"backend": "firewalld", "entry": "rule", "zone": "dmz", "expression": "service https"}},
				{Kind: "File", ID: "/etc/firewalld/zones/dmz.xml", Part: true}}, ""},
		{"firewalld port, default zone, disabled", TaskResult{Action: "ansible.posix.firewalld", Args: map[string]string{"port": "8080/tcp", "state": "disabled"}},
			[]Claim{{Kind: "FirewallRule", Absent: true, Fields: map[string]string{"backend": "firewalld", "entry": "rule", "zone": "public", "expression": "port 8080/tcp"}},
				{Kind: "File", ID: "/etc/firewalld/zones/public.xml", Part: true}}, ""},
		{"sysctl", TaskResult{Action: "ansible.posix.sysctl", Args: map[string]string{"name": "vm.swappiness", "sysctl_file": "/etc/sysctl.d/90-x.conf"}},
			[]Claim{{Kind: "Sysctl", ID: "vm.swappiness"}, {Kind: "File", ID: "/etc/sysctl.d/90-x.conf", Part: true}}, ""},
		{"mount", TaskResult{Action: "ansible.posix.mount", Args: map[string]string{"path": "/srv/data"}},
			[]Claim{{Kind: "Mount", ID: "/srv/data"}}, ""},
		{"swap file", TaskResult{Action: "ansible.posix.mount", Args: map[string]string{"path": "none", "src": "/var//swapfile", "fstype": "swap"}},
			[]Claim{{Kind: "Swap", ID: "/var/swapfile"}}, ""},
		{"swap line without its fstype", TaskResult{Action: "ansible.posix.mount", Args: map[string]string{"path": "none", "src": "/swapfile"}},
			nil, NotTrackedNoName},
		{"swap by UUID, absent", TaskResult{Action: "mount", Args: map[string]string{"path": "none", "src": "UUID=1111-aaaa", "fstype": "swap", "state": "absent"}},
			[]Claim{{Kind: "Swap", ID: "UUID=1111-aaaa", Absent: true}}, ""},
		{"shell", TaskResult{Action: "ansible.builtin.shell"}, nil, NotTrackedCommand},
		{"other collection", TaskResult{Action: "acme.web.site"}, nil, NotTrackedUnmapped},
		{"unmapped builtin", TaskResult{Action: "ansible.builtin.unarchive"}, nil, NotTrackedUnmapped},
		{"skipped by when", TaskResult{Action: "copy", Skipped: true, SkipReason: "Conditional result was False"}, nil, ""},
		{"skipped in check mode", TaskResult{Action: "copy", Skipped: true, SkipReason: "check mode not supported"}, nil, NotTrackedSkipped},
		{"runs for real", TaskResult{Action: "copy", RunsForReal: true, Args: map[string]string{"dest": "/etc/x"}}, nil, NotTrackedRunsForReal},
		{"failed", TaskResult{Action: "service", Failed: true, Args: map[string]string{"name": "x"}}, nil, NotTrackedFailed},
		{"debug", TaskResult{Action: "ansible.builtin.debug"}, nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, why := Claims(c.task)
			if !reflect.DeepEqual(got, c.want) || why != c.why {
				t.Errorf("Claims = %+v, %q; want %+v, %q", got, why, c.want, c.why)
			}
		})
	}
}

func item(kind, id string, status map[string]any) v1alpha1.ObjectItem {
	return v1alpha1.ObjectItem{Kind: kind, ID: id, Status: status}
}

// hostObjects is a small host: a package installed by hand and one as a
// dependency, a config file changed from its package, an unowned file, a
// file as shipped, a folder, a user and a cron entry.
func hostObjects() *v1alpha1.ObjectList {
	return &v1alpha1.ObjectList{Target: "web1", Generation: 4, Items: []v1alpha1.ObjectItem{
		item("Package", "nginx", map[string]any{"manual": true}),
		item("Package", "htop", map[string]any{"manual": true}),
		item("Package", "libc6", map[string]any{"manual": false}),
		item("File", "/etc/nginx/nginx.conf", map[string]any{"type": "file", "ownership": "package", "packageModified": true}),
		item("File", "/etc/ssh/sshd_config", map[string]any{"type": "file", "ownership": "package", "packageModified": true}),
		item("File", "/etc/app.conf", map[string]any{"type": "file", "ownership": "none"}),
		item("File", "/etc/nanorc", map[string]any{"type": "file", "ownership": "package", "packageModified": false}),
		item("File", "/etc/nginx", map[string]any{"type": "dir"}),
		item("File", "/etc/passwd", map[string]any{"type": "file", "ownership": "none"}),
		item("File", "/etc/cron.d/backup-tmp", map[string]any{"type": "file", "ownership": "none"}),
		item("Cron", "/etc/cron.d/backup-tmp/abc", map[string]any{"file": "/etc/cron.d/backup-tmp"}),
		item("User", "root", map[string]any{"uid": float64(0), "system": true, "shell": "/bin/bash"}),
		item("User", "deploy", map[string]any{"uid": float64(1001), "system": false, "shell": "/bin/bash"}),
		item("User", "www-data", map[string]any{"uid": float64(33), "system": true, "shell": "/usr/sbin/nologin"}),
	}}
}

func TestCompare(t *testing.T) {
	tasks := []TaskResult{
		{Name: "Install nginx", Action: "ansible.builtin.apt", Role: "nginx", Path: "roles/nginx/tasks/main.yml:2", Args: map[string]string{"name": "nginx"}},
		{Name: "Deploy nginx.conf", Action: "ansible.builtin.template", Role: "nginx", Changed: true, Args: map[string]string{"dest": "/etc/nginx/nginx.conf"}},
		{Name: "Install fail2ban", Action: "ansible.builtin.apt", Role: "security", Changed: true, Args: map[string]string{"name": "fail2ban"}},
		{Name: "No root login", Action: "ansible.builtin.lineinfile", Role: "security", Args: map[string]string{"path": "/etc/ssh/sshd_config"}},
		{Name: "Reload", Action: "ansible.builtin.shell", Role: "nginx", Path: "roles/nginx/tasks/main.yml:9"},
		{Name: "Say", Action: "ansible.builtin.debug"},
	}
	diff := &v1alpha1.Diff{
		Objects:     v1alpha1.ObjectDiff{Fields: map[string][]v1alpha1.FieldChange{"File//etc/nginx/nginx.conf": {{Path: "/status/size", Op: v1alpha1.FieldReplace, From: []byte("1"), To: []byte("2")}}}},
		Attribution: []v1alpha1.Attribution{{ID: "File//etc/nginx/nginx.conf", Evidence: []v1alpha1.Evidence{{Source: "sudo", User: "alice"}}}},
	}
	hc := Compare("web1", hostObjects(), tasks, diff, "")
	states := map[string]string{}
	for _, o := range hc.Objects {
		states[o.ID] = o.State
	}
	want := map[string]string{
		"Package/nginx":                   StateInSync,
		"File//etc/nginx/nginx.conf":      StateDrifted,
		"Package/fail2ban":                StateMissing,
		"File//etc/ssh/sshd_config":       StateInSync,
		"Package/htop":                    StateForgotten,
		"File//etc/app.conf":              StateForgotten,
		"Cron//etc/cron.d/backup-tmp/abc": StateForgotten,
		"User/deploy":                     StateForgotten,
	}
	if !reflect.DeepEqual(states, want) {
		t.Errorf("states:\n got %v\nwant %v", states, want)
	}
	if hc.Counts != (CheckCounts{InSync: 2, Drifted: 1, Missing: 1, Forgotten: 4, NotTracked: 1}) {
		t.Errorf("counts = %+v", hc.Counts)
	}
	// Meaningful: htop, nginx, nginx.conf, sshd_config (managed in part),
	// app.conf, the cron entry, deploy; managed: nginx, nginx.conf,
	// sshd_config.
	if hc.Meaningful != 7 || hc.Managed != 3 || hc.Coverage == nil || *hc.Coverage != 42 {
		t.Errorf("coverage %v of %d meaningful, %d managed", hc.Coverage, hc.Meaningful, hc.Managed)
	}
	for _, o := range hc.Objects {
		switch o.ID {
		case "File//etc/nginx/nginx.conf":
			if len(o.Fields) != 1 || o.Attribution == nil || o.Task == nil || o.Task.Role != "nginx" {
				t.Errorf("drifted object without its detail: %+v", o)
			}
		case "File//etc/ssh/sshd_config":
			if !o.Part {
				t.Errorf("a file a lineinfile task manages is not managed in part: %+v", o)
			}
		}
	}
	text := CheckText([]string{"/p/site.yml", "users.yml"}, "", []HostCheck{hc}, RolesCoverage(map[string][]TaskResult{"web1": tasks}), nil, nil, nil)
	for _, s := range []string{
		"web1: 2 in sync, 1 drifted, 1 missing, 4 forgotten, 1 not tracked (coverage 42%)",
		`drifted   File//etc/nginx/nginx.conf  role nginx, task "Deploy nginx.conf"  changed by alice`,
		"~ /status/size: 1 -> 2",
		`missing   Package/fail2ban  role security, task "Install fail2ban"`,
		"forgotten Package/htop  installed by hand",
		`role nginx, task "Reload" (roles/nginx/tasks/main.yml:9): shell or command`,
		"role nginx: 2 of 3 tasks map to objects (66%)",
		"role security: 2 of 2 tasks map to objects (100%)",
		"not listed: 1 File (files as their package ships them)",
	} {
		if !strings.Contains(text, s) {
			t.Errorf("text lacks %q:\n%s", s, text)
		}
	}
	if strings.Contains(text, "Say") {
		t.Errorf("a debug task is in the text:\n%s", text)
	}
}

// TestCompareSelectedTasks: a run that selected tasks by tag lists no
// forgotten object and computes no coverage; in sync, drifted and missing
// stay.
func TestCompareSelectedTasks(t *testing.T) {
	tasks := []TaskResult{
		{Name: "Install nginx", Action: "apt", Args: map[string]string{"name": "nginx"}},
		{Name: "Install fail2ban", Action: "apt", Changed: true, Args: map[string]string{"name": "fail2ban"}},
	}
	hc := Compare("web1", hostObjects(), tasks, nil, SelectionTags)
	if hc.Counts.Forgotten != 0 || hc.Coverage != nil || hc.Counts.InSync != 1 || hc.Counts.Missing != 1 {
		t.Errorf("counts %+v, coverage %v", hc.Counts, hc.Coverage)
	}
	found := false
	for _, n := range hc.NotListed {
		if n.Kind == "Package" && n.Reason == "this run selected tasks by tag" && n.Count == 1 {
			found = true
		}
	}
	if !found {
		t.Errorf("htop is not counted for the tag selection: %+v", hc.NotListed)
	}
	text := CheckText([]string{"site.yml"}, SelectionTags, []HostCheck{hc}, nil, nil, nil, nil)
	if !strings.Contains(text, "forgotten: not listed, this run selected tasks by tag; coverage not computed\n") ||
		!strings.Contains(text, "(coverage n/a)") || strings.Contains(text, "managed by none") {
		t.Errorf("text:\n%s", text)
	}
}

// TestCompareSeveralPlaybooks: the tasks of every playbook of the run
// count; an object the second playbook manages is not forgotten.
func TestCompareSeveralPlaybooks(t *testing.T) {
	site := TaskResult{Name: "Install nginx", Action: "apt", Path: "/p/site.yml:3", Args: map[string]string{"name": "nginx"}}
	users := TaskResult{Name: "Deploy", Action: "user", Path: "/p/users.yml:3", Args: map[string]string{"name": "deploy"}}
	one := Compare("web1", hostObjects(), []TaskResult{site}, nil, "")
	both := Compare("web1", hostObjects(), []TaskResult{site, users}, nil, "")
	state := func(hc HostCheck, id string) string {
		for _, o := range hc.Objects {
			if o.ID == id {
				return o.State
			}
		}
		return ""
	}
	if state(one, "User/deploy") != StateForgotten || state(both, "User/deploy") != StateInSync {
		t.Errorf("User/deploy: %q with site.yml, %q with both", state(one, "User/deploy"), state(both, "User/deploy"))
	}
	text := CheckText([]string{"/p/site.yml", "/p/users.yml"}, "", []HostCheck{both}, nil, nil, nil, nil)
	if !strings.HasPrefix(text, "forgotten: managed by none of site.yml, users.yml\n") {
		t.Errorf("text:\n%s", text)
	}
}

func TestCompareSkippedIsNotInSync(t *testing.T) {
	tasks := []TaskResult{{Name: "Deploy", Action: "copy", Skipped: true, SkipReason: "check mode", Args: map[string]string{"dest": "/etc/app.conf"}}}
	hc := Compare("web1", hostObjects(), tasks, nil, "")
	for _, o := range hc.Objects {
		if o.ID == "File//etc/app.conf" && o.State != StateForgotten {
			t.Errorf("a file only a skipped task names is %s", o.State)
		}
	}
	if hc.Counts.InSync != 0 || len(hc.NotTracked) != 1 {
		t.Errorf("counts %+v, not tracked %+v", hc.Counts, hc.NotTracked)
	}
}

func TestCompareAbsent(t *testing.T) {
	tasks := []TaskResult{
		{Name: "No htop", Action: "apt", Changed: true, Args: map[string]string{"name": "htop", "state": "absent"}},
		{Name: "No telnet", Action: "apt", Args: map[string]string{"name": "telnet", "state": "absent"}},
	}
	hc := Compare("web1", hostObjects(), tasks, nil, "")
	got := map[string]string{}
	for _, o := range hc.Objects {
		got[o.ID] = o.State
	}
	if got["Package/htop"] != StateDrifted || got["Package/telnet"] != StateInSync {
		t.Errorf("states %v", got)
	}
}

func TestMeaningfulRules(t *testing.T) {
	byID := map[string]*v1alpha1.ObjectItem{}
	sudoers := item("File", "/etc/sudoers.d/ops", map[string]any{"ownership": "none"})
	byID["File//etc/sudoers.d/ops"] = &sudoers
	zone := item("File", "/etc/firewalld/zones/public.xml", map[string]any{"ownership": "none"})
	byID["File//etc/firewalld/zones/public.xml"] = &zone
	cases := []struct {
		it   v1alpha1.ObjectItem
		want bool
	}{
		{item("Package", "bash", map[string]any{"manual": true, "installedWithSystem": true}), false},
		{item("Package", "htop", map[string]any{"manual": true, "installedWithSystem": false, "section": "utils"}), true},
		{item("Package", "libssl3t64", map[string]any{"manual": true, "section": "libs"}), false},
		{item("Package", "libfoo1", map[string]any{"manual": true, "section": "universe/libs"}), false},
		{item("Package", "libold", map[string]any{"manual": true, "section": "oldlibs"}), false},
		{item("Package", "libsys", map[string]any{"manual": true, "section": "libdevel"}), true},
		{item("Service", "app", map[string]any{"fragmentPath": "/etc/systemd/system/app.service"}), true},
		{item("Service", "ssh", map[string]any{"fragmentPath": "/lib/systemd/system/ssh.service", "unitFileState": "enabled"}), false},
		{item("Service", "nginx", map[string]any{"fragmentPath": "/lib/systemd/system/nginx.service",
			"dropIns": []any{"/etc/systemd/system/nginx.service.d/override.conf"}}), true},
		{item("Service", "cron", map[string]any{"fragmentPath": "/lib/systemd/system/cron.service",
			"dropIns": []any{"/usr/lib/systemd/system/service.d/10-timeout-abort.conf"}}), false},
		{item("Group", "ops", map[string]any{"members": []any{"alice"}}), true},
		{item("Group", "adm", map[string]any{}), false},
		{item("SshAuthorizedKey", "alice/SHA256:x", nil), true},
		{item("SudoRule", "/etc/sudoers.d/ops", map[string]any{"entries": float64(1)}), true},
		{item("SudoRule", "/etc/sudoers", map[string]any{"entries": float64(3)}), false},
		{item("Cron", "/var/spool/cron/crontabs/alice/x", map[string]any{"file": "/var/spool/cron/crontabs/alice"}), true},
		{item("FirewallRule", "x", map[string]any{"entry": "rule", "backend": "ufw"}), true},
		{item("FirewallRule", "public/a", map[string]any{"entry": "rule", "backend": "firewalld", "zone": "public"}), true},
		{item("FirewallRule", "home/a", map[string]any{"entry": "rule", "backend": "firewalld", "zone": "home"}), false},
		{item("FirewallRule", "ip/nat/DOCKER/a", map[string]any{"entry": "rule", "backend": "nftables"}), false},
		{item("FirewallRule", "y", map[string]any{"entry": "policy"}), false},
		{item("Sysctl", "vm.swappiness", map[string]any{"source": "/etc/sysctl.d/90-x.conf"}), true},
		{item("Sysctl", "fs.x", map[string]any{"source": "/usr/lib/sysctl.d/50-default.conf"}), false},
		{item("Mount", "/srv", map[string]any{"inFstab": true}), true},
		{item("Mount", "/proc", map[string]any{"inFstab": false}), false},
		{item("User", "app", map[string]any{"uid": float64(998), "system": true, "shell": "/bin/bash"}), true},
		{item("File", "/etc/alternatives/editor", map[string]any{"type": "link", "ownership": "none"}), false},
		{item("File", "/usr/local/bin/x", map[string]any{"type": "file", "ownership": "none"}), true},
		{item("File", "/usr/local/lib/x", map[string]any{"type": "file", "ownership": "none"}), false},
		{item("File", "/etc/ufw/user.rules", map[string]any{"type": "file", "ownership": "none"}), false},
		{item("File", "/etc/ufw/ufw.conf", map[string]any{"type": "file", "ownership": "package", "packageModified": true}), false},
		{item("File", "/etc/ufw/before.rules", map[string]any{"type": "file", "ownership": "package", "packageModified": true}), true},
		{item("File", "/etc/pki/rpm-gpg/RPM-GPG-KEY-x", map[string]any{"type": "file", "ownership": "none"}), true},
		{item("File", "/etc/pki/tls/x", map[string]any{"type": "file", "ownership": "none"}), false},
		{item("Mount", "/", map[string]any{"inFstab": true}), false},
		{item("Mount", "/boot/efi", map[string]any{"inFstab": true}), false},
		{item("Mount", "/data", map[string]any{"inFstab": true}), true},
		{item("File", "/etc/netplan/50-cloud-init.yaml", map[string]any{"type": "file", "ownership": "none"}), false},
		{item("File", "/etc/apparmor.d/disable", map[string]any{"type": "missing", "ownership": "package", "packageModified": true}), false},
		{item("File", "/etc/ufw/before.rules", map[string]any{"type": "file", "ownership": "package", "packageModified": true}), true},
	}
	for _, c := range cases {
		if got, why := Meaningful(&c.it, byID); got != c.want || why == "" {
			t.Errorf("%s/%s: meaningful %v (%q), want %v", c.it.Kind, c.it.ID, got, why, c.want)
		}
	}
}

// With no host compared there is nothing to call forgotten.
func TestCheckTextNoForgottenHeaderWithoutHosts(t *testing.T) {
	got := CheckText([]string{"fail.yml"}, "", nil, nil, []string{"web1: the play failed"}, nil, nil)
	if strings.Contains(got, "forgotten") {
		t.Errorf("forgotten header with no compared host:\n%s", got)
	}
	if !strings.Contains(CheckText([]string{"a.yml"}, "", []HostCheck{{Host: "h"}}, nil, nil, nil, nil), "managed by none of a.yml") {
		t.Error("header missing with a compared host")
	}
}

// The network configuration and a package file that is missing are counted
// under a reason with the count visible in the report, never forgotten; the
// export and codify choose through the same comparison.
func TestCheckCountsNetworkAndMissingFilesUnderReasons(t *testing.T) {
	items := []v1alpha1.ObjectItem{
		item("File", "/etc/netplan/50-cloud-init.yaml", map[string]any{"type": "file", "ownership": "none"}),
		item("File", "/etc/apparmor.d/disable", map[string]any{"type": "missing", "ownership": "package", "packageModified": true}),
	}
	hc := CompareExplained("h", &v1alpha1.ObjectList{Target: "h", Items: items}, nil, nil, "", Explain{})
	if hc.Counts.Forgotten != 0 {
		t.Errorf("forgotten = %d: %+v", hc.Counts.Forgotten, hc.Objects)
	}
	got := map[string]int{}
	for _, r := range hc.NotListed {
		got[r.Reason] = r.Count
	}
	if got[reasonNetworkConfig] != 1 || got[reasonMissingPackageFile] != 1 {
		t.Errorf("not listed = %+v", hc.NotListed)
	}
	if !strings.Contains(CheckText([]string{"a.yml"}, "", []HostCheck{hc}, nil, nil, nil, nil), reasonNetworkConfig) {
		t.Error("the report does not show the counts")
	}
}
