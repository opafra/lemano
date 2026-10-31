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
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/integrations/ansible/command"
)

var (
	patchWhen   = regexp.MustCompile(`(under a minute|\d+ (minutes|hours|days)) ago`)
	patchNumber = regexp.MustCompile(`(?m)^\d+\. `)
)

// normalizePatch writes the parts of a patch that depend on the run as
// placeholders: when a change was made and the finding numbers.
func normalizePatch(p string) string {
	return patchNumber.ReplaceAllString(patchWhen.ReplaceAllString(p, "<when> ago"), "N. ")
}

// codifyUser and codifySysctl are an account and a kernel setting the
// codify test adds by hand.
const (
	codifyUser   = "lemcod"
	codifySysctl = "/etc/sysctl.d/90-lemano-codify.conf"
)

// codifyDir is the folder the codify test's role manages on the host.
const codifyDir = "/etc/lemano-e2e-codify"

// copyProjectTree copies a folder of the test data, or of the test, into dst.
func copyProjectTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o700)
		}
		b, err := os.ReadFile(p) //nolint:gosec // the test's own files
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o600) //nolint:gosec // a file of the test's own folder
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestAnsibleCodify applies a small role project to a host, changes the
// host by hand, and codifies the changes: the patch applies with git
// apply (and patch -p1 when the image has it), --write gives the same
// files, the patched project passes ansible-lint, and a check of the
// host against it finds the codified objects in sync. A Jinja expression
// and a role installed outside the project are listed, not patched.
func TestAnsibleCodify(t *testing.T) {
	t.Parallel()
	requirePlaybook(t)
	lab := newRevertLab(t)
	leaseExclusive(t, hostRevertRocky)
	h := lab.host(t, hostRevertRocky, nil)
	// Marked as installed by hand, but added to the lab's image before
	// the container's first boot: part of the system image, not codified.
	const pkg = "cronie-anacron"
	h.root("rpm -q " + pkg + " >/dev/null")
	h.cleanup(fmt.Sprintf("rm -rf %s && dnf -C -q mark remove %s >/dev/null", codifyDir, pkg))
	// A forgotten account and kernel setting, written with the export's
	// tasks.
	h.cleanup(fmt.Sprintf("userdel -r %[1]s 2>/dev/null || true; rm -f %[2]s; sysctl -w net.ipv4.tcp_keepalive_intvl=75 >/dev/null",
		codifyUser, codifySysctl))
	h.root("rm -rf " + codifyDir)

	e := newEnv(t)
	key := credentialPath(t, h.target.Credential)
	w := newRecordWorld(t, e, fmt.Sprintf("all:\n  vars:\n    ansible_user: lemano\n    ansible_ssh_private_key_file: %s\n  hosts:\n    rec:\n      ansible_host: %s\n",
		key, h.target.Host))
	copyProjectTree(t, filepath.Join(repoRoot, "test", "e2e", "testdata", "codify"), w.dir)
	// The vendor role is installed outside the project, as from Galaxy.
	galaxy := filepath.Join(filepath.Dir(w.dir), "galaxy-roles")
	copyProjectTree(t, filepath.Join(repoRoot, "test", "e2e", "testdata", "codify-galaxy"), galaxy)
	cfg := fmt.Sprintf("[defaults]\ninventory = hosts.yml\nhost_key_checking = False\ncallbacks_enabled = lemano.lemano.record\n"+
		"collections_path = %s:/usr/share/ansible/collections\nroles_path = %s\n", w.collections, galaxy)
	w.write("ansible.cfg", cfg)
	e.setenv("ANSIBLE_CONFIG", filepath.Join(w.dir, "ansible.cfg"))
	e.setenv("ANSIBLE_NOCOLOR", "1")

	out := w.run(nil, 0, "ansible-playbook", "--limit", "rec", "site.yml")
	t.Logf("ansible-playbook site.yml:\n%s", out)
	waitBackgroundFullCheck(t, e, "rec")
	// With no route out of the lab, dnf answers from the installed
	// packages alone once the repositories are set aside.
	reposAside(h)

	// The hand changes.
	h.root(fmt.Sprintf(`sed -i 's/^port = 8080$/port = 9090/; s/^workers = 4$/workers = 8/' %[1]s/app.conf
printf 'Welcome back.\n' >%[1]s/banner.txt
chmod 0600 %[1]s/notes.txt %[1]s/computed.conf %[1]s/vendor.conf %[1]s/motd.txt
rm %[1]s/extra.conf
printf 'local = yes\n' >%[1]s/local.conf && chmod 0644 %[1]s/local.conf
dnf -C -q mark install %[2]s >/dev/null
useradd -m -u 1778 -s /bin/bash %[3]s
mkdir -p /etc/sysctl.d && printf 'net.ipv4.tcp_keepalive_intvl = 30\n' >%[4]s && sysctl -p %[4]s >/dev/null`, codifyDir, pkg, codifyUser, codifySysctl))

	only := []string{"--only", "File/" + codifyDir + "/app.conf", "--only", codifyDir + "/banner.txt", "--only", codifyDir + "/notes.txt",
		"--only", codifyDir + "/extra.conf", "--only", codifyDir + "/local.conf",
		"--only", codifyDir + "/computed.conf", "--only", codifyDir + "/vendor.conf", "--only", codifyDir + "/motd.txt",
		"--only", "User/" + codifyUser, "--only", "Sysctl/net.ipv4.tcp_keepalive_intvl"}

	site, inv := filepath.Join(w.dir, "site.yml"), filepath.Join(w.dir, "hosts.yml")
	// The check, with a fresh pass, shows the content diff of the
	// drifted files.
	chk := e.expect(0, "ansible", "check", site, "-i", inv, "--limit", "rec")
	t.Logf("lemano ansible check:\n%s", chk.Stdout)
	for _, s := range []string{"      -port = 8080", "      +port = 9090", "      -Welcome.", "      +Welcome back."} {
		if !strings.Contains(chk.Stdout, s) {
			t.Errorf("check output lacks %q", s)
		}
	}
	// A file only some users can read, changed only in its mode, is not
	// said to have changed content.
	for _, s := range []string{"content changed (not shown", "content not compared"} {
		if strings.Contains(chk.Stdout, s) {
			t.Errorf("check output says %q of files whose content did not change:\n%s", s, chk.Stdout)
		}
	}
	// The native run, with the plugin alone, prints the same content
	// lines: the diffs and the verdicts of the hidden files.
	native := w.run(nil, 0, "ansible-playbook", "--check", "--diff", "--limit", "rec", "site.yml")
	t.Logf("ansible-playbook --check --diff --limit rec site.yml:\n%s", native)
	same := 0
	for _, l := range strings.Split(chk.Stdout, "\n") {
		if strings.HasPrefix(l, "      ") {
			same++
			if !strings.Contains(native, "lemano: "+l+"\n") {
				t.Errorf("the native run lacks the line %q of lemano ansible check", l)
			}
		}
	}
	if same == 0 {
		t.Error("no content line to compare")
	}
	for _, s := range []string{"content changed (not shown", "content not compared"} {
		if strings.Contains(native, s) {
			t.Errorf("the native run says %q of files whose content did not change", s)
		}
	}

	// Codify into a patch.
	patchFile := filepath.Join(filepath.Dir(w.dir), "codify.patch")
	args := append([]string{"ansible", "codify", site, "-i", inv, "--limit", "rec", "--no-refresh", "--out", patchFile}, only...)
	r := e.expect(0, args...)
	t.Logf("lemano ansible codify --out:\n%s", r.Stdout)
	for _, s := range []string{
		"roles/app/defaults/main.yml:3 app_port (defined there, confirmed)",
		"roles/app/templates/app.conf.j2:3 (a literal line)",
		"roles/app/files/banner.txt (the file the task copies, replaced)",
		"roles/app/tasks/main.yml:24 mode (a literal)",
		"remove the task roles/app/tasks/main.yml:26 (missing on every checked host)",
		"add to roles/app/tasks/main.yml (the role that manages " + codifyDir + ")",
		"is a Jinja expression",
		"installed outside the project",
		"wrote " + patchFile,
		"to put the servers back instead",
		// The variable's place comes from where Ansible says the value
		// came from, read back and confirmed.
		"roles/app/defaults/main.yml:5 app_motd_mode (where Ansible says it was defined, confirmed)",
		"; or back to the generation after the last Ansible run: lemano revert rec --to ",
	} {
		if !strings.Contains(r.Stdout, s) {
			t.Errorf("codify output lacks %q", s)
		}
	}
	patch := readFile(t, patchFile)
	t.Logf("the patch:\n%s", patch)
	// Only the intended lines change: the golden patch, with the
	// attribution times and the finding numbers, which depend on the
	// host, written as placeholders.
	golden := normalizePatch(patch)
	t.Logf("the normalized patch:\n%s", golden)
	if want := readFile(t, filepath.Join(repoRoot, "test", "e2e", "testdata", "codify.patch.golden")); golden != want {
		t.Errorf("the patch differs from testdata/codify.patch.golden")
	}
	if head, _, _ := strings.Cut(patch, "\n--- "); !strings.Contains(head, "drifted   File/"+codifyDir+"/app.conf (role app) on rec") {
		t.Errorf("the patch's head lacks the findings:\n%s", head)
	}

	// The patch applies with git apply, and with patch -p1 when there is
	// one; --write gives the same files.
	original := filepath.Join(filepath.Dir(w.dir), "original")
	copyProjectTree(t, w.dir, original)
	applyWith := func(name string, cmdArgs ...string) string {
		dir := filepath.Join(filepath.Dir(w.dir), "applied-"+name)
		copyProjectTree(t, original, dir)
		cmd := exec.CommandContext(t.Context(), cmdArgs[0], cmdArgs[1:]...) //nolint:gosec // the test's own commands
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "HOME="+e.home)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(cmdArgs, " "), err, b)
		}
		return dir
	}
	var applied string
	if _, err := exec.LookPath("git"); err == nil {
		applied = applyWith("git", "git", "apply", patchFile)
	}
	if _, err := exec.LookPath("patch"); err == nil {
		p := applyWith("patch", "patch", "-p1", "-i", patchFile)
		if applied == "" {
			applied = p
		} else if !slices.Equal(tree(t, applied), tree(t, p)) {
			t.Errorf("git apply and patch -p1 give different files")
		}
	}
	wargs := append([]string{"ansible", "codify", site, "-i", inv, "--limit", "rec", "--no-refresh", "--write", "--auto-approve"}, only...)
	wr := e.expect(0, wargs...)
	t.Logf("lemano ansible codify --write:\n%s", wr.Stdout)
	if applied == "" {
		t.Log("neither git nor patch on PATH: the patch was not applied by a tool")
	} else {
		for _, f := range tree(t, applied) {
			if strings.HasPrefix(f, ".") || strings.Contains(f, "/.") || strings.HasPrefix(f, "collections/") || strings.HasPrefix(f, "build/") {
				continue
			}
			if a, b := readFile(t, filepath.Join(applied, f)), readFile(t, filepath.Join(w.dir, f)); a != b {
				t.Errorf("%s differs between the applied patch and --write:\n%s\n---\n%s", f, a, b)
			}
		}
	}

	// ansible-lint on the edited project.
	if _, err := exec.LookPath("ansible-lint"); err == nil {
		lint := exec.CommandContext(t.Context(), "ansible-lint", "--offline", "--nocolor", "roles/app", "site.yml")
		lint.Dir = w.dir
		lint.Env = append(os.Environ(), "HOME="+e.home, "ANSIBLE_CONFIG="+filepath.Join(w.dir, "ansible.cfg"))
		lintOut, err := lint.CombinedOutput()
		t.Logf("ansible-lint --offline:\n%s", lintOut)
		if err != nil {
			t.Errorf("ansible-lint: %v", err)
		}
	}

	// The host against the edited project: what was codified is in sync.
	rc := e.expect(0, "ansible", "check", site, "-i", inv, "--limit", "rec", "-o", "json")
	var report command.CheckReport
	if err := json.Unmarshal([]byte(rc.Stdout), &report); err != nil {
		t.Fatalf("%v:\n%s", err, rc.Stdout)
	}
	states := objectStates(t, report)
	for _, id := range []string{"File/" + codifyDir + "/app.conf", "File/" + codifyDir + "/banner.txt", "File/" + codifyDir + "/notes.txt",
		"File/" + codifyDir + "/motd.txt", "User/" + codifyUser, "Sysctl/net.ipv4.tcp_keepalive_intvl",
		"File/" + codifyDir + "/local.conf"} {
		if states[id] != "inSync" {
			t.Errorf("%s is %q after codify, want inSync", id, states[id])
		}
	}
	if _, ok := states["File/"+codifyDir+"/extra.conf"]; ok {
		t.Errorf("extra.conf is still compared: %q", states["File/"+codifyDir+"/extra.conf"])
	}
	for _, id := range []string{"File/" + codifyDir + "/computed.conf", "File/" + codifyDir + "/vendor.conf"} {
		if states[id] != "drifted" {
			t.Errorf("%s, listed and not patched, is %q, want drifted", id, states[id])
		}
	}
}
