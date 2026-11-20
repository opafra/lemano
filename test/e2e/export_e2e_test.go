// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/integrations/ansible/command"
)

// The hand changes the export tests make on revert-rocky. The RHEL
// family's image has the Python that Ansible's modules need.
const (
	exportDir     = "/etc/lemano-export"
	exportDropIn  = "/etc/systemd/system/crond.service.d/lemano-export.conf"
	exportUser    = "lemexp"
	exportSudoers = "/etc/sudoers.d/lemano-export"
	exportCron    = "/etc/cron.d/lemano-export"
	exportSysctl  = "/etc/sysctl.d/90-lemano-export.conf"
	exportKey     = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGxZA7V2AACp25jSZ5LeaWri2nR0Mg2BSetYui3aIde2 lemano-test"
	// exportKeyword is a word of the sudo rule: it must never be in an
	// exported file in plain text.
	exportKeyword = "NOPASSWD"
	// exportPackage is a dependency the lab's image added before the
	// container first booted: marked as installed by hand, it is still
	// part of the system image, exported only with --all.
	exportPackage = "cronie-anacron"
)

// exportUndo removes what the hand changes, or the apply of their export,
// leave on a host.
var exportUndo = fmt.Sprintf(`rm -rf %[1]s %[2]s %[3]s %[4]s %[5]s
rmdir /etc/systemd/system/crond.service.d /etc/sysctl.d 2>/dev/null || true
systemctl daemon-reload
userdel -r %[6]s 2>/dev/null || true
groupdel lemexpsys 2>/dev/null || true
groupdel lemexptaken 2>/dev/null || true
rm -f /etc/yum.repos.d/lemano-export.repo
sysctl -w net.ipv4.tcp_keepalive_time=7200 >/dev/null
rm -f /etc/firewalld/zones/public.xml /etc/firewalld/zones/public.xml.old
firewall-cmd -q --reload`, exportDir, exportDropIn, exportSudoers, exportCron, exportSysctl, exportUser)

// exportPort is the port of the firewalld rule the hand changes add.
const exportPort = "8443/tcp"

// exportCheckUnit is a one-shot service ordered after the firewall that
// fails unless the firewall already holds exportPort's rule: a project
// that starts it before the firewall role stops at its start.
const exportCheckUnit = "lemano-export-fwcheck"

// exportCheckUndo removes exportCheckUnit from a host.
var exportCheckUndo = fmt.Sprintf(`systemctl disable --now %[1]s.service 2>/dev/null || true
rm -f /etc/systemd/system/%[1]s.service
systemctl daemon-reload
systemctl reset-failed %[1]s.service 2>/dev/null || true`, exportCheckUnit)

// exportCheck writes exportCheckUnit on h, enables and starts it, and
// removes it when the test ends.
func exportCheck(h *revertHost) {
	h.t.Helper()
	h.cleanup(exportCheckUndo)
	h.root(fmt.Sprintf(`printf '%%s\n' '[Unit]' 'Description=Needs the firewall rule' 'After=firewalld.service' 'Wants=firewalld.service' \
'[Service]' 'Type=oneshot' 'RemainAfterExit=yes' 'ExecStart=/usr/bin/firewall-cmd -q --zone=public --query-port=%[2]s' \
'[Install]' 'WantedBy=multi-user.target' >/etc/systemd/system/%[1]s.service
systemctl daemon-reload && systemctl enable --now -q %[1]s.service`, exportCheckUnit, exportPort))
}

// handChanges makes one hand change of each kind on h and undoes them all
// when the test ends.
func handChanges(t *testing.T, h *revertHost) {
	t.Helper()
	h.cleanup(exportUndo + "\ndnf -C -q mark remove " + exportPackage + " >/dev/null")
	h.root(exportUndo)
	h.root(fmt.Sprintf(`dnf -C -q mark install %[9]s >/dev/null
mkdir -p %[1]s && printf 'listen = 8080\n' >%[1]s/app.conf && printf 'token = s3cr3t-export\n' >%[1]s/secret.conf && chmod 0600 %[1]s/secret.conf
mkdir -p /etc/systemd/system/crond.service.d && printf '[Service]\nEnvironment=LEMANO_EXPORT=1\n' >%[2]s && systemctl daemon-reload
groupadd -g 977 lemexpsys && useradd -m -u 1777 -G lemexpsys -s /bin/bash %[3]s && install -d -m 0700 -o %[3]s -g %[3]s /home/%[3]s/.ssh
printf '%%s\n' '%[7]s' >/home/%[3]s/.ssh/authorized_keys && chown %[3]s:%[3]s /home/%[3]s/.ssh/authorized_keys && chmod 0600 /home/%[3]s/.ssh/authorized_keys
printf '%[3]s ALL=(root) %[8]s: /usr/bin/true\n' >%[4]s && chmod 0440 %[4]s
printf '17 3 * * * root /bin/true\n' >%[5]s
mkdir -p /etc/sysctl.d && printf 'net.ipv4.tcp_keepalive_time = 600\n' >%[6]s && sysctl -p %[6]s >/dev/null
printf "[lemano-export]\nname=x\nbaseurl=file:///var/none\nenabled=0\n" >/etc/yum.repos.d/lemano-export.repo
firewall-cmd -q --permanent --zone=public --add-port=%[10]s && firewall-cmd -q --reload`,
		exportDir, exportDropIn, exportUser, exportSudoers, exportCron, exportSysctl, exportKey, exportKeyword, exportPackage, exportPort))
}

// reposAside sets the host's repositories aside until the test ends. The
// lab has no route out: without them, dnf finds the exported packages
// installed without reading a mirror. A server reaches its repositories.
func reposAside(h *revertHost) {
	h.t.Helper()
	h.cleanup("mv /root/lemano-export-repos/*.repo /etc/yum.repos.d/ && rmdir /root/lemano-export-repos")
	h.root("mkdir -p /root/lemano-export-repos && mv /etc/yum.repos.d/*.repo /root/lemano-export-repos/")
}

// tree lists the files under dir, relative and sorted.
func tree(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

// noPlainSecret fails when a file of the project holds a secret of the
// hand changes in plain text.
func noPlainSecret(t *testing.T, dir string) {
	t.Helper()
	for _, f := range tree(t, dir) {
		b := readFile(t, filepath.Join(dir, f))
		for _, s := range []string{"s3cr3t-export", exportKeyword, "AAAAC3NzaC1lZDI1NTE5AAAAIGxZA7V", "/bin/true"} {
			if strings.Contains(b, s) {
				t.Errorf("%s holds %q in plain text", f, s)
			}
		}
	}
}

// TestAnsibleExportRoundTrip makes one hand change of each kind on a host,
// exports it, applies the project to a clean host of the same image and
// checks that host against the project: everything exported is in sync,
// nothing drifted or missing. A service that needs the exported firewall
// rule starts in the same run. The project passes ansible-lint, and holds
// no secret in plain text, with or without --with-secrets.
func TestAnsibleExportRoundTrip(t *testing.T) {
	requirePlaybook(t)
	if _, err := exec.LookPath("ansible-lint"); err != nil {
		t.Skip("no ansible-lint on PATH: it runs in the image of lab/images/ansible-runner")
	}
	lab := newRevertLab(t)
	leaseExclusive(t, hostRevertRocky, hostRevertFresh)
	src := lab.host(t, hostRevertRocky, nil)
	fresh := lab.host(t, hostRevertFresh, nil)
	handChanges(t, src)
	exportCheck(src)
	// What the apply adds to the clean host is undone when the test ends.
	fresh.cleanup(exportUndo)
	fresh.cleanup(exportCheckUndo)
	fresh.root("groupadd -g 977 lemexptaken") // the ID the source gave its system group
	reposAside(fresh)

	e := newEnv(t)
	key := credentialPath(t, src.target.Credential)
	inventory := func(addr string) string {
		return fmt.Sprintf("all:\n  vars:\n    ansible_user: lemano\n    ansible_ssh_private_key_file: %s\n  hosts:\n    rec:\n      ansible_host: %s\n", key, addr)
	}
	w := newRecordWorld(t, e, inventory(src.target.Host))
	inv := filepath.Join(w.dir, "hosts.yml")
	e.expect(0, "ansible", "discover", "--accept-new-host-key", "-i", inv, "rec")

	// The default export: secrets are variables to define.
	plain := filepath.Join(w.dir, "plain")
	r := e.expect(0, "ansible", "export", "-i", inv, "--limit", "rec", "--out", plain)
	t.Logf("lemano ansible export --out plain:\n%s", r.Stdout)
	for _, s := range []string{"exported 1 host into " + plain, "secrets: ", "left as variables"} {
		if !strings.Contains(r.Stdout, s) {
			t.Errorf("summary lacks %q", s)
		}
	}
	noPlainSecret(t, plain)
	// What came with the system image, as the check's chain says, is not
	// exported by default: the package marked by hand before the first
	// boot, and an image file no package owns.
	for _, f := range tree(t, plain) {
		b := readFile(t, filepath.Join(plain, f))
		if strings.Contains(b, exportPackage) || strings.Contains(f, "BUILDTIME") || strings.Contains(b, "/etc/BUILDTIME") {
			t.Errorf("%s holds an object of the system image", f)
		}
	}
	readme := readFile(t, filepath.Join(plain, "README.md"))
	t.Logf("README.md of the default export:\n%s", readme)
	for _, s := range []string{"`users_content_etc_sudoers_d_lemano_export` | /etc/sudoers.d/lemano-export | rec",
		"`files_content_etc_lemano_export_secret_conf` | /etc/lemano-export/secret.conf | rec"} {
		if !strings.Contains(readme, s) {
			t.Errorf("README lacks %q", s)
		}
	}
	// The play stops at a variable to define, with its hint, before it
	// writes anything empty.
	w.write("fresh.yml", inventory(fresh.target.Host))
	// The applies run without the recording callback: the store's target
	// rec is the source host.
	// The project's own ansible.cfg, as its README runs it (with pipelining).
	apply := []string{"ANSIBLE_CONFIG=" + filepath.Join(plain, "ansible.cfg"), "ANSIBLE_HOST_KEY_CHECKING=False"}
	checked := w.run(apply, 0, "ansible-playbook", "-i", "fresh.yml", filepath.Join(plain, "site.yml"), "--check")
	if !strings.Contains(checked, "see README.md") || !strings.Contains(checked, "...ignoring") {
		t.Errorf("check mode does not name the variables to define:\n%s", checked)
	}
	stopped := w.run(apply, 2, "ansible-playbook", "-i", "fresh.yml", filepath.Join(plain, "site.yml"), "--tags", "role_users")
	if !strings.Contains(stopped, "see README.md") {
		t.Errorf("the play did not stop with the hint:\n%s", stopped)
	}

	// --with-secrets, with a vault password file.
	pw := filepath.Join(w.dir, "vault-pass")
	w.write("vault-pass", "correct horse battery staple\n")
	out := filepath.Join(w.dir, "exported")
	r = e.expect(0, "ansible", "export", "-i", inv, "--limit", "rec", "--out", out, "--with-secrets", "--vault-password-file", pw)
	t.Logf("lemano ansible export --with-secrets:\n%s", r.Stdout)
	if !strings.Contains(r.Stdout, "encrypted with Ansible Vault") {
		t.Errorf("summary:\n%s", r.Stdout)
	}
	noPlainSecret(t, out)
	t.Logf("the project:\n%s", strings.Join(tree(t, out), "\n"))
	for _, f := range []string{"roles/users/tasks/main.yml", "roles/crond/tasks/main.yml", "roles/system/tasks/main.yml", "roles/system/defaults/main.yml", "host_vars/rec.yml"} {
		t.Logf("%s:\n%s", f, readFile(t, filepath.Join(out, f)))
	}
	if !strings.Contains(readFile(t, filepath.Join(out, "host_vars", "rec.yml")), "!vault |") {
		t.Error("no Vault value in host_vars/rec.yml")
	}

	// ansible-lint, offline.
	lint := exec.CommandContext(t.Context(), "ansible-lint", "--offline", "--nocolor")
	lint.Dir = out
	lint.Env = append(os.Environ(), "HOME="+e.home, "ANSIBLE_CONFIG="+filepath.Join(w.dir, "ansible.cfg"))
	lintOut, err := lint.CombinedOutput()
	t.Logf("ansible-lint --offline:\n%s", lintOut)
	if err != nil {
		t.Errorf("ansible-lint: %v", err)
	}

	// A project pinned to the installed versions checks in sync on the
	// host it came from.
	pinned := filepath.Join(w.dir, "pinned")
	e.expect(0, "ansible", "export", "-i", inv, "--limit", "rec", "--out", pinned, "--pin-versions", "--all",
		"--with-secrets", "--vault-password-file", pw)
	imageFile := false
	for _, f := range tree(t, pinned) {
		imageFile = imageFile || strings.Contains(readFile(t, filepath.Join(pinned, f)), "/etc/BUILDTIME")
	}
	if !imageFile {
		t.Error("--all does not export the image file /etc/BUILDTIME")
	}
	if d := readFile(t, filepath.Join(pinned, "roles", "packages", "defaults", "main.yml")); !strings.Contains(d, exportPackage+"-") {
		t.Errorf("no pinned version:\n%s", d)
	}
	reposAside(src)
	e.setenv("ANSIBLE_CONFIG", filepath.Join(w.dir, "ansible.cfg"))
	pc := e.expect(0, "ansible", "check", filepath.Join(pinned, "site.yml"), "-i", inv, "--limit", "rec", "--tags", "role_packages",
		"--vault-password-file", pw, "--no-refresh", "-o", "json")
	var pr command.CheckReport
	if err := json.Unmarshal([]byte(pc.Stdout), &pr); err != nil {
		t.Fatalf("%v:\n%s", err, pc.Stdout)
	}
	if st := objectStates(t, pr)["Package/"+exportPackage]; st != "inSync" {
		t.Errorf("the pinned package is %q on its own host, want inSync", st)
	}

	// The service that needs the firewall's rule starts after the firewall
	// role.
	checkRole := strings.ReplaceAll(exportCheckUnit, "-", "_")
	site := readFile(t, filepath.Join(out, "site.yml"))
	if fw, start := strings.Index(site, "role: firewall"), strings.Index(site, "name: "+checkRole+"\n"); fw < 0 || start < fw {
		t.Errorf("the service %s does not start after the firewall role:\n%s", checkRole, site)
	}

	// The apply to the clean host, named rec in its own inventory, in one
	// run.
	applied := w.run(apply, 0, "ansible-playbook", "-i", "fresh.yml", filepath.Join(out, "site.yml"), "--vault-password-file", pw)
	t.Logf("ansible-playbook site.yml on the clean host:\n%s", applied)
	if got := strings.TrimSpace(fresh.root("systemctl is-active " + exportCheckUnit + ".service || true")); got != "active" {
		t.Errorf("%s on the clean host: %q, want active", exportCheckUnit, got)
	}

	// The check of the clean host, from a store of its own (the first
	// store's target rec is the source host).
	e2 := newEnv(t)
	w2 := newRecordWorld(t, e2, inventory(fresh.target.Host))
	e2.setenv("ANSIBLE_CONFIG", filepath.Join(w2.dir, "ansible.cfg"))
	e2.setenv("ANSIBLE_NOCOLOR", "1")
	rc := e2.expect(0, "ansible", "check", "--accept-new-host-key", filepath.Join(out, "site.yml"), "-i", filepath.Join(w2.dir, "hosts.yml"),
		"--vault-password-file", pw, "-o", "json")
	var report command.CheckReport
	if err := json.Unmarshal([]byte(rc.Stdout), &report); err != nil {
		t.Fatalf("%v:\n%s", err, rc.Stdout)
	}
	text := e2.expect(0, "ansible", "check", "--accept-new-host-key", filepath.Join(out, "site.yml"), "-i", filepath.Join(w2.dir, "hosts.yml"),
		"--vault-password-file", pw, "--no-refresh")
	t.Logf("lemano ansible check on the clean host:\n%s", text.Stdout)
	states := objectStates(t, report)
	hc := report.Hosts[0]
	if hc.Counts.Drifted != 0 || hc.Counts.Missing != 0 {
		t.Errorf("drifted %d, missing %d after the apply: %+v", hc.Counts.Drifted, hc.Counts.Missing, hc.Objects)
	}
	want := []string{
		"File/" + exportDir + "/app.conf", "File/" + exportDir + "/secret.conf", "File/" + exportDropIn,
		"Service/crond", "User/" + exportUser, "File//home/" + exportUser + "/.ssh/authorized_keys",
		"SudoRule/" + exportSudoers, "File/" + exportCron, "File/" + exportSysctl, "Sysctl/net.ipv4.tcp_keepalive_time",
		"File//etc/yum.repos.d/lemano-export.repo", "Group/lemexpsys",
		"Service/" + exportCheckUnit, "File//etc/systemd/system/" + exportCheckUnit + ".service",
	}
	if g := strings.TrimSpace(fresh.root("getent group lemexpsys | cut -d: -f3")); g == "977" || g == "" {
		t.Errorf("the system group's ID on the clean host: %q", g)
	}
	sources := readFile(t, filepath.Join(out, "roles", "package_sources", "tasks", "main.yml"))
	if !strings.Contains(sources, "/etc/yum.repos.d/lemano-export.repo") {
		t.Errorf("the package source is not in its role:\n%s", sources)
	}
	for _, id := range want {
		if states[id] != "inSync" {
			t.Errorf("%s is %q on the clean host, want inSync", id, states[id])
		}
	}
	if t.Failed() {
		t.Logf("objects compared: %+v", hc.Objects)
	}
	keys, cron, fw := false, false, false
	for id, s := range states {
		keys = keys || strings.HasPrefix(id, "SshAuthorizedKey/"+exportUser+"/") && s == "inSync"
		cron = cron || strings.HasPrefix(id, "Cron/"+exportCron) && s == "inSync"
		fw = fw || strings.HasPrefix(id, "FirewallRule/firewalld/public/") && s == "inSync"
	}
	if !keys || !cron || !fw {
		t.Errorf("the key (%v), the cron entry (%v) or the firewalld rule (%v) is not in sync: %v", keys, cron, fw, states)
	}
	sys := readFile(t, filepath.Join(out, "roles", "firewall", "defaults", "main.yml"))
	if !strings.Contains(sys, "port: "+exportPort) {
		t.Errorf("the firewalld rule is not exported:\n%s", sys)
	}
}

// TestAnsibleExportTwoHosts exports two hosts: a file both hold stays in
// the role, a file that differs goes to host_files/, a role only one host
// needs runs on that host alone.
func TestAnsibleExportTwoHosts(t *testing.T) {
	requirePlaybook(t)
	lab := newRevertLab(t)
	leaseExclusive(t, hostRevertRocky, hostRevertFresh)
	a := lab.host(t, hostRevertRocky, nil)
	b := lab.host(t, hostRevertFresh, nil)
	const dir = "/etc/lemano-export-two"
	for i, h := range []*revertHost{a, b} {
		undo := fmt.Sprintf("rm -rf %s %s; rmdir /etc/systemd/system/crond.service.d 2>/dev/null || true; systemctl daemon-reload", dir, exportDropIn)
		h.cleanup(undo)
		h.root(fmt.Sprintf("mkdir -p %[1]s && printf 'same everywhere\\n' >%[1]s/shared.conf && printf 'host %[2]d\\n' >%[1]s/differ.conf", dir, i))
	}
	a.root(fmt.Sprintf("mkdir -p /etc/systemd/system/crond.service.d && printf '[Service]\\nEnvironment=LEMANO_EXPORT=1\\n' >%s && systemctl daemon-reload", exportDropIn))

	e := newEnv(t)
	key := credentialPath(t, a.target.Credential)
	w := newRecordWorld(t, e, fmt.Sprintf("all:\n  vars:\n    ansible_user: lemano\n    ansible_ssh_private_key_file: %s\n  hosts:\n    one:\n      ansible_host: %s\n    two:\n      ansible_host: %s\n",
		key, a.target.Host, b.target.Host))
	inv := filepath.Join(w.dir, "hosts.yml")
	e.expect(0, "ansible", "discover", "--accept-new-host-key", "-i", inv)
	out := filepath.Join(w.dir, "two")
	r := e.expect(0, "ansible", "export", "-i", inv, "--out", out)
	t.Logf("lemano ansible export of two hosts:\n%s", r.Stdout)
	files := tree(t, out)
	t.Logf("the project:\n%s", strings.Join(files, "\n"))
	has := func(f string) bool {
		for _, x := range files {
			if x == f {
				return true
			}
		}
		return false
	}
	if !has("roles/files/files" + dir + "/shared.conf") {
		t.Error("the file both hosts hold is not in the role")
	}
	for _, h := range []string{"one", "two"} {
		if !has("host_files/" + h + dir + "/differ.conf") {
			t.Errorf("the differing file is not in host_files/%s", h)
		}
		t.Logf("host_vars/%s.yml:\n%s", h, readFile(t, filepath.Join(out, "host_vars", h+".yml")))
	}
	if has("roles/files/files" + dir + "/differ.conf") {
		t.Error("the differing file is shared")
	}
	site := readFile(t, filepath.Join(out, "site.yml"))
	if !strings.Contains(site, "crond'' in host_roles") {
		t.Errorf("the role only one host needs has no condition:\n%s", site)
	}
	one, two := readFile(t, filepath.Join(out, "host_vars", "one.yml")), readFile(t, filepath.Join(out, "host_vars", "two.yml"))
	if !strings.Contains(one, "- crond") || strings.Contains(two, "- crond") {
		t.Errorf("host_roles: one:\n%s\ntwo:\n%s", one, two)
	}
	// Both hosts run it in check mode, each secret to define named by its
	// hint; only a real run stops there.
	reposAside(a)
	reposAside(b)
	w.write("apply.cfg", "[defaults]\nhost_key_checking = False\n")
	ran := w.run([]string{"ANSIBLE_CONFIG=" + filepath.Join(w.dir, "apply.cfg")}, 0, "ansible-playbook", "-i", inv, filepath.Join(out, "site.yml"), "--check")
	for _, s := range []string{"ok: [one]", "ok: [two]", "see README.md"} {
		if !strings.Contains(ran, s) {
			t.Errorf("the check-mode run lacks %q:\n%s", s, ran)
		}
	}
}
