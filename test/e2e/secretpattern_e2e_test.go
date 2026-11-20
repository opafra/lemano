// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// patternDir holds the world-readable files of TestSecretsByPattern.
const patternDir = "/etc/lemano-pattern"

// TestSecretsByPattern writes, on a revert host, world-readable files
// that hold secrets by their name or content: an environment file, a
// private key, a password in an application's configuration. Neither
// diff (text or JSON) nor export, with or without --with-secrets, prints
// or writes their content in plain text; a plain file beside them is
// shown. The host is put back.
func TestSecretsByPattern(t *testing.T) {
	requirePlaybook(t)
	lab := newRevertLab(t)
	leaseExclusive(t, hostRevertRocky2)
	h := lab.host(t, hostRevertRocky2, nil)
	h.cleanup("rm -rf " + patternDir)
	marker := "mk" + randomHex(t, 8)
	// Built here, so that no file of the repository holds a key header.
	header := strings.Repeat("-", 5) + "BEGIN OPENSSH PRIVATE " + "KEY" + strings.Repeat("-", 5)
	write := func(v string) {
		h.root(fmt.Sprintf(`umask 022
mkdir -p %[1]s
printf 'APP_PORT=8080\nAPP_TOKEN_NAME=%[2]s-%[4]s\n' >%[1]s/.env
printf '%%s\n%%s\n' '%[3]s' '%[2]s-%[4]s' >%[1]s/site.pem
printf '[db]\nhost = db\npassword = %[2]s-%[4]s\n' >%[1]s/app.ini
printf 'listen = %[4]s\n' >%[1]s/plain.conf
chmod 0644 %[1]s/.env %[1]s/site.pem %[1]s/app.ini %[1]s/plain.conf`, patternDir, marker, header, v))
	}

	e := newEnv(t)
	key := credentialPath(t, h.target.Credential)
	w := newRecordWorld(t, e, fmt.Sprintf("all:\n  vars:\n    ansible_user: lemano\n    ansible_ssh_private_key_file: %s\n  hosts:\n    rec:\n      ansible_host: %s\n", key, h.target.Host))
	inv := filepath.Join(w.dir, "hosts.yml")
	write("one")
	e.expect(0, "ansible", "discover", "--accept-new-host-key", "-i", inv, "rec")
	write("two")
	e.expect(0, "ansible", "discover", "-i", inv, "rec")

	noMarker := func(what, out string) {
		t.Helper()
		if strings.Contains(out, marker) || strings.Contains(out, "BEGIN OPENSSH") {
			t.Errorf("%s shows a secret:\n%s", what, out)
		}
	}
	text := e.expect(0, "diff", "rec", "0", "1").Stdout
	t.Logf("lemano diff rec 0 1:\n%s", text)
	noMarker("diff", text)
	for _, want := range []string{
		"File/" + patternDir + "/.env\n      ~ content changed (not shown: it looks like it holds secrets: environment file)\n",
		"File/" + patternDir + "/app.ini\n      ~ content changed (not shown: it looks like it holds secrets: credential assignment)\n",
		"+listen = two\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("diff lacks %q", want)
		}
	}
	// A private key is never read, nor a hash of it: no change shows.
	if strings.Contains(text, "File/"+patternDir+"/site.pem") {
		t.Errorf("diff shows a change to a file that holds a private key")
	}
	for _, args := range [][]string{{"diff", "rec", "0", "1", "-o", "json"}, {"diff", "rec", "0", "1", "-o", "yaml"}, {"history", "rec", "-o", "json"}} {
		out := e.expect(0, args...)
		noMarker("lemano "+strings.Join(args, " "), out.Stdout+out.Stderr)
	}
	if all := e.expect(0, "diff", "rec", "0", "1", "--show-secrets").Stdout; !strings.Contains(all, marker+"-two") {
		t.Errorf("--show-secrets does not show the content:\n%s", all)
	}

	plain := filepath.Join(w.dir, "plain")
	r := e.expect(0, "ansible", "export", "-i", inv, "--limit", "rec", "--all", "--out", plain)
	t.Logf("lemano ansible export --all:\n%s", r.Stdout)
	noMarker("export", r.Stdout+r.Stderr)
	for _, f := range tree(t, plain) {
		noMarker(f, readFile(t, filepath.Join(plain, f)))
	}
	readme := readFile(t, filepath.Join(plain, "README.md"))
	for _, v := range []string{"_content_etc_lemano_pattern_env`", "_content_etc_lemano_pattern_app_ini`",
		"File/" + patternDir + "/site.pem: content not kept: it holds credentials"} {
		if !strings.Contains(readme, v) {
			t.Errorf("README lacks %s", v)
		}
	}

	pw := filepath.Join(w.dir, "vault-pass")
	w.write("vault-pass", "correct horse battery staple\n")
	vaulted := filepath.Join(w.dir, "vaulted")
	e.expect(0, "ansible", "export", "-i", inv, "--limit", "rec", "--all", "--out", vaulted, "--with-secrets", "--vault-password-file", pw)
	for _, f := range tree(t, vaulted) {
		noMarker(f, readFile(t, filepath.Join(vaulted, f)))
	}
	if !strings.Contains(readFile(t, filepath.Join(vaulted, "host_vars", "rec.yml")), "!vault |") {
		t.Error("no Vault value in host_vars/rec.yml")
	}
}
