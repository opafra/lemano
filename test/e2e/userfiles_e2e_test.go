// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/integrations/ansible/command"
)

// userFilesUser is the throwaway account of TestUserFiles.
const userFilesUser = "lemuf"

// TestUserFiles makes, on a revert host, a throwaway user with shell
// settings, an SSH client configuration, known hosts, a private key, a
// command history and a container client's login. The target's first
// pass names the user as not read; with userFiles naming the user, the
// settings are recorded, exported with their owner and mode, and the
// export checked against the host is in sync; the key, the history and
// the login, named explicitly, are refused: never in the store, the
// export or any output, and listed with their reason. The account is
// removed after.
func TestUserFiles(t *testing.T) {
	t.Parallel()
	requirePlaybook(t)
	lab := newRevertLab(t)
	leaseExclusive(t, hostRevertRocky2)
	h := lab.host(t, hostRevertRocky2, nil)
	u, home := userFilesUser, "/home/"+userFilesUser
	h.cleanup("userdel -r " + u + " 2>/dev/null || true")
	marker := "uf" + randomHex(t, 8)
	key := strings.Repeat("-", 5) + "BEGIN OPENSSH PRIVATE KEY" + strings.Repeat("-", 5) + "\n" + marker + "key\n"
	h.root(fmt.Sprintf(`userdel -r %[1]s 2>/dev/null || true
useradd -m -s /bin/bash %[1]s
cd %[2]s
printf 'alias ll="ls -l"\n' >.bashrc
printf 'set -g mouse on\n' >.tmux.conf
install -d -m 0700 .ssh .docker
printf 'Host web\n  User deploy\n' >.ssh/config && chmod 0644 .ssh/config
printf 'web ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGxZA7V2AACp25jSZ5LeaWri2nR0Mg2BSetYui3aIde2\n' >.ssh/known_hosts
printf '%%s' '%[3]s' >.ssh/id_ed25519 && chmod 0600 .ssh/id_ed25519
printf 'mysql --password=%[4]shist\n' >.bash_history && chmod 0600 .bash_history
printf '{"auths":{"r.example":{"auth":"%[4]sauth"}}}\n' >.docker/config.json && chmod 0600 .docker/config.json
chown -R %[1]s: %[2]s`, u, home, key, marker))

	e := newEnv(t)
	e.initStore()
	cred := credentialPath(t, h.target.Credential)
	w := newRecordWorld(t, e, fmt.Sprintf("all:\n  vars:\n    ansible_user: lemano\n    ansible_ssh_private_key_file: %s\n  hosts:\n    rec:\n      ansible_host: %s\n", cred, h.target.Host))
	e.setenv("ANSIBLE_CONFIG", filepath.Join(w.dir, "ansible.cfg"))
	e.setenv("ANSIBLE_NOCOLOR", "1")
	inv := filepath.Join(w.dir, "hosts.yml")

	// A target file of the host under the inventory's name, read first
	// without userFiles: the first pass names the user.
	spec := specOf(labHost{name: "rec", conn: h.target})
	e.writeTarget(spec)
	root, err := os.OpenRoot(e.targetsDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	base, err := fs.ReadFile(root.FS(), "rec.yaml")
	if err != nil {
		t.Fatal(err)
	}
	out := e.expect(0, "discover", "rec", "-f", e.targetsDir, "--accept-new-host-key").output()
	hint := ""
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "hint: rec: the files in the homes of ") {
			hint = l
		}
	}
	// The account the target logs in as is not named.
	if !strings.Contains(hint, u) || strings.Contains(hint, h.target.User) {
		t.Errorf("the first pass does not name the user whose files are not read, alone:\n%s", out)
	}
	if again := e.expect(0, "discover", "rec", "-f", e.targetsDir).output(); strings.Contains(again, "hint: rec: the files in the homes") {
		t.Errorf("a later pass repeats the hint:\n%s", again)
	}

	// userFiles names the user, with the files that hold credentials
	// named explicitly: they are refused all the same.
	// A user the host does not have is reported.
	doc := string(base) + "  discovery:\n    userFiles:\n      users: [" + u + ", " + u + "ghost]\n      paths: [.docker/config.json, .ssh/id_ed25519, .bash_history]\n"
	if err := root.WriteFile("rec.yaml", []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	res := e.expect(0, "discover", "rec", "-f", e.targetsDir)
	out = res.output()
	if !strings.Contains(out, "not read, accepted (noSuchUser): rec: File userFiles/"+u+"ghost") {
		t.Errorf("the missing user is not reported:\n%s", out)
	}
	// Text counts the refused files in one line; JSON names each.
	if strings.Count(out, "(credentials)") != 1 || strings.Contains(out, home+"/.ssh/id_ed25519") {
		t.Errorf("the refused files are not counted in one line:\n%s", out)
	}
	named := e.expect(0, "discover", "rec", "-f", e.targetsDir, "-o", "json").output()
	for _, f := range []string{".ssh/id_ed25519", ".bash_history", ".docker/config.json"} {
		if !strings.Contains(named, home+"/"+f) {
			t.Errorf("%s is not named as refused in -o json", f)
		}
	}
	list := decode[objectsOutput](t, e.expect(0, "state", "list", "rec", "--all", "-o", "json"))
	status := map[string]map[string]any{}
	for _, it := range list.Items {
		if it.Kind == "File" && strings.HasPrefix(it.ID, home+"/") {
			status[it.ID] = it.Status
		}
	}
	for _, f := range []string{".bashrc", ".tmux.conf", ".ssh/config", ".ssh/known_hosts"} {
		st := status[home+"/"+f]
		if st == nil || st["added"] != true || st["owner"] != u || st["sha256Mac"] == nil {
			t.Errorf("%s: status %v, want recorded, added, owned by %s", f, st, u)
		}
	}
	for _, f := range []string{".ssh/id_ed25519", ".bash_history", ".docker/config.json"} {
		st := status[home+"/"+f]
		if st == nil || st["credentials"] != true || st["sha256Mac"] != nil || st["content"] != nil || st["mode"] != "0600" {
			t.Errorf("%s: status %v, want its metadata alone, marked credentials", f, st)
		}
	}
	if _, ok := status[home+"/.ssh"]; !ok {
		t.Errorf("the folder of the SSH files is not recorded")
	}

	// The export: the settings with owner and mode, the refused files to
	// move by hand.
	dir := filepath.Join(w.dir, "export")
	e.expect(0, "ansible", "export", "-i", inv, "--limit", "rec", "--no-refresh", "--out", dir)
	tasks := readFile(t, filepath.Join(dir, "roles", "files", "tasks", "main.yml"))
	if i := strings.Index(tasks, "dest: "+home+"/.ssh/config"); i < 0 || !strings.Contains(tasks[i:], "owner: "+u) {
		t.Errorf("the SSH client configuration is not exported with its owner:\n%s", tasks)
	}
	readme := readFile(t, filepath.Join(dir, "README.md"))
	if !strings.Contains(readme, "File/"+home+"/.ssh/id_ed25519: it holds credentials") {
		t.Errorf("README does not list the key to move by hand:\n%s", readme)
	}

	// The export checked against the host it came from: the user's files
	// are in sync.
	r := e.expect(0, "ansible", "check", filepath.Join(dir, "site.yml"), "-i", inv, "--no-refresh", "-o", "json")
	var report command.CheckReport
	if err := json.Unmarshal([]byte(r.Stdout), &report); err != nil {
		t.Fatalf("%v:\n%s", err, r.Stdout)
	}
	states := objectStates(t, report)
	for _, f := range []string{".bashrc", ".tmux.conf", ".ssh/config", ".ssh/known_hosts"} {
		if s := states["File/"+home+"/"+f]; s != "inSync" {
			t.Errorf("%s: state %q, want inSync", f, s)
		}
	}
	for id, s := range states {
		if strings.Contains(id, "id_ed25519") || strings.Contains(id, "_history") || strings.Contains(id, ".docker") {
			t.Errorf("%s is in the check's scope (%s)", id, s)
		}
	}

	// Never in the store, the export or any output: the refused values
	// and the SHA-256 of the key.
	sum := sha256.Sum256([]byte(key))
	var exported strings.Builder
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			exported.WriteString(readFile(t, p))
		}
		return nil
	})
	for where, text := range map[string]string{"store": storeText(t, e), "export": exported.String(), "output": e.allOutput()} {
		if strings.Contains(text, marker) || strings.Contains(text, hex.EncodeToString(sum[:])) {
			t.Errorf("the %s holds a refused file's content or hash", where)
		}
	}
}
