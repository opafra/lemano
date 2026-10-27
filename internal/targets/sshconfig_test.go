// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package targets

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
)

// TestSSHConfigField checks spec.connector.sshConfig: on unless the file
// turns it off, and only a boolean.
func TestSSHConfigField(t *testing.T) {
	file := filepath.Join(t.TempDir(), "web.yaml")
	for _, tc := range []struct {
		name  string
		extra []string
		want  bool
	}{
		{"left out", nil, true},
		{"true", []string{"    sshConfig: true"}, true},
		{"false", []string{"    sshConfig: false"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(file, []byte(connDoc(tc.extra...)))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if got[0].Connector.SSHConfig != tc.want {
				t.Errorf("SSHConfig = %v, want %v", got[0].Connector.SSHConfig, tc.want)
			}
			if got[0].ToConnector().SSHConfig != tc.want {
				t.Errorf("ToConnector().SSHConfig = %v, want %v", got[0].ToConnector().SSHConfig, tc.want)
			}
		})
	}
	_, err := Parse(file, []byte(connDoc(`    sshConfig: "no"`)))
	if err == nil || !strings.Contains(err.Error(), "sshConfig") {
		t.Errorf("a string sshConfig: error = %v, want one naming the field", err)
	}
}

// TestDefaultedSettings checks that the settings a file leaves out are
// named, and reach the connector empty so that the user's ssh
// configuration can set them, while the target keeps showing the defaults.
func TestDefaultedSettings(t *testing.T) {
	file := filepath.Join(t.TempDir(), "web.yaml")
	for _, tc := range []struct {
		name          string
		extra         []string
		wantDefaulted []string
		wantPort      int
		wantUser      string
		wantCred      string
	}{
		{"none stated", nil, []string{SettingPort, SettingUser, SettingCredential}, 0, "", ""},
		{"port stated", []string{"    port: 2222"}, []string{SettingUser, SettingCredential}, 2222, "", ""},
		{"port 22 stated", []string{"    port: 22"}, []string{SettingUser, SettingCredential}, 22, "", ""},
		{"user stated", []string{"    user: lemano"}, []string{SettingPort, SettingCredential}, 0, "lemano", ""},
		{"credential stated", []string{"    credential: agent"}, []string{SettingPort, SettingUser}, 0, "", "agent"},
		{"all stated", []string{"    port: 22", "    user: ops", "    credential: env:KEY"}, nil, 22, "ops", "env:KEY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(file, []byte(connDoc(tc.extra...)))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			c := got[0].Connector
			if diff := cmp.Diff(tc.wantDefaulted, c.Defaulted, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("Defaulted (-want +got):\n%s", diff)
			}
			if c.Port == 0 || c.User == "" || c.Credential == "" {
				t.Errorf("the target lost its defaults: %+v", c)
			}
			ct := got[0].ToConnector()
			if ct.Port != tc.wantPort || ct.User != tc.wantUser || ct.Credential != tc.wantCred {
				t.Errorf("ToConnector port, user, credential = %d, %q, %q; want %d, %q, %q",
					ct.Port, ct.User, ct.Credential, tc.wantPort, tc.wantUser, tc.wantCred)
			}
			if ct.Login() != c.User && tc.wantUser == "" {
				t.Errorf("the connector's default login %q differs from the target's %q", ct.Login(), c.User)
			}
		})
	}
}
