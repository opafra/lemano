// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/integrations/ansible/command"
)

// checkoutDir is the folder TestCheckout puts a git checkout in.
const checkoutDir = "/etc/lemano-checkout"

// makeRepo makes a small git repository in a folder of the test with the
// git of the test runner, and returns it as a gzipped tar. Lemano never
// runs git: only the test does, on its own machine.
func makeRepo(t *testing.T) []byte {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on PATH to make the test repository")
	}
	dir := filepath.Join(t.TempDir(), "app")
	if err := os.MkdirAll(filepath.Join(dir, "conf"), 0o750); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"conf/app.conf": "listen 8080\n", "conf/db.conf": "host db\n", "README": "app\n", ".gitignore": ".env\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil { //nolint:gosec // a world-readable fixture, as a deployed checkout is
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // the test's own git, on its own folder
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t",
			"GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("add", "-A")
	git("commit", "-q", "-m", "first")
	git("remote", "add", "origin", "https://deploy:pw-"+randomHex(t, 4)+"@git.example.com/team/app.git")
	var buf bytes.Buffer
	tar := exec.CommandContext(t.Context(), "tar", "-czf", "-", "-C", filepath.Dir(dir), "app") //nolint:gosec // the test's own folder
	tar.Stdout = &buf
	if err := tar.Run(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestCheckoutKeptBlobIds puts a freshly unpacked git checkout on a
// revert host, so that every tracked file's metadata differs from the
// index and each is hashed. The next pass reuses the blob ids the first
// kept and finds nothing changed; a tracked file then rewritten with the
// same size and its modification time put back (only its change time
// moves) is still found changed, and found unchanged again once put back.
// The host is put back.
func TestCheckoutKeptBlobIds(t *testing.T) {
	t.Parallel()
	repo := base64.StdEncoding.EncodeToString(makeRepo(t))
	leaseExclusive(t, hostRevertDebian)
	r := newRevertCLI(t, hostRevertDebian, "", nil)
	e, h := r.e, r.h
	const dir = checkoutDir + "-kept"
	h.cleanup("rm -rf " + dir)
	h.root(fmt.Sprintf(`rm -rf %[1]s && mkdir -p %[1]s
printf '%%s' '%[2]s' | base64 -d | tar -xzf - -C %[1]s --no-same-owner
chown -R root:root %[1]s`, dir, repo))
	id := "Checkout/" + dir + "/app"
	untilFast(t, e, hostRevertDebian)
	if res := e.discover(0, hostRevertDebian); res.Generation != nil {
		t.Fatalf("a pass with nothing changed wrote generation %d: %+v", *res.Generation, res.Objects)
	}
	// Same size, same modification time: only the change time tells.
	h.root(fmt.Sprintf(`f=%s/app/conf/app.conf; m=$(stat -c %%Y "$f"); printf 'listen 9091\n' >"$f"; touch -d "@$m" "$f"`, dir))
	res := e.discover(0, hostRevertDebian)
	if res.Generation == nil || res.Objects == nil || !slices.Contains(res.Objects.Changed, id) {
		t.Fatalf("a tracked file rewritten with its size and time kept: generation %v, objects %+v; want %s changed", res.Generation, res.Objects, id)
	}
	h.root(fmt.Sprintf(`f=%s/app/conf/app.conf; m=$(stat -c %%Y "$f"); printf 'listen 8080\n' >"$f"; touch -d "@$m" "$f"`, dir))
	res = e.discover(0, hostRevertDebian)
	if res.Generation == nil || res.Objects == nil || !slices.Contains(res.Objects.Changed, id) {
		t.Fatalf("the tracked file put back: generation %v, objects %+v; want %s changed back", res.Generation, res.Objects, id)
	}
	hist := e.history(hostRevertDebian, true)
	if n := len(hist.Passes); n > 0 {
		t.Logf("steps of the last pass (ms): %v", hist.Passes[n-1].StepMs)
	}
}

// TestCheckout puts a git checkout on a revert host, changes one tracked
// file and adds an ignored .env, and checks that Lemano reads it as one
// Checkout with one file changed, lists the .env as a forgotten file
// with its content hidden, lists none of the tracked files, and exports
// the checkout as one git task whose remote carries no password. The
// host is put back.
func TestCheckout(t *testing.T) {
	t.Parallel()
	requirePlaybook(t)
	repo := base64.StdEncoding.EncodeToString(makeRepo(t))
	lab := newRevertLab(t)
	leaseExclusive(t, hostRevertRocky)
	h := lab.host(t, hostRevertRocky, nil)
	h.cleanup("rm -rf " + checkoutDir)
	marker := "mk" + randomHex(t, 8)
	h.root(fmt.Sprintf(`rm -rf %[1]s && mkdir -p %[1]s
printf '%%s' '%[2]s' | base64 -d | tar -xzf - -C %[1]s --no-same-owner
chown -R root:root %[1]s
printf 'listen 9090\n' >%[1]s/app/conf/app.conf
printf 'DB_PASSWORD=%[3]s\n' >%[1]s/app/.env && chmod 0644 %[1]s/app/.env`, checkoutDir, repo, marker))

	e := newEnv(t)
	key := credentialPath(t, h.target.Credential)
	w := newRecordWorld(t, e, fmt.Sprintf("all:\n  vars:\n    ansible_user: lemano\n    ansible_ssh_private_key_file: %s\n  hosts:\n    rec:\n      ansible_host: %s\n", key, h.target.Host))
	e.setenv("ANSIBLE_CONFIG", filepath.Join(w.dir, "ansible.cfg"))
	e.setenv("ANSIBLE_NOCOLOR", "1")
	inv := filepath.Join(w.dir, "hosts.yml")
	w.write("one.yml", "- hosts: rec\n  gather_facts: false\n  tasks:\n    - name: Read the hostname\n      ansible.builtin.stat:\n        path: /etc/hostname\n")

	r := e.expect(0, "ansible", "check", "--accept-new-host-key", filepath.Join(w.dir, "one.yml"), "-i", inv)
	t.Logf("lemano ansible check one.yml:\n%s", r.Stdout)
	if strings.Contains(r.Stdout+r.Stderr, marker) || strings.Contains(r.Stdout, "pw-") {
		t.Error("the check shows a secret")
	}
	for _, want := range []string{
		"  forgotten Checkout/" + checkoutDir + "/app  a version-control checkout, 1 tracked file changed in place",
		"  forgotten File/" + checkoutDir + "/app/.env  owned by no package",
	} {
		if !strings.Contains(r.Stdout, want) {
			t.Errorf("the check lacks %q", want)
		}
	}
	for _, tracked := range []string{"/app/conf/app.conf", "/app/conf/db.conf", "/app/README", "/app/.gitignore", "/app/.git/"} {
		if strings.Contains(r.Stdout, checkoutDir+tracked) {
			t.Errorf("the check lists %s, which the checkout tracks", tracked)
		}
	}

	rj := e.expect(0, "ansible", "check", filepath.Join(w.dir, "one.yml"), "-i", inv, "--no-refresh", "-o", "json")
	var report command.CheckReport
	if err := json.Unmarshal([]byte(rj.Stdout), &report); err != nil {
		t.Fatalf("%v:\n%s", err, rj.Stdout)
	}
	if st := objectStates(t, report)["Checkout/"+checkoutDir+"/app"]; st != "forgotten" {
		t.Errorf("the checkout is %q, want forgotten", st)
	}

	out := filepath.Join(w.dir, "exported")
	e.expect(0, "ansible", "export", "-i", inv, "--limit", "rec", "--out", out)
	hv := readFile(t, filepath.Join(out, "host_vars", "rec.yml"))
	t.Logf("host_vars/rec.yml:\n%s", hv)
	for _, want := range []string{"dest: " + checkoutDir + "/app", "repo: https://git.example.com/team/app.git"} {
		if !strings.Contains(hv, want) {
			t.Errorf("host_vars lack %q", want)
		}
	}
	for _, f := range tree(t, out) {
		b := readFile(t, filepath.Join(out, f))
		if strings.Contains(b, marker) || strings.Contains(b, "pw-") || strings.Contains(b, "listen 9090") {
			t.Errorf("%s holds a secret or a tracked file's content", f)
		}
	}
	if tasks := readFile(t, filepath.Join(out, "roles", "checkouts", "tasks", "main.yml")); !strings.Contains(tasks, "ansible.builtin.git:") {
		t.Errorf("no git task:\n%s", tasks)
	}
}
