// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"slices"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

func freshObj(kind, id string, status map[string]any) v1alpha1.ObjectItem {
	return v1alpha1.ObjectItem{Kind: kind, ID: id, Status: status}
}

func freshFile(p, mode, ownership string) v1alpha1.ObjectItem {
	return freshObj("File", p, map[string]any{"type": "file", "owner": "root", "group": "root", "mode": mode, "ownership": ownership})
}

func freshExport(t *testing.T, facts *v1alpha1.Facts, contents map[string]string, items ...v1alpha1.ObjectItem) *Project {
	t.Helper()
	c := map[string]v1alpha1.FileContent{}
	for p, s := range contents {
		c[p] = v1alpha1.FileContent{Data: []byte(s)}
	}
	p, err := Export([]ExportHost{{Host: "web1", Objects: &v1alpha1.ObjectList{Target: "web1", Items: items}, Contents: c, Facts: facts}}, ExportOptions{All: false})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// sshFacts says sshd listens on port on every address.
func sshFacts(port string) *v1alpha1.Facts {
	return &v1alpha1.Facts{Family: "debian", OS: &v1alpha1.OS{ID: "ubuntu", VersionID: "24.04", PrettyName: "Ubuntu 24.04 LTS"},
		SSH: &v1alpha1.SSH{Effective: map[string][]string{"port": {port}, "listenaddress": {"0.0.0.0:" + port, "[::]:" + port}}}}
}

// The package sources come before the packages, and the cache is refreshed
// before the packages are installed.
func TestExportSourcesBeforePackages(t *testing.T) {
	p := freshExport(t, nil, map[string]string{"/etc/apt/sources.list.d/x.sources": "Types: deb\nSigned-By: /etc/apt/keyrings/x.asc\n", "/etc/apt/keyrings/x.asc": "key\n"},
		freshFile("/etc/apt/sources.list.d/x.sources", "0644", "none"), freshFile("/etc/apt/keyrings/x.asc", "0644", "none"),
		freshObj("Package", "x-ce", map[string]any{"manual": true}))
	if got := p.Summary.Roles; !slices.Equal(got, []string{rolePackageSources, rolePackages}) {
		t.Errorf("roles = %q", got)
	}
	tasks := string(p.Files["roles/package_sources/tasks/main.yml"])
	write, flush := strings.Index(tasks, "Write /etc/apt/sources.list.d/x.sources"), strings.Index(tasks, "flush_handlers")
	if write < 0 || flush < write {
		t.Errorf("no flush after the writes:\n%s", tasks)
	}
	if !strings.Contains(tasks, "notify: "+notifyRefreshCache) {
		t.Errorf("a source does not refresh the cache:\n%s", tasks)
	}
	h := string(p.Files["roles/package_sources/handlers/main.yml"])
	for _, s := range []string{"ansible.builtin.apt:", "ansible.builtin.dnf:", "update_cache: true"} {
		if !strings.Contains(h, s) {
			t.Errorf("handlers lack %q:\n%s", s, h)
		}
	}
	site := string(p.Files["site.yml"])
	if !strings.Contains(site, "ignore_errors: '{{ ansible_check_mode }}'") {
		t.Errorf("check mode stops at what an earlier role would have done:\n%s", site)
	}
	src := site[strings.Index(site, "role: package_sources"):strings.Index(site, "role: packages")]
	if strings.Contains(src, "ignore_errors") {
		t.Errorf("the sources' own failures are ignored:\n%s", site)
	}
}

// An ID in the system range is not pinned; a regular one is.
func TestExportSystemIDs(t *testing.T) {
	p := freshExport(t, nil, nil,
		freshObj("User", "ops", map[string]any{"uid": 1001, "gid": 1001, "home": "/home/user", "shell": "/bin/bash", "groups": []any{"docker"}}),
		freshObj("User", "svc", map[string]any{"uid": 990, "gid": 988, "home": "/var/svc", "shell": "/bin/bash", "system": true}),
		freshObj("Group", "ops", map[string]any{"gid": 1001}),
		freshObj("Group", "docker", map[string]any{"gid": 988, "members": []any{"ops"}}))
	d := string(p.Files["roles/users/defaults/main.yml"])
	for _, s := range []string{"uid: 1001", "gid: 1001"} {
		if !strings.Contains(d, s) {
			t.Errorf("a regular ID is not kept (%s):\n%s", s, d)
		}
	}
	for _, s := range []string{"988", "990"} {
		if strings.Contains(d, s) {
			t.Errorf("a system ID %s is pinned:\n%s", s, d)
		}
	}
	if strings.Count(d, "system: true") != 2 {
		t.Errorf("the system account and group are not marked:\n%s", d)
	}
	if !slices.Contains(p.Exported["web1"], "Group/docker") {
		t.Errorf("exported = %v", p.Exported["web1"])
	}
}

func sshObjects() []v1alpha1.ObjectItem {
	return []v1alpha1.ObjectItem{
		freshFile("/etc/ssh/sshd_config", "0644", "package"),
		freshObj("FirewallRule", "in/tcp/2222", map[string]any{"backend": "ufw", "entry": "rule", "enabled": true, "action": "accept", "direction": "in",
			"protocol": "tcp", "port": "2222", "expression": "allow tcp 2222 0.0.0.0/0 any 0.0.0.0/0 in"}),
	}
}

// The SSH server's configuration is tested, written and in effect before
// the firewall is on.
func TestExportSSHBeforeFirewall(t *testing.T) {
	items := sshObjects()
	items[0].Status["packageModified"] = true
	p := freshExport(t, sshFacts("2222"), nil, items...)
	if got := p.Summary.Roles; !slices.Equal(got, []string{rolePackages, roleSSHServer, roleFirewall}) {
		t.Fatalf("roles = %q", got)
	}
	tasks := string(p.Files["roles/ssh_server/tasks/main.yml"])
	for _, s := range []string{"validate: /usr/sbin/sshd -t -f %s", "notify: " + notifySSHServer, "flush_handlers", "ansible.builtin.wait_for:"} {
		if !strings.Contains(tasks, s) {
			t.Errorf("ssh_server tasks lack %q:\n%s", s, tasks)
		}
	}
	if strings.Index(tasks, "flush_handlers") > strings.Index(tasks, "wait_for") {
		t.Errorf("the port is waited for before the handlers ran:\n%s", tasks)
	}
	h := string(p.Files["roles/ssh_server/handlers/main.yml"])
	last := -1
	for _, s := range []string{"/usr/sbin/sshd -t", "daemon_reload: true", "register: ssh_server_socket", "state: stopped", ".socket'", "state: restarted"} {
		i := strings.Index(h[max(last, 0):], s)
		if i < 0 {
			t.Fatalf("handlers lack %q after the steps before it:\n%s", s, h)
		}
		last = max(last, 0) + i
	}
	if !strings.Contains(string(p.Files["roles/ssh_server/defaults/main.yml"]), "- 2222") {
		t.Errorf("no port:\n%s", p.Files["roles/ssh_server/defaults/main.yml"])
	}
	if !strings.Contains(string(p.Files["roles/firewall/tasks/main.yml"]), "Enable ufw") {
		t.Errorf("ufw not enabled:\n%s", p.Files["roles/firewall/tasks/main.yml"])
	}
	readme := string(p.Files["README.md"])
	for _, s := range []string{"## The SSH port", "web1: 2222", "`ansible_port`"} {
		if !strings.Contains(readme, s) {
			t.Errorf("README lacks %q", s)
		}
	}
}

// ufw is left off when no exported rule lets in the SSH server's port.
func TestExportUfwOffWithoutSSHRule(t *testing.T) {
	p := freshExport(t, sshFacts("2200"), nil, sshObjects()[1])
	if strings.Contains(string(p.Files["roles/firewall/tasks/main.yml"]), "Enable ufw") {
		t.Errorf("ufw enabled with the SSH port shut:\n%s", p.Files["roles/firewall/tasks/main.yml"])
	}
	if !strings.Contains(string(p.Files["README.md"]), NotExportedUfwSSH) {
		t.Error("the README does not say why")
	}
}

// ufw's state files are not written back; its custom rules go out, and
// reload ufw.
func TestExportUfwFiles(t *testing.T) {
	content := map[string]string{"/etc/ufw/before.rules": "*filter\n", "/etc/ufw/ufw.conf": "ENABLED=yes\n", "/etc/ufw/user.rules": "x\n"}
	var items []v1alpha1.ObjectItem
	for _, p := range []string{"/etc/ufw/before.rules", "/etc/ufw/ufw.conf", "/etc/ufw/user.rules", "/etc/ufw/user6.rules"} {
		it := freshFile(p, "0644", "package")
		it.Status["packageModified"] = true
		items = append(items, it)
	}
	for _, all := range []bool{false, true} {
		c := map[string]v1alpha1.FileContent{}
		for p, s := range content {
			c[p] = v1alpha1.FileContent{Data: []byte(s)}
		}
		p, err := Export([]ExportHost{{Host: "web1", Objects: &v1alpha1.ObjectList{Items: items}, Contents: c}}, ExportOptions{All: all})
		if err != nil {
			t.Fatal(err)
		}
		for f, b := range p.Files {
			for _, s := range []string{"ufw.conf", "user.rules", "user6.rules"} {
				if strings.Contains(f, s) || strings.Contains(string(b), s) {
					t.Errorf("all=%v: %s holds %s", all, f, s)
				}
			}
		}
		tasks := string(p.Files["roles/firewall/tasks/main.yml"])
		if !strings.Contains(tasks, "Write /etc/ufw/before.rules") || !strings.Contains(tasks, "notify: "+notifyReloadUfw) {
			t.Errorf("all=%v: custom rules:\n%s", all, tasks)
		}
		if !strings.Contains(string(p.Files["roles/firewall/handlers/main.yml"]), "state: reloaded") {
			t.Errorf("all=%v: no reload", all)
		}
	}
}

// A local disk's mount is not exported; a network mount, tmpfs and a bind
// mount are.
func TestExportMounts(t *testing.T) {
	m := func(id, dev, fstype string) v1alpha1.ObjectItem {
		return freshObj("Mount", id, map[string]any{"inFstab": true, "mounted": true,
			"fstab": map[string]any{"device": dev, "fstype": fstype, "options": "defaults"}})
	}
	p := freshExport(t, nil, nil, m("/", "UUID=abc", "ext4"), m("/boot/efi", "/dev/disk/by-uuid/E6", "vfat"), m("/data", "LABEL=data", "xfs"),
		m("/srv", "nas:/srv", "nfs4"), m("/scratch", "tmpfs", "tmpfs"))
	hv := string(p.Files["host_vars/web1.yml"])
	for _, s := range []string{"UUID=abc", "by-uuid", "LABEL=data"} {
		if strings.Contains(hv, s) {
			t.Errorf("a local disk is exported (%s):\n%s", s, hv)
		}
	}
	for _, s := range []string{"nas:/srv", "src: tmpfs"} {
		if !strings.Contains(hv, s) {
			t.Errorf("%s is not exported:\n%s", s, hv)
		}
	}
	readme := string(p.Files["README.md"])
	if !strings.Contains(readme, "Mount//data: "+NotExportedMountDisk) {
		t.Errorf("README lacks the local disk:\n%s", readme)
	}
	// The boot mounts are not even forgotten: nothing to say about them.
	if strings.Contains(readme, "Mount//boot/efi") {
		t.Errorf("README lists a boot mount:\n%s", readme)
	}
}

// A swap file of fstab is made on the new machine, of its size; a
// partition and a swap turned on by hand are listed with their reason; a
// generator's swap is not even forgotten.
func TestExportSwaps(t *testing.T) {
	file := freshObj("Swap", "/var/swap", map[string]any{"active": true, "inFstab": true, "origin": "fstab", "type": "file",
		"fstab": map[string]any{"device": "/var/swap", "options": "sw,pri=5"},
		"file":  map[string]any{"sizeBytes": float64(3<<20 + 1), "mode": "0600", "owner": "root", "group": "root"}})
	inactive := freshObj("Swap", "/spare", map[string]any{"active": false, "inFstab": true, "origin": "fstab", "type": "file",
		"fstab": map[string]any{"device": "/spare", "options": "sw"},
		"live":  map[string]any{"device": "/spare", "sizeBytes": float64(1<<20 - swapHeader), "priority": float64(-2)}})
	part := freshObj("Swap", "UUID=1111-aaaa", map[string]any{"active": true, "inFstab": true, "origin": "fstab", "type": "partition",
		"fstab": map[string]any{"device": "UUID=1111-aaaa", "options": "sw"}})
	hand := freshObj("Swap", "/srv/hand", map[string]any{"active": true, "inFstab": false, "origin": "kernel", "type": "file"})
	zram := freshObj("Swap", "/dev/zram0", map[string]any{"active": true, "inFstab": false, "origin": "generator", "type": "partition"})
	p := freshExport(t, nil, nil, file, inactive, part, hand, zram)
	hv := string(p.Files["host_vars/web1.yml"])
	for _, s := range []string{"path: /var/swap", "size_mib: 4", "opts: sw,pri=5", "active: true", "path: /spare", "size_mib: 1"} {
		if !strings.Contains(hv, s) {
			t.Errorf("host_vars lacks %q:\n%s", s, hv)
		}
	}
	for _, s := range []string{"UUID=1111-aaaa", "/srv/hand", "zram"} {
		if strings.Contains(hv, s) {
			t.Errorf("%s is exported:\n%s", s, hv)
		}
	}
	tasks := string(p.Files["roles/system/tasks/main.yml"])
	for _, s := range []string{"creates: '{{ item.path }}'", "- mkswap", "- swapon", "fstype: swap", `mode: "0600"`, "item.item.active | default(false)"} {
		if !strings.Contains(tasks, s) {
			t.Errorf("tasks lack %q:\n%s", s, tasks)
		}
	}
	readme := string(p.Files["README.md"])
	for _, s := range []string{"Swap/UUID=1111-aaaa: " + NotExportedSwapDisk, "Swap//srv/hand: " + NotExportedSwapByHand} {
		if !strings.Contains(readme, s) {
			t.Errorf("README lacks %q:\n%s", s, readme)
		}
	}
	if strings.Contains(readme, "zram") {
		t.Errorf("README lists a generator's swap:\n%s", readme)
	}
	// The check sees the fstab task as managing the swap files: in sync.
	objs := &v1alpha1.ObjectList{Items: []v1alpha1.ObjectItem{file, inactive}}
	hc := Compare("web1", objs, p.Tasks["web1"], nil, "")
	if hc.Counts.InSync != 2 || hc.Counts.Forgotten != 0 {
		t.Errorf("check of the export: %+v", hc.Counts)
	}
	// Removed from the host: the task would change it, so it is missing.
	var tasksChanged []TaskResult
	for _, tr := range p.Tasks["web1"] {
		tr.Changed = true
		tasksChanged = append(tasksChanged, tr)
	}
	hc = Compare("web1", &v1alpha1.ObjectList{}, tasksChanged, nil, "")
	if hc.Counts.Missing != 2 {
		t.Errorf("check after removal: %+v", hc.Counts)
	}
}

// A swap of fstab is forgotten unless fstab came with the image.
func TestSwapOfTheImage(t *testing.T) {
	items := []v1alpha1.ObjectItem{
		freshObj("Swap", "/swapfile", map[string]any{"inFstab": true, "active": true, "origin": "fstab"}),
		freshObj("Swap", "/hand", map[string]any{"inFstab": false, "active": true, "origin": "kernel"}),
		freshObj("Swap", "/dev/zram0", map[string]any{"inFstab": false, "active": true, "origin": "generator"}),
	}
	objs := &v1alpha1.ObjectList{Items: items}
	state := func(ex Explain) int {
		return CompareExplained("h", objs, nil, nil, "", ex).Counts.Forgotten
	}
	if n := state(Explain{}); n != 2 {
		t.Errorf("without a fresh pass: %d forgotten, want 2", n)
	}
	if n := state(Explain{Image: true, TimesRead: true, FirstBoot: 100, ImageFiles: map[string]bool{"/etc/fstab": true}}); n != 1 {
		t.Errorf("fstab of the image: %d forgotten, want 1 (the swap turned on by hand)", n)
	}
}

func TestMountOfTheImage(t *testing.T) {
	items := []v1alpha1.ObjectItem{freshObj("Mount", "/data", map[string]any{"inFstab": true})}
	objs := &v1alpha1.ObjectList{Items: items}
	state := func(ex Explain) int {
		return CompareExplained("h", objs, nil, nil, "", ex).Counts.Forgotten
	}
	if n := state(Explain{}); n != 1 {
		t.Errorf("without a fresh pass: %d forgotten, want 1", n)
	}
	if n := state(Explain{Image: true, TimesRead: true, FirstBoot: 100, ImageFiles: map[string]bool{}}); n != 1 {
		t.Errorf("fstab changed after the first boot: %d forgotten, want 1", n)
	}
	if n := state(Explain{Image: true, TimesRead: true, FirstBoot: 100, ImageFiles: map[string]bool{"/etc/fstab": true}}); n != 0 {
		t.Errorf("fstab of the image: %d forgotten, want 0", n)
	}
}

func TestUnitExecs(t *testing.T) {
	got := unitExecs([]byte(`[Service]
ExecStartPre=-/usr/local/sbin/pre --x
ExecStart=/usr/local/sbin/app "a b"
ExecStart=
ExecStop=@/opt/stop stop
ExecReload=$CMD
ExecStartPost=relative
#ExecStart=/not/this
Environment=ExecStart=/not/that
ExecStart=/usr/local/sbin/app again
`))
	want := []string{"/usr/local/sbin/pre", "/usr/local/sbin/app", "/opt/stop"}
	if !slices.Equal(got, want) {
		t.Errorf("unitExecs = %q, want %q", got, want)
	}
}

// What a written unit runs goes with its service, with its mode; what
// cannot go is listed with the service named.
func TestExportWhatAServiceRuns(t *testing.T) {
	unit := "/etc/systemd/system/app.service"
	service := freshObj("Service", "app.service", map[string]any{"fragmentPath": unit, "activeState": "active", "unitFileState": "enabled"})
	bin := freshFile("/usr/local/sbin/big", "0755", "none")
	objs := []v1alpha1.ObjectItem{service, freshFile(unit, "0644", "none"), freshFile("/usr/local/sbin/app", "0750", "none"), bin,
		freshFile("/usr/local/sbin/owned", "0755", "package")}
	text := "[Service]\nExecStartPre=/usr/local/sbin/big\nExecStart=/usr/local/sbin/app\nExecStartPost=/usr/local/sbin/owned\nExecStopPost=/usr/bin/true\nExecStop=/opt/app/stop\n"

	list := &v1alpha1.ObjectList{Items: objs}
	first := ExportPaths(list, Explain{}, ExportOptions{})
	if !slices.Contains(first, unit) {
		t.Fatalf("paths = %q", first)
	}
	more := ExportExecPaths(list, Explain{}, ExportOptions{}, map[string]v1alpha1.FileContent{unit: {Data: []byte(text)}})
	if !slices.Equal(more, []string{"/usr/local/sbin/app", "/usr/local/sbin/big"}) {
		t.Errorf("programs to read = %q", more)
	}

	p, err := Export([]ExportHost{{Host: "web1", Objects: list, Contents: map[string]v1alpha1.FileContent{
		unit:                  {Data: []byte(text)},
		"/usr/local/sbin/app": {Reason: v1alpha1.ContentNotShownSecret, SecretRule: "credential"},
		"/usr/local/sbin/big": {Reason: v1alpha1.ContentNotShownBinary},
	}}}, ExportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	tasks := string(p.Files["roles/app/tasks/main.yml"])
	if !strings.Contains(tasks, "dest: /usr/local/sbin/app") || !strings.Contains(tasks, `mode: "0750"`) {
		t.Errorf("the program is not written with its mode:\n%s", tasks)
	}
	if !strings.Contains(tasks, "/usr/local/sbin/app") || !strings.Contains(string(p.Files["roles/app/tasks/start.yml"]), "Set the state of app") {
		t.Errorf("the service starts before its program is there:\n%s", tasks)
	}
	if !strings.Contains(string(p.Files["roles/app/defaults/main.yml"]), "app_content_usr_local_sbin_app") {
		t.Errorf("a program that looks like it holds secrets is not a variable:\n%s", p.Files["roles/app/defaults/main.yml"])
	}
	readme := string(p.Files["README.md"])
	for _, s := range []string{"File//usr/local/sbin/big: the service app runs it", "File//opt/app/stop: the service app runs it"} {
		if !strings.Contains(readme, s) {
			t.Errorf("README lacks %q:\n%s", s, readme)
		}
	}
	if strings.Contains(readme, "Nothing was left out") {
		t.Error("the README says nothing was left out")
	}
	if strings.Contains(readme, "/usr/bin/true") || strings.Contains(readme, "sbin/owned") {
		t.Errorf("a package's program is listed:\n%s", readme)
	}
}

// A handler restarts only what the export records as running.
func TestExportHandlerOfAStoppedService(t *testing.T) {
	unit := "/etc/systemd/system/app.service"
	p := freshExport(t, nil, map[string]string{unit: "[Service]\n"}, freshFile(unit, "0644", "none"),
		freshObj("Service", "app.service", map[string]any{"fragmentPath": unit, "activeState": "inactive", "unitFileState": "disabled"}))
	h := string(p.Files["roles/app/handlers/main.yml"])
	if !strings.Contains(h, "app_state | default('')) == 'started'") {
		t.Errorf("the handler can start a stopped service:\n%s", h)
	}
	if !strings.Contains(string(p.Files["roles/app/defaults/main.yml"]), "app_state: stopped") {
		t.Errorf("defaults:\n%s", p.Files["roles/app/defaults/main.yml"])
	}
}

// A unit that is enabled and not running keeps no state: stopping it would
// undo what the boot does and read as drift after a reboot.
func TestExportEnabledNotRunningKeepsNoState(t *testing.T) {
	unit := "/etc/systemd/system/once.service"
	p := freshExport(t, nil, map[string]string{unit: "[Service]\nType=oneshot\n"}, freshFile(unit, "0644", "none"),
		freshObj("Service", "once.service", map[string]any{"fragmentPath": unit, "activeState": "inactive", "unitFileState": "enabled"}))
	all := ""
	for k, v := range p.Files {
		if strings.HasPrefix(k, "roles/once/") {
			all += string(v)
		}
	}
	if strings.Contains(all, "once_state") || strings.Contains(all, "state: stopped") || strings.Contains(all, "state: started") {
		t.Errorf("an enabled unit that is not running gets a state:\n%s", all)
	}
	if !strings.Contains(all, "once_enabled: true") {
		t.Errorf("the unit is not kept enabled:\n%s", all)
	}
	if strings.Contains(all, "state: restarted") {
		t.Errorf("an enabled unit that is not running is restarted:\n%s", all)
	}
	notifiesHandled(t, p.Files)
}

// Every handler a task notifies exists in the project: Ansible stops a
// play at a notify it cannot resolve, for a service in any state.
func TestExportNotifiesHaveHandlers(t *testing.T) {
	unit := "/etc/systemd/system/app.service"
	for _, st := range []map[string]any{
		{"fragmentPath": unit, "activeState": "active", "unitFileState": "enabled"},
		{"fragmentPath": unit, "activeState": "inactive", "unitFileState": "enabled"},
		{"fragmentPath": unit, "activeState": "inactive", "unitFileState": "disabled"},
	} {
		p := freshExport(t, sshFacts("22"), map[string]string{unit: "[Service]\n"}, freshFile(unit, "0644", "none"),
			freshObj("Service", "app.service", st))
		notifiesHandled(t, p.Files)
	}
}

// notifiesHandled fails the test when a task of the project notifies a
// handler that no handler file names or listens for.
func notifiesHandled(t *testing.T, files map[string][]byte) {
	t.Helper()
	have := map[string]bool{}
	for k, v := range files {
		if !strings.HasSuffix(k, "/handlers/main.yml") {
			continue
		}
		for _, line := range strings.Split(string(v), "\n") {
			line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
			for _, key := range []string{"name: ", "listen: "} {
				if n, ok := strings.CutPrefix(line, key); ok {
					have[strings.Trim(n, `'"`)] = true
				}
			}
		}
	}
	for k, v := range files {
		if !strings.HasSuffix(k, "/tasks/main.yml") {
			continue
		}
		for _, line := range strings.Split(string(v), "\n") {
			if n, ok := strings.CutPrefix(strings.TrimSpace(line), "notify: "); ok {
				if n = strings.Trim(n, `'"`); !have[n] {
					t.Errorf("%s notifies %q, which no handler names", k, n)
				}
			}
		}
	}
}

func TestExportStatesTheRelease(t *testing.T) {
	p := freshExport(t, sshFacts("22"), map[string]string{"/etc/apt/sources.list": "deb x noble main\n"}, freshFile("/etc/apt/sources.list", "0644", "none"))
	readme := string(p.Files["README.md"])
	for _, s := range []string{"web1: Ubuntu 24.04 LTS (`ubuntu` 24.04), architecture", "A move between families"} {
		if !strings.Contains(readme, s) {
			t.Errorf("README lacks %q:\n%s", s, readme)
		}
	}
	if strings.Contains(readme, "## The SSH port") {
		t.Error("a section about the SSH port on port 22")
	}
}

func TestSourceKeys(t *testing.T) {
	deb822 := "Types: deb\nURIs: https://r.example/apt\nSigned-By: /usr/share/keyrings/a.gpg,\n /etc/apt/keyrings/b.gpg\nSuites: stable\n"
	oneLine := "deb [arch=amd64 signed-by=/usr/share/keyrings/c.gpg] https://r.example/apt stable main\n" +
		"deb [signed-by=/usr/share/keyrings/c.gpg] https://r.example/apt stable main\n" +
		"deb [signed-by=/etc/apt/../x.gpg] https://r.example/apt stable main\n" +
		"deb https://r.example/apt stable main\n"
	if got, want := sourceKeys([]byte(deb822)), []string{"/usr/share/keyrings/a.gpg", "/etc/apt/keyrings/b.gpg"}; !slices.Equal(got, want) {
		t.Errorf("deb822 = %q, want %q", got, want)
	}
	if got, want := sourceKeys([]byte(oneLine)), []string{"/usr/share/keyrings/c.gpg"}; !slices.Equal(got, want) {
		t.Errorf("one-line = %q, want %q", got, want)
	}
}

// A binary public key is written as it is, with its source and before the
// cache is refreshed; a keyring with a secret key is not, and a key a
// source names that is not exported is listed with that source.
func TestExportBinaryKeys(t *testing.T) {
	pub := string([]byte{0x99, 0x00, 0x02, 0xff, 0x00, 0xb4, 0x01, 'a'})
	src := "Types: deb\nSigned-By: /usr/share/keyrings/x.gpg\n"
	p := freshExport(t, nil, map[string]string{
		"/etc/apt/sources.list.d/x.sources": src, "/etc/apt/keyrings/y.gpg": pub, "/usr/share/keyrings/x.gpg": pub,
	},
		freshFile("/etc/apt/sources.list.d/x.sources", "0644", "none"), freshFile("/etc/apt/keyrings/y.gpg", "0644", "none"),
		freshFile("/usr/share/keyrings/x.gpg", "0644", "none"), freshFile("/etc/apt/trusted.gpg.d/z.gpg", "0644", "none"))
	for _, k := range []string{"/etc/apt/keyrings/y.gpg", "/usr/share/keyrings/x.gpg"} {
		if got := p.Files["roles/package_sources/files"+k]; string(got) != pub {
			t.Errorf("%s = %q, want the key byte for byte", k, got)
		}
	}
	tasks := string(p.Files["roles/package_sources/tasks/main.yml"])
	if !strings.Contains(tasks, "Write /usr/share/keyrings/x.gpg") || strings.Contains(tasks, "content:") {
		t.Errorf("the key is not written by copying the file:\n%s", tasks)
	}
	readme := string(p.Files["README.md"])
	// z.gpg has no content kept (a secret key, or not a key): named.
	if !strings.Contains(readme, "File//etc/apt/trusted.gpg.d/z.gpg") {
		t.Errorf("README lacks the key not exported:\n%s", readme)
	}
	if strings.Contains(readme, "names") && strings.Contains(readme, "x.gpg: the key") {
		t.Errorf("an exported key is listed as not exported:\n%s", readme)
	}
	// A key under /usr/share/keyrings with no record is a package's: the
	// kind reads every one that no package owns.
	p = freshExport(t, nil, map[string]string{"/etc/apt/sources.list.d/x.sources": src},
		freshFile("/etc/apt/sources.list.d/x.sources", "0644", "none"))
	if strings.Contains(string(p.Files["README.md"]), "x.gpg") {
		t.Errorf("a key with no record under /usr/share/keyrings is listed:\n%s", p.Files["README.md"])
	}
	// A key elsewhere is not read: it is named with its source.
	p = freshExport(t, nil, map[string]string{"/etc/apt/sources.list.d/x.sources": "Types: deb\nSigned-By: /opt/k/x.gpg\n"},
		freshFile("/etc/apt/sources.list.d/x.sources", "0644", "none"))
	if !strings.Contains(string(p.Files["README.md"]), "File//opt/k/x.gpg: the key that the source /etc/apt/sources.list.d/x.sources names") {
		t.Errorf("README lacks the key the source names:\n%s", p.Files["README.md"])
	}
	// A key a package owns comes with the package.
	p = freshExport(t, nil, map[string]string{"/etc/apt/sources.list.d/x.sources": src},
		freshFile("/etc/apt/sources.list.d/x.sources", "0644", "none"), freshFile("/usr/share/keyrings/x.gpg", "0644", "package"))
	if strings.Contains(string(p.Files["README.md"]), "x.gpg") {
		t.Errorf("a key of a package is listed:\n%s", p.Files["README.md"])
	}
}

// The network configuration is not exported, whatever the host holds, and
// the README says so.
func TestExportNetworkConfigIsNotExported(t *testing.T) {
	paths := []string{"/etc/netplan/50-cloud-init.yaml", "/etc/network/interfaces", "/etc/network/interfaces.d/eth0",
		"/etc/sysconfig/network-scripts/ifcfg-eth0", "/etc/NetworkManager/system-connections/wired.nmconnection", "/etc/systemd/network/10-eth.network"}
	contents := map[string]string{}
	var items []v1alpha1.ObjectItem
	for _, p := range paths {
		contents[p] = "match: macaddress: 00:11\n"
		items = append(items, freshFile(p, "0644", "none"))
	}
	p := freshExport(t, nil, contents, items...)
	readme := string(p.Files["README.md"])
	for _, f := range paths {
		if _, ok := p.Files["host_files/web1"+f]; ok {
			t.Errorf("%s is exported", f)
		}
		if !strings.Contains(readme, "File/"+f+": "+NotExportedNetwork) {
			t.Errorf("README lacks %s:\n%s", f, readme)
		}
	}
}

func TestExportSSHConfigNotifies(t *testing.T) {
	f := freshFile("/etc/ssh/sshd_config", "0644", "package")
	f.Status["packageModified"] = true
	p := freshExport(t, sshFacts("22"), nil, f)
	tasks := string(p.Files["roles/ssh_server/tasks/main.yml"])
	i := strings.Index(tasks, "Write /etc/ssh/sshd_config")
	if i < 0 {
		t.Fatalf("no task writes the SSH configuration:\n%s", tasks)
	}
	// The task that writes it asks for the handler, before the next task.
	task := tasks[i:]
	if j := strings.Index(task[1:], "- name:"); j >= 0 {
		task = task[:j+1]
	}
	if !strings.Contains(task, "notify: "+notifySSHServer) {
		t.Errorf("the task that writes the SSH configuration does not notify the handler:\n%s", task)
	}
}

func TestInKeyringFolder(t *testing.T) {
	for p, want := range map[string]bool{
		"/usr/share/keyrings/a.gpg": true, "/usr/share/keyrings/": false, "/usr/share/keyrings/sub/a.gpg": false,
		"/opt/a.gpg": false, "/etc/apt/keyrings/a.gpg": false,
	} {
		if got := inKeyringFolder(p); got != want {
			t.Errorf("inKeyringFolder(%q) = %v, want %v", p, got, want)
		}
	}
}

// The README says what does not move: containers by name and group, and the
// data of applications; a host with none says that only configuration moves.
func TestExportSaysWhatDoesNotMove(t *testing.T) {
	none := freshExport(t, nil, nil)
	if r := string(none.Files["README.md"]); !strings.Contains(r, "Lemano moves configuration, not application data.") {
		t.Errorf("README lacks the sentence:\n%s", r)
	}
	p := freshExport(t, nil, nil,
		freshObj("ContainerMount", "web/etc/x", map[string]any{"container": "web", "project": "stack", "source": "/srv/x", "destination": "/etc/x"}),
		freshObj("ContainerMount", "db/var/y", map[string]any{"container": "db", "source": "/srv/y", "destination": "/var/y"}))
	r := string(p.Files["README.md"])
	for _, s := range []string{"2 containers with folders mounted from the host (db, web)", "in the groups stack", "is not moved: each needs its own backup", "will not answer on a new machine"} {
		if !strings.Contains(r, s) {
			t.Errorf("README lacks %q:\n%s", s, r)
		}
	}
	if p.Summary.Containers != 2 {
		t.Errorf("Containers = %d", p.Summary.Containers)
	}
}

// ansible.cfg keeps Ansible's default SSH arguments and adds keepalives.
func TestExportWritesKeepalives(t *testing.T) {
	p := freshExport(t, nil, nil)
	cfg := string(p.Files["ansible.cfg"])
	for _, s := range []string{"-C -o ControlMaster=auto -o ControlPersist=60s", "ServerAliveInterval=15", "ServerAliveCountMax=4", "[defaults]\nforce_handlers = True\n"} {
		if !strings.Contains(cfg, s) {
			t.Errorf("ansible.cfg lacks %q:\n%s", s, cfg)
		}
	}
	if !strings.Contains(string(p.Files["README.md"]), "run the play again") {
		t.Error("README does not say the play is safe to run again")
	}
}

// ansible.cfg turns pipelining on in its SSH section, and the README says
// what it needs on the hosts and that the play turns it off by itself.
func TestExportTurnsOnPipelining(t *testing.T) {
	p := freshExport(t, nil, nil)
	cfg := string(p.Files["ansible.cfg"])
	section := cfg[strings.Index(cfg, "[ssh_connection]"):]
	if !strings.Contains(section, "\npipelining = True\n") {
		t.Errorf("ansible.cfg does not turn pipelining on in [ssh_connection]:\n%s", cfg)
	}
	readme := string(p.Files["README.md"])
	for _, s := range []string{"pipelining", "`requiretty`", "turns pipelining off for that host alone"} {
		if !strings.Contains(readme, s) {
			t.Errorf("README lacks %q", s)
		}
	}
}

// An empty file has no Data (it is omitted when empty): it is written empty,
// not left as a variable the user must define and not counted as encrypted.
func TestExportEmptySecretFileIsWrittenEmpty(t *testing.T) {
	item := freshFile("/etc/security/opasswd", "0600", "none")
	vault := func([]byte) (string, error) { return "!vault |\n  x", nil }
	p, err := Export([]ExportHost{{Host: "web1", Objects: &v1alpha1.ObjectList{Target: "web1", Items: []v1alpha1.ObjectItem{item}},
		Contents: map[string]v1alpha1.FileContent{"/etc/security/opasswd": {}}}}, ExportOptions{All: true, Vault: vault})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Summary.Secrets) != 0 {
		t.Errorf("an empty file is a secret variable: %+v", p.Summary.Secrets)
	}
	if _, ok := p.Files["roles/files/files/etc/security/opasswd"]; !ok {
		t.Errorf("the empty file is not written: %v", p.Files)
	}
}

// With every content asked for, a secret whose content cannot be given is not
// a variable to define and not counted as encrypted: it is named as left out.
func TestExportUnreadableSecretWithVaultIsNamed(t *testing.T) {
	item := freshFile("/etc/app/secret.conf", "0600", "none")
	vault := func([]byte) (string, error) { return "!vault |\n  x", nil }
	p, err := Export([]ExportHost{{Host: "web1", Objects: &v1alpha1.ObjectList{Target: "web1", Items: []v1alpha1.ObjectItem{item}},
		Contents: map[string]v1alpha1.FileContent{"/etc/app/secret.conf": {Reason: v1alpha1.ContentNotShownSecret}}}}, ExportOptions{All: true, Vault: vault})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Summary.Secrets) != 0 {
		t.Errorf("counted as a secret variable: %+v", p.Summary.Secrets)
	}
	if !strings.Contains(string(p.Files["README.md"]), "File//etc/app/secret.conf: content not kept") {
		t.Errorf("README does not name it:\n%s", p.Files["README.md"])
	}
}

// The fresh read of a container engine is used when there is one; without a
// fresh pass the README says it is not known.
func TestExportUsesTheFreshContainerRead(t *testing.T) {
	h := ExportHost{Host: "web1", Objects: &v1alpha1.ObjectList{Target: "web1"}, ContainersRead: true,
		Containers: &ContainerFacts{Engine: "docker", Running: 3, Images: []string{"nginx:1", "pg:16"}, MoreImages: 2, Groups: []string{"stack"}, Cluster: true, Volumes: 4, Networks: 1}}
	p, err := Export([]ExportHost{h}, ExportOptions{All: false})
	if err != nil {
		t.Fatal(err)
	}
	r := string(p.Files["README.md"])
	for _, s := range []string{"3 running containers from the images nginx:1, pg:16 and 2 more", "in the groups stack", "member of a cluster", "4 named volumes, 1 networks"} {
		if !strings.Contains(r, s) {
			t.Errorf("README lacks %q:\n%s", s, r)
		}
	}
	if p.Summary.Containers != 3 {
		t.Errorf("Containers = %d", p.Summary.Containers)
	}
	h.Containers, h.ContainersRead = nil, false
	p, _ = Export([]ExportHost{h}, ExportOptions{All: false})
	if !strings.Contains(string(p.Files["README.md"]), "were not read (`--no-refresh`)") {
		t.Errorf("README does not say the containers are unknown:\n%s", p.Files["README.md"])
	}
}
