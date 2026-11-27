// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestRevertSELinux reverts files whose SELinux label was changed by hand,
// on a virtual machine that enforces SELinux (the Rocky 9 image does by
// default), and checks what containers cannot: that the files come back
// with the label the policy gives them, that sshd reloaded on them still
// lets people in, and that the wrong label really kept people out.
//
// The wrong label is put on the sshd configuration and on the
// authorized_keys of a second account. The login account's own file would
// lock the test out of the machine, which is the point of the first and
// useless to a test that has to go on. The revert writes a file beside
// itself, so the file takes the label of its folder, which for those two
// is also the policy's: they prove the reload and the login, not the label
// step. /etc/hosts does: the policy gives it another type than /etc has,
// so only the revert's restorecon after the rename leaves the right label.
func TestRevertSELinux(t *testing.T) {
	h := vmHost(t)
	t.Parallel()
	leaseExclusive(t, h.name)
	r := newRemote(t, h)
	root := func(script string) string {
		t.Helper()
		return r.must(t, script, true)
	}
	mode := "none"
	if out := strings.TrimSpace(root("if command -v getenforce >/dev/null 2>&1; then getenforce; else echo none; fi")); out != "" {
		mode = out
	}
	if mode != "Enforcing" {
		t.Skipf("SELinux on %s is %q, not Enforcing: the test is for the image that enforces it", h.name, mode)
	}

	const (
		user    = "lemanoselinux"
		home    = "/home/" + user
		keys    = home + "/.ssh/authorized_keys"
		sshdCfg = "/etc/ssh/sshd_config"
		hosts   = "/etc/hosts"
		hostsBk = "/root/hosts.lemano-selinux"
		allow   = "/etc/ssh/sshd_config.d/10-lemano-selinux.conf"
		backup  = "/root/sshd_config.lemano-selinux"
		// wrong is the type the policy gives to a web server's content: a
		// file copied from there keeps it, and sshd may not read it (sshd
		// may read a file of a user's temporary folder, user_tmp_t).
		wrong = "httpd_sys_content_t"
	)
	// The type of a context, as the policy says it for a path and as it is
	// on the machine now.
	policyType := func(path string) string {
		return strings.TrimSpace(root("matchpathcon -n " + path + " | cut -d: -f3"))
	}
	liveType := func(path string) string {
		return strings.TrimSpace(root("stat -c %C " + path + " | cut -d: -f3"))
	}
	hostsType, folderType := policyType(hosts), liveType("/etc")
	t.Logf("%s: the policy gives it %s; its folder /etc is %s (policy for the folder: %s)", hosts, hostsType, folderType, policyType("/etc"))
	// A file the revert writes beside itself takes the folder's label.
	// Only when that is not the policy's label does the case show the
	// restorecon step; otherwise it is left out, and said.
	withHosts := hostsType != folderType
	if !withHosts {
		t.Logf("SKIPPED the %s case: the policy gives it %s, the type of its folder, so it would pass without restorecon on this image", hosts, hostsType)
	}
	keyA, lineA := loginKey(t)
	keyB, lineB := loginKey(t)
	knownHosts := filepath.Join(t.TempDir(), "known_hosts")

	r.restore(t, "rm -f "+allow+"\n"+
		"if [ -f "+backup+" ]; then cp -a "+backup+" "+sshdCfg+" && rm -f "+backup+"; fi\n"+
		"if [ -f "+hostsBk+" ]; then cp -a "+hostsBk+" "+hosts+" && rm -f "+hostsBk+"; fi\n"+
		"restorecon "+hosts+" || true\n"+
		"restorecon "+sshdCfg+" || true\n"+
		"if sshd -t; then systemctl reload sshd; fi\n"+
		"userdel -r "+user+" 2>/dev/null || true")
	root("cp -a " + sshdCfg + " " + backup + " && cp -a " + hosts + " " + hostsBk)
	if got := liveType(hosts); withHosts && got != hostsType {
		t.Fatalf("%s has the type %s before anything is changed, the policy says %s", hosts, got, hostsType)
	}
	// An account of its own, whose files can be mislabelled without
	// closing the door on the test. The password is "*", not "!": sshd
	// does not treat the account as locked, so a key still works. The
	// lab allows one account only; this one is added to the list.
	root(fmt.Sprintf(`useradd -m -s /bin/bash %[1]s
usermod --password '*' %[1]s
install -d -m 0700 -o %[1]s -g %[1]s %[2]s/.ssh
printf '%%s\n' '%[3]s' >%[4]s
chown %[1]s:%[1]s %[4]s && chmod 0600 %[4]s
restorecon -R %[2]s
printf 'AllowUsers %[1]s\n' >%[5]s && chmod 0644 %[5]s && restorecon %[5]s
sshd -t && systemctl reload sshd`, user, home, lineA, keys, allow))
	waitForLogin := func(want bool, credential string) error {
		t.Helper()
		var err error
		for deadline := time.Now().Add(30 * time.Second); ; {
			err = loginAs(t.Context(), h, user, credential, knownHosts)
			if (err == nil) == want || time.Now().After(deadline) {
				return err
			}
			time.Sleep(time.Second)
		}
	}
	if err := waitForLogin(true, keyA); err != nil {
		t.Fatalf("%s cannot log in with its key before anything is changed: %v", user, err)
	}
	t.Logf("labels before: %s", root("ls -dZ "+sshdCfg+" "+keys))

	e := newEnv(t)
	e.initStore()
	e.addHost(h)
	e.discover(0, h.name, "--accept-new-host-key")
	n := e.latestGeneration(h.name)

	// By hand: a new file made elsewhere, given the wrong label, and
	// moved over the old one, as a copy from a web root would be. The
	// label stays with the content.
	root(fmt.Sprintf(`{ printf 'LoginGraceTime 90\n'; cat %[1]s; } >/etc/ssh/.sshd_config.new
chmod --reference=%[1]s /etc/ssh/.sshd_config.new
chown --reference=%[1]s /etc/ssh/.sshd_config.new
chcon -t %[4]s /etc/ssh/.sshd_config.new
mv -f /etc/ssh/.sshd_config.new %[1]s
printf '%%s\n%%s\n' '%[2]s' '%[3]s' >%[5]s.new
chown %[6]s:%[6]s %[5]s.new && chmod 0600 %[5]s.new
chcon -t %[4]s %[5]s.new
mv -f %[5]s.new %[5]s`, sshdCfg, lineA, lineB, wrong, keys, user))
	paths := []string{sshdCfg, keys}
	if withHosts {
		// The same by hand for /etc/hosts, with a harmless line.
		root(fmt.Sprintf(`{ cat %[1]s; printf '# lemano selinux test\n'; } >/etc/.hosts.new
chmod --reference=%[1]s /etc/.hosts.new
chown --reference=%[1]s /etc/.hosts.new
chcon -t %[2]s /etc/.hosts.new
mv -f /etc/.hosts.new %[1]s`, hosts, wrong))
		paths = append(paths, hosts)
	}
	for _, p := range paths {
		out := root("restorecon -n -v " + p)
		if !strings.Contains(out, "Would relabel") {
			t.Fatalf("the label of %s was not changed: restorecon says %q", p, out)
		}
	}
	t.Logf("labels after the change by hand: %s", root("ls -dZ "+strings.Join(paths, " ")))

	// The control: with the label as it is, sshd refuses the key that the
	// file still lists. Without this the test would prove nothing about
	// the label.
	if err := waitForLogin(false, keyA); err == nil {
		t.Fatalf("%s can log in with a key that its authorized_keys lists while the file has the label %s: "+
			"the wrong label does not keep sshd out, so the test proves nothing; pick another type", user, wrong)
	} else {
		t.Logf("the control, as expected: login refused with the wrong label: %v", err)
	}
	t.Logf("denials the kernel logged (best effort): %s", root("ausearch -m AVC -ts recent 2>/dev/null | tail -n 6 || true"))

	e.discover(0, h.name)
	args := append([]string{"revert", h.name, "--to", fmt.Sprint(n), "-f", e.targetsDir}, paths...)
	out := e.expect(0, append(args, "--trial=2m", "--auto-approve", "--auto-confirm", "--reload", "sshd")...)
	if !strings.Contains(out.Stdout, "Trial confirmed (--auto-confirm): the host keeps the changes.") {
		t.Errorf("the trial was not confirmed:\n%s", out.Stdout)
	}

	t.Logf("labels after the revert: %s", root("ls -dZ "+strings.Join(paths, " ")))
	for _, p := range paths {
		if out := strings.TrimSpace(root("restorecon -n -v " + p)); out != "" {
			t.Errorf("%s does not have the label the policy gives it after the revert: %s", p, out)
		}
	}
	if got := root("grep -c '^LoginGraceTime 90$' " + sshdCfg + " || true"); strings.TrimSpace(got) != "0" {
		t.Errorf("the sshd configuration still has the setting added by hand")
	}
	if withHosts {
		if got := liveType(hosts); got != hostsType {
			t.Errorf("%s has the type %s after the revert, the policy gives it %s (its folder has %s)", hosts, got, hostsType, folderType)
		}
		if got := root("grep -c '^# lemano selinux test$' " + hosts + " || true"); strings.TrimSpace(got) != "0" {
			t.Errorf("%s still has the line added by hand", hosts)
		}
		if out := root("matchpathcon -V " + hosts); !strings.Contains(out, "verified") {
			t.Errorf("matchpathcon does not verify %s: %s", hosts, out)
		}
	}
	if got := root("cat " + keys); got != lineA+"\n" {
		t.Errorf("authorized_keys after the revert: %q, want the one key it had", got)
	}
	if got := strings.TrimSpace(root("systemctl is-active sshd; sshd -t && echo valid")); got != "active\nvalid" {
		t.Errorf("sshd after the revert: %q, want it active on a valid configuration", got)
	}
	// People are let in again, with the key the file lists, and only with
	// that one: the content is back, not only the label.
	if err := waitForLogin(true, keyA); err != nil {
		t.Errorf("%s cannot log in after the revert with the key its file lists: %v", user, err)
	}
	if err := loginAs(t.Context(), h, user, keyB, knownHosts); err == nil {
		t.Errorf("%s logs in with the key that was added by hand and reverted away", user)
	}
	if folders := r.trialFolders(t); len(folders) != 0 {
		t.Errorf("the confirmed trial left folders: %v", folders)
	}
	if units := r.trialUnits(t); units != "" {
		t.Errorf("the confirmed trial left units:\n%s", units)
	}
}
