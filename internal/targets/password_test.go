// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package targets

import (
	"path/filepath"
	"strings"
	"testing"
)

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
