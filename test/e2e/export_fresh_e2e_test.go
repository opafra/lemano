// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/internal/integrations/ansible/command"
)

// freshPort is the SSH port the source host of the test moves to.
const freshPort = 2222

// freshRepo makes a package repository in a folder of the host, which
// stands for a third-party repository the host reaches over the network:
// it stays out of what is exported. The package makes a system group of
// its own when it installs. The lab has no route out, so the distribution's
// sources are set aside.
const freshRepo = `mkdir -p /root/aside
mv /etc/apt/sources.list.d/* /root/aside/ 2>/dev/null || true
[ ! -f /etc/apt/sources.list ] || mv /etc/apt/sources.list /root/aside/
d=/var/lemano-repo
mkdir -p $d/p/DEBIAN $d/p/usr/share/doc/lemano-demo
printf 'lemano demo\n' >$d/p/usr/share/doc/lemano-demo/README
printf 'Package: lemano-demo\nVersion: 1.0\nArchitecture: all\nMaintainer: Lab <lab@example.invalid>\nSection: admin\nDescription: demo\n' >$d/p/DEBIAN/control
printf '#!/bin/sh\ngetent group lemanodemo >/dev/null || groupadd -r lemanodemo\n' >$d/p/DEBIAN/postinst
chmod 0755 $d/p/DEBIAN/postinst
dpkg-deb --root-owner-group --build $d/p $d/lemano-demo_1.0_all.deb >/dev/null
rm -rf $d/p
{
	dpkg-deb -f $d/lemano-demo_1.0_all.deb
	printf 'Filename: ./lemano-demo_1.0_all.deb\nSize: %s\nSHA256: %s\n\n' \
		"$(stat -c %s $d/lemano-demo_1.0_all.deb)" "$(sha256sum $d/lemano-demo_1.0_all.deb | cut -d' ' -f1)"
} >$d/Packages
# The same repository laid out by release, as a third-party repository that
# names the release and the architecture of the host: the suite is the
# host's codename and the source lists its architecture.
cn=$(. /etc/os-release; echo $VERSION_CODENAME)
arch=$(dpkg --print-architecture)
for suite in "$cn" "$cn-updates"; do
	mkdir -p $d/dists/$suite/main/binary-$arch
	cp $d/Packages $d/dists/$suite/main/binary-$arch/Packages
printf 'Origin: lab\nSuite: %s\nCodename: %s\nArchitectures: %s\nComponents: main\nDate: Mon, 02 Nov 2026 00:00:00 UTC\nSHA256:\n %s %s main/binary-%s/Packages\n' \
	"$suite" "$suite" "$arch" "$(sha256sum $d/Packages | cut -d' ' -f1)" "$(stat -c %s $d/Packages)" "$arch" >$d/dists/$suite/Release
done
`

// freshRelease is the source of the release-named repository, on the source
// host alone: the new machine gets it from the exported project.
const freshRelease = `cn=$(. /etc/os-release; echo $VERSION_CODENAME)
arch=$(dpkg --print-architecture)
printf 'Types: deb\nURIs: file:/var/lemano-repo\nSuites: %s %s-updates\nComponents: main\nArchitectures: %s\nTrusted: yes\n' "$cn" "$cn" "$arch" >/etc/apt/sources.list.d/lemano-rel.sources
apt-get -q update >/dev/null
`

// freshSource sets up the source host as a person would.
var freshSource = fmt.Sprintf(`# Two binary public keys (a public key packet and a user ID, as a dearmored
# keyring holds them): one in a folder of keys, one that only the source names.
mkdir -p /etc/apt/keyrings /usr/share/keyrings /etc/netplan
printf '\231\000\002\377\000\264\001a' >/etc/apt/keyrings/lemano-demo.gpg
printf '\231\000\002\376\000\264\001b' >/usr/share/keyrings/lemano-demo2.gpg
printf 'network:\n  version: 2\n  ethernets:\n    ens99:\n      match:\n        macaddress: 00:11:22:33:44:55\n' >/etc/netplan/60-lemano-demo.yaml
chmod 0600 /etc/netplan/60-lemano-demo.yaml
printf 'deb [trusted=yes signed-by=/usr/share/keyrings/lemano-demo2.gpg] file:/var/lemano-repo ./\n' >/etc/apt/sources.list.d/lemano-demo.list
printf '# the key of the demo source\n' >/etc/apt/lemano-demo.note
apt-get -q update >/dev/null
groupadd -g 988 lemanodemo
DEBIAN_FRONTEND=noninteractive apt-get -q -y install lemano-demo >/dev/null
useradd -m -u 1500 -G lemanodemo -s /bin/bash deployer

printf '#!/bin/sh\nexec sleep 100000\n' >/usr/local/sbin/lemano-demo-run
chmod 0755 /usr/local/sbin/lemano-demo-run
printf '[Unit]\nDescription=demo\n[Service]\nExecStart=/usr/local/sbin/lemano-demo-run\n[Install]\nWantedBy=multi-user.target\n' >/etc/systemd/system/lemano-demo.service
printf '[Unit]\nDescription=stopped\n[Service]\nExecStart=/usr/local/sbin/lemano-demo-run\n' >/etc/systemd/system/lemano-stopped.service
systemctl daemon-reload
systemctl enable -q --now lemano-demo.service

printf '# a custom rule of this host\n' >>/etc/ufw/before.rules
ufw allow %[1]d/tcp >/dev/null
ufw default deny incoming >/dev/null

# systemd's socket decides where sshd listens, so sshd -T still says 22: the
# port is set by a drop-in of the socket, under a name nothing knows.
mkdir -p /etc/systemd/system/ssh.socket.d
printf '[Socket]\nListenStream=\nListenStream=0.0.0.0:%[1]d\nListenStream=[::]:%[1]d\n' >/etc/systemd/system/ssh.socket.d/zz-where-it-listens.conf
systemctl daemon-reload
ufw --force enable >/dev/null
# Answers the test, then moves the port: the test's own connection ends.
(sleep 1; systemctl stop ssh.service; systemctl restart ssh.socket) >/dev/null 2>&1 &
`, freshPort)

// freshUndo puts a host back: the two hosts are for this test alone, but a
// second run in the same lab needs them clean.
const freshUndo = `ufw --force reset >/dev/null || true
rm -f /etc/ufw/*.rules.* /etc/systemd/system/ssh.socket.d/zz-where-it-listens.conf /etc/systemd/system/lemano-*.service /usr/local/sbin/lemano-demo-run
rm -f /etc/apt/sources.list.d/lemano-demo.list /etc/apt/sources.list.d/lemano-rel.sources /etc/apt/lemano-demo.note /etc/apt/keyrings/lemano-demo.gpg /usr/share/keyrings/lemano-demo2.gpg /etc/netplan/60-lemano-demo.yaml
sed -i '/custom rule of this host/d' /etc/ufw/before.rules
systemctl stop lemano-demo.service 2>/dev/null || true
apt-get -q -y purge lemano-demo >/dev/null 2>&1 || true
userdel -r deployer 2>/dev/null || true
groupdel lemanodemo 2>/dev/null || true
groupdel takenid 2>/dev/null || true
rm -rf /var/lemano-repo
mv /root/aside/* /etc/apt/sources.list.d/ 2>/dev/null || true
rmdir /root/aside 2>/dev/null || true
(sleep 1; systemctl daemon-reload; systemctl stop ssh.service; systemctl restart ssh.socket) >/dev/null 2>&1 &
`

var recapChanged = regexp.MustCompile(`changed=(\d+)`)

// TestAnsibleExportFreshMachine follows the export's README on a machine
// that has nothing yet, as a user would, with no workaround: the source has
// a package from a source of its own, a system group that package makes, a
// service whose unit runs a program no package owns, a stopped service, and
// its SSH server on another port behind ufw. The new machine is on port 22,
// and the system group's ID is already taken there.
func TestAnsibleExportFreshMachine(t *testing.T) {
	requirePlaybook(t)
	if _, err := exec.LookPath("ansible-lint"); err != nil {
		t.Skip("no ansible-lint on PATH: it runs in the image of lab/images/ansible-runner")
	}
	lab := newRevertLab(t)
	// Enabling ufw changes kernel settings every network namespace shares.
	all := []string{hostExportSource, hostExportFresh}
	for _, l := range labHosts(t) {
		all = append(all, l.name)
	}
	leaseExclusive(t, all...)
	t.Cleanup(forgetBaselines)
	src := lab.host(t, hostExportSource, nil)
	fresh := lab.host(t, hostExportFresh, nil)

	// The target's port changes during the test, as the cleanup finds it.
	src.cleanup(freshUndo)
	fresh.cleanup(freshUndo)
	src.root(freshRepo)
	fresh.root(freshRepo + "groupadd -g 988 takenid\n")
	src.root(freshRelease)
	src.root(freshSource)
	src.target.Port = freshPort
	waitPort(t, src.target.Host, freshPort)

	e := newEnv(t)
	key := credentialPath(t, src.target.Credential)
	inventory := func(addr string, port int) string {
		return fmt.Sprintf("all:\n  vars:\n    ansible_user: lemano\n    ansible_ssh_private_key_file: %s\n  hosts:\n    rec:\n      ansible_host: %s\n      ansible_port: %d\n", key, addr, port)
	}
	w := newRecordWorld(t, e, inventory(src.target.Host, freshPort))
	inv := filepath.Join(w.dir, "hosts.yml")
	e.expect(0, "ansible", "discover", "--accept-new-host-key", "-i", inv, "rec")
	// A pass that loses a fact is partial; this host (a socket drop-in,
	// ufw, a container engine) must be read whole.
	if out := e.expect(0, "history", "rec", "--passes").Stdout; strings.Contains(out, "partial") || strings.Contains(out, "not reported") {
		t.Errorf("the first pass is not complete:\n%s", out)
	}
	w.write("vault-pass", "correct horse battery staple\n")
	pw := filepath.Join(w.dir, "vault-pass")
	out := filepath.Join(w.dir, "exported")
	r := e.expect(0, "ansible", "export", "-i", inv, "--limit", "rec", "--out", out, "--with-secrets", "--vault-password-file", pw)
	t.Logf("lemano ansible export:\n%s", r.Stdout)
	readme := readFile(t, filepath.Join(out, "README.md"))
	t.Logf("README.md:\n%s", readme)
	for _, s := range []string{"## The SSH port", "`ansible_port`", "## Where it comes from", "Ubuntu"} {
		if !strings.Contains(readme, s) {
			t.Errorf("README lacks %q", s)
		}
	}
	for _, f := range []string{"site.yml", "roles/ssh_server/tasks/main.yml", "roles/ssh_server/handlers/main.yml", "roles/firewall/tasks/main.yml",
		"roles/package_sources/tasks/main.yml", "roles/users/defaults/main.yml", "roles/lemano_demo/tasks/main.yml"} {
		t.Logf("%s:\n%s", f, readFile(t, filepath.Join(out, f)))
	}
	site := readFile(t, filepath.Join(out, "site.yml"))
	order := []string{"role: package_sources", "role: packages", "role: users", "role: lemano_demo", "role: ssh_server", "role: firewall"}
	last := -1
	for _, s := range order {
		i := strings.Index(site, s)
		if i <= last {
			t.Errorf("site.yml: %q out of order:\n%s", s, site)
		}
		last = i
	}
	for f := range map[string]bool{"roles/firewall/files/etc/ufw/ufw.conf": true, "roles/firewall/files/etc/ufw/user.rules": true} {
		if _, err := os.Stat(filepath.Join(out, f)); err == nil {
			t.Errorf("ufw's own state file %s is exported", f)
		}
	}
	// The keys are written as files, byte for byte, with the source; the
	// network configuration is left out and named.
	for _, k := range []string{"roles/package_sources/files/etc/apt/keyrings/lemano-demo.gpg", "roles/package_sources/files/usr/share/keyrings/lemano-demo2.gpg"} {
		if _, err := os.Stat(filepath.Join(out, k)); err != nil {
			t.Errorf("the key %s is not exported: %v", k, err)
		}
	}
	// A source that names the host's release and architecture is a template
	// that names the new machine's release, without the architecture.
	tpl := readFile(t, filepath.Join(out, "roles/package_sources/templates/etc/apt/sources.list.d/lemano-rel.sources.j2"))
	if !strings.Contains(tpl, "Suites: {{ ansible_facts.distribution_release }} {{ ansible_facts.distribution_release }}-updates") || strings.Contains(tpl, "Architectures") {
		t.Errorf("the release source:\n%s", tpl)
	}
	if !strings.Contains(readme, "File//etc/netplan/60-lemano-demo.yaml") {
		t.Errorf("README does not name the network configuration")
	}
	if got := readFile(t, filepath.Join(out, "roles/package_sources/tasks/main.yml")); strings.Contains(got, "netplan") {
		t.Errorf("a task writes the network configuration:\n%s", got)
	}
	if u := readFile(t, filepath.Join(out, "roles", "users", "defaults", "main.yml")); strings.Contains(u, "988") || !strings.Contains(u, "uid: 1500") {
		t.Errorf("IDs of the users role:\n%s", u)
	}

	lint := exec.CommandContext(t.Context(), "ansible-lint", "--offline", "--nocolor", "--profile", "production")
	lint.Dir = out
	lint.Env = append(os.Environ(), "HOME="+e.home, "ANSIBLE_CONFIG="+filepath.Join(w.dir, "ansible.cfg"))
	lintOut, err := lint.CombinedOutput()
	if err != nil {
		t.Errorf("ansible-lint: %v\n%s", err, lintOut)
	}

	// The README's order on the new machine, on the port it has now.
	w.write("fresh.yml", inventory(fresh.target.Host, 22))
	// The project's own ansible.cfg, as its README runs it (with pipelining).
	apply := []string{"ANSIBLE_CONFIG=" + filepath.Join(out, "ansible.cfg"), "ANSIBLE_HOST_KEY_CHECKING=False", "ANSIBLE_NOCOLOR=1"}
	checked := w.run(apply, 0, "ansible-playbook", "-i", "fresh.yml", filepath.Join(out, "site.yml"), "--check", "--diff", "--vault-password-file", pw)
	t.Logf("--check on the new machine:\n%s", tail(checked, 40))
	applied := w.run(apply, 0, "ansible-playbook", "-i", "fresh.yml", filepath.Join(out, "site.yml"), "--vault-password-file", pw)
	t.Logf("the first run:\n%s", tail(applied, 60))

	// Reached through the firewall, on the exported port alone.
	fresh.target.Port = freshPort
	waitPort(t, fresh.target.Host, freshPort)
	if c, err := net.DialTimeout("tcp", net.JoinHostPort(fresh.target.Host, "22"), 3*time.Second); err == nil {
		_ = c.Close()
		t.Error("port 22 still answers on the new machine")
	}
	for _, c := range []struct{ script, want string }{
		{"ufw status | head -1", "Status: active"},
		{"systemctl is-active lemano-demo.service", "active"},
		{"stat -c %a /usr/local/sbin/lemano-demo-run", "755"},
		{"grep -c 'custom rule of this host' /etc/ufw/before.rules", "1"},
		{"systemctl is-enabled ssh.socket", "enabled"},
		{"systemctl is-active lemano-stopped.service || true", "inactive"},
		{"getent group takenid | cut -d: -f3", "988"},
		{"id -nG deployer | tr ' ' '\\n' | grep -c lemanodemo", "1"},
	} {
		if got := strings.TrimSpace(fresh.root(c.script)); got != c.want {
			t.Errorf("%s: %q, want %q", c.script, got, c.want)
		}
	}
	// The new machine's source names its own release. Both lab hosts run the
	// same release: another release and another CPU are for a real server.
	if got := strings.TrimSpace(fresh.root(`. /etc/os-release; grep -c "^Suites: $VERSION_CODENAME $VERSION_CODENAME-updates$" /etc/apt/sources.list.d/lemano-rel.sources; grep -c Architectures /etc/apt/sources.list.d/lemano-rel.sources || true`)); got != "1\n0" {
		t.Errorf("the release source on the new machine: %q", got)
	}
	for _, k := range []string{"/etc/apt/keyrings/lemano-demo.gpg", "/usr/share/keyrings/lemano-demo2.gpg"} {
		sum := "sha256sum " + k + " | cut -d' ' -f1"
		if want, got := strings.TrimSpace(src.root(sum)), strings.TrimSpace(fresh.root(sum)); want == "" || got != want {
			t.Errorf("key %s: %q on the new machine, want %q", k, got, want)
		}
	}
	if got := strings.TrimSpace(fresh.root("ls /etc/netplan | grep -c lemano-demo || true")); got != "0" {
		t.Errorf("the network configuration reached the new machine: %q", got)
	}
	if g := strings.TrimSpace(fresh.root("getent group lemanodemo | cut -d: -f3")); g == "988" || g == "" {
		t.Errorf("the system group's ID on the new machine: %q", g)
	}

	// The second run changes nothing, with the inventory on the new port as
	// the README says.
	w.write("fresh.yml", inventory(fresh.target.Host, freshPort))
	second := w.run(apply, 0, "ansible-playbook", "-i", "fresh.yml", filepath.Join(out, "site.yml"), "--vault-password-file", pw)
	t.Logf("the second run:\n%s", tail(second, 8))
	if m := recapChanged.FindStringSubmatch(second); m == nil || m[1] != "0" {
		t.Errorf("the second run changed something:\n%s", second)
	}

	// The check of the new machine, from a store of its own.
	e2 := newEnv(t)
	w2 := newRecordWorld(t, e2, inventory(fresh.target.Host, freshPort))
	e2.setenv("ANSIBLE_CONFIG", filepath.Join(w2.dir, "ansible.cfg"))
	e2.setenv("ANSIBLE_NOCOLOR", "1")
	hosts2 := filepath.Join(w2.dir, "hosts.yml")
	rc := e2.expect(0, "ansible", "check", "--accept-new-host-key", filepath.Join(out, "site.yml"), "-i", hosts2,
		"--vault-password-file", pw, "-o", "json")
	var report command.CheckReport
	if err := json.Unmarshal([]byte(rc.Stdout), &report); err != nil {
		t.Fatalf("%v:\n%s", err, rc.Stdout)
	}
	states := objectStates(t, report)
	hc := report.Hosts[0]
	t.Logf("the check: %+v, coverage %d%%", hc.Counts, *hc.Coverage)
	for _, o := range hc.Objects {
		if o.State == "forgotten" {
			t.Logf("forgotten: %s (%s)", o.ID, o.Reason)
		}
		if o.State == "drifted" || o.State == "missing" {
			t.Errorf("%s is %s", o.ID, o.State)
		}
		if strings.HasPrefix(o.ID, "Mount/") {
			t.Errorf("a mount is compared: %+v", o)
		}
	}
	for _, id := range []string{"Package/lemano-demo", "Group/lemanodemo", "User/deployer", "Service/lemano-demo",
		"File//usr/local/sbin/lemano-demo-run", "File//etc/systemd/system/ssh.socket.d/zz-where-it-listens.conf",
		"File//etc/apt/keyrings/lemano-demo.gpg", "File//usr/share/keyrings/lemano-demo2.gpg",
		"File//etc/apt/sources.list.d/lemano-rel.sources"} {
		if states[id] != "inSync" {
			t.Errorf("%s is %q on the new machine, want inSync", id, states[id])
		}
	}

	// A play that fails is no comparison: the check says where, and exits 7.
	w2.write("fails.yml", "---\n- name: Fails\n  hosts: all\n  tasks:\n    - name: Stop here\n      ansible.builtin.fail:\n        msg: stopped\n    - name: Not reached\n      ansible.builtin.package:\n        name: lemano-demo\n")
	failed := e2.expect(7, "ansible", "check", filepath.Join(w2.dir, "fails.yml"), "-i", hosts2, "--no-refresh")
	if !strings.Contains(failed.Stdout, `the play failed at the task "Stop here"`) || strings.Contains(failed.Stdout, "rec: 0 in sync") {
		t.Errorf("the check of a failed play:\n%s", failed.Stdout)
	}

	// A failure a rescue handled is no failed play.
	w2.write("rescued.yml", "---\n- name: Rescued\n  hosts: all\n  tasks:\n    - name: Try\n      block:\n        - name: Fail\n          ansible.builtin.fail:\n            msg: stopped\n      rescue:\n        - name: Go on\n          ansible.builtin.package:\n            name: lemano-demo\n")
	if rescued := e2.expect(0, "ansible", "check", filepath.Join(w2.dir, "rescued.yml"), "-i", hosts2, "--no-refresh"); strings.Contains(rescued.Stdout, "the play failed") {
		t.Errorf("the check of a rescued play:\n%s", rescued.Stdout)
	}

	// Without the collection, the check says so before anything runs.
	w2.write("nocoll.cfg", "[defaults]\ncollections_path = /usr/share/ansible/collections\n")
	e2.setenv("ANSIBLE_CONFIG", filepath.Join(w2.dir, "nocoll.cfg"))
	begin := time.Now()
	missing := e2.expect(1, "ansible", "check", filepath.Join(out, "site.yml"), "-i", hosts2, "--no-refresh", "--vault-password-file", pw)
	if !strings.Contains(missing.Stderr, "ansible-galaxy collection install lemano.lemano") || strings.Contains(missing.Stderr, "PLAY [") {
		t.Errorf("the check without the collection:\n%s", missing.Stderr)
	}
	t.Logf("refused in %s", time.Since(begin))
}

// waitPort waits for a port to answer from here.
func waitPort(t *testing.T, host string, port int) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", net.JoinHostPort(host, fmt.Sprint(port)), 3*time.Second)
		if err == nil {
			_ = c.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s:%d does not answer: %v", host, port, err)
		}
		time.Sleep(time.Second)
	}
}

// tail returns the last n lines of s.
func tail(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
