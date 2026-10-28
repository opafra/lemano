// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package targets

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestExternalPasswordReference checks that a reference of a scheme
// Lemano does not know is kept as written, for its helper to read, and
// that the target remembers the folder of its file to read relative paths
// against; and that a malformed one is refused.
func TestExternalPasswordReference(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "web.yaml")
	ref := "ansible://Web_01?config=../ansible.cfg&inventory=hosts.yml"
	got, err := Parse(file, []byte(connDoc("    password: '"+ref+"'", "    sudoPassword: vault://kv/web")))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	c := got[0].ToConnector()
	if c.Password != ref || c.SudoPassword != "vault://kv/web" || c.ReferenceDir != dir {
		t.Errorf("password %q, sudoPassword %q, dir %q", c.Password, c.SudoPassword, c.ReferenceDir)
	}
	for _, bad := range []string{"ansible://", "Ansible://x", "p4ssw0rd"} {
		if _, err := Parse(file, []byte(connDoc("    password: '"+bad+"'"))); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// TestPasswordFields checks spec.connector.password and sudoPassword:
// references only, a relative file made absolute, and a password written
// in the file refused without being repeated.
func TestPasswordFields(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "web.yaml")
	got, err := Parse(file, []byte(connDoc("    password: env:WEB_PW", "    sudoPassword: file:secrets/sudo")))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	c := got[0].ToConnector()
	if c.Password != "env:WEB_PW" || c.SudoPassword != "file:"+filepath.Join(dir, "secrets", "sudo") {
		t.Errorf("password, sudoPassword = %q, %q", c.Password, c.SudoPassword)
	}
	got, err = Parse(file, []byte(connDoc("    sudoPassword: prompt")))
	if err != nil || got[0].Connector.SudoPassword != "prompt" || got[0].Connector.Password != "" {
		t.Errorf("prompt: %+v, %v", got, err)
	}
	for _, field := range []string{"password", "sudoPassword"} {
		_, err := Parse(file, []byte(connDoc("    "+field+": Tr0ub4dor-and-3")))
		if err == nil {
			t.Fatalf("%s: a password written in the file was accepted", field)
		}
		if strings.Contains(err.Error(), "Tr0ub4dor") || !strings.Contains(err.Error(), "reference") {
			t.Errorf("%s: error %q", field, err)
		}
	}
}
