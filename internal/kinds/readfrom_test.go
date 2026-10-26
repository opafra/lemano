// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package kinds

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestReadFromRefused(t *testing.T) {
	tests := []struct {
		name, readFrom, want string
	}{
		{"a field that does not exist", "readFrom: path", "neither the identity nor a status field"},
		{"one of several identity fields", "readFrom: scope", "one of several identity fields"},
		{"a field that is not a string", "readFrom: env", "must be a string"},
		{"a sensitive field", "readFrom: command", "is sensitive"},
		{"not a field name", "readFrom: File", "does not match the contract"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(cronFS(t, func(m fstest.MapFS) {
				replaceIn(m, "cron/kind.yaml", "readFrom: file", tt.readFrom)
			}))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Load error = %v, want one containing %q", err, tt.want)
			}
		})
	}
	// A volatile field is not stored.
	_, err := Load(cronFS(t, func(m fstest.MapFS) {
		replaceIn(m, "cron/kind.yaml", "volatile: []", "volatile: [file]")
	}))
	if err == nil || !strings.Contains(err.Error(), "readFrom file is volatile") {
		t.Errorf("Load with a volatile readFrom: error = %v", err)
	}
}

func TestReadFromBuiltin(t *testing.T) {
	set, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"Cron": "file", "File": "path", "SudoRule": "name", "SshAuthorizedKey": "file"}
	for _, k := range set.All() {
		if k.ReadFrom != want[k.Name] {
			t.Errorf("%s: readFrom = %q, want %q", k.Name, k.ReadFrom, want[k.Name])
		}
	}
}

func TestSource(t *testing.T) {
	file := &Kind{Identity: []string{"path"}, ReadFrom: "path"}
	cron := &Kind{Identity: []string{"scope", "entry"}, ReadFrom: "file"}
	none := &Kind{Identity: []string{"name"}}
	for _, tc := range []struct {
		name   string
		k      *Kind
		id     string
		status map[string]any
		want   string
		ok     bool
	}{
		{"the identity", file, "/etc/cron.d/backup", nil, "/etc/cron.d/backup", true},
		{"a status field", cron, "root/0a1b2c3d4e5f", map[string]any{"file": "/var/spool/cron/crontabs/root"}, "/var/spool/cron/crontabs/root", true},
		{"a status field that is absent", cron, "root/0a1b2c3d4e5f", map[string]any{}, "", false},
		{"not an absolute path", cron, "x", map[string]any{"file": "crontab"}, "", false},
		{"not a string", cron, "x", map[string]any{"file": 3}, "", false},
		{"no readFrom", none, "/etc/x", nil, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tc.k.Source(tc.id, tc.status)
			if got != tc.want || ok != tc.ok {
				t.Errorf("Source = %q, %v; want %q, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestCovers(t *testing.T) {
	for _, tc := range []struct {
		scope, source string
		want          bool
	}{
		{"/etc/crontab", "/etc/crontab", true},
		{"/etc/cron.d", "/etc/cron.d/backup", true},
		{"/etc/cron.d/", "/etc/cron.d/backup", true},
		{"/var/spool/cron/crontabs", "/var/spool/cron/crontabs/root", true},
		{"/etc/cron.d", "/etc/cron.daily/logrotate", false},
		{"/etc/crontab", "/etc/crontab2", false},
		{"/", "/etc/x", true},
		{"", "/etc/x", false},
		{"nft", "nft", false},
		{"AuthorizedKeysFile", "AuthorizedKeysFile", false},
	} {
		if got := Covers(tc.scope, tc.source); got != tc.want {
			t.Errorf("Covers(%q, %q) = %v, want %v", tc.scope, tc.source, got, tc.want)
		}
	}
}
