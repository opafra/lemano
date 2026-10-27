// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package targets

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/connector"
)

// TestAnsiblePasswordReference checks that the inventories of an ansible:
// reference are read against the target file's directory, as a file:
// path is, and that other sources are left as they are.
func TestAnsiblePasswordReference(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "web.yaml")
	ref := "ansible://Web_01?inventory=../inv/hosts.yml&inventory=%2Fabs%2Fhosts&inventory=~/inv&inventory=a.example.com,b.example.com,"
	got, err := Parse(file, []byte(connDoc("    password: '"+ref+"'", "    sudoPassword: ansible://Web_01?inventory=hosts.yml")))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	c := got[0].ToConnector()
	want := "ansible://Web_01?inventory=" + escapedPath(filepath.Join(dir, "..", "inv", "hosts.yml")) +
		"&inventory=/abs/hosts&inventory=~/inv&inventory=a.example.com,b.example.com,"
	if c.Password != want {
		t.Errorf("password = %q, want %q", c.Password, want)
	}
	if want := "ansible://Web_01?inventory=" + escapedPath(filepath.Join(dir, "hosts.yml")); c.SudoPassword != want {
		t.Errorf("sudoPassword = %q, want %q", c.SudoPassword, want)
	}
	// The configuration file is read against the file's directory too.
	got, err = Parse(file, []byte(connDoc("    password: ansible://web?config=../ansible.cfg&inventory=hosts.yml")))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if want := "ansible://web?config=" + escapedPath(filepath.Join(dir, "..", "ansible.cfg")) + "&inventory=" + escapedPath(filepath.Join(dir, "hosts.yml")); got[0].ToConnector().Password != want {
		t.Errorf("password = %q, want %q", got[0].ToConnector().Password, want)
	}
	if _, err := Parse(file, []byte(connDoc("    password: ansible://a:b"))); err == nil {
		t.Error("a host name that is an Ansible pattern was accepted")
	}
}

// escapedPath is how a reference writes a path: the characters of a path
// that a query needs no encoding for stay as they are.
func escapedPath(p string) string {
	return connector.SecretRef{Kind: connector.SecretAnsible, Value: "h", Inventories: []string{filepath.ToSlash(p)}}.String()[len("ansible://h?inventory="):]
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
