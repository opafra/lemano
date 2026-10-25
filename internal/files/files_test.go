// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestExcluded(t *testing.T) {
	e := NewExcluder([]string{"/opt/app/cache", "/etc/app/*.bak", "/srv/x"})
	tests := []struct {
		path string
		want bool
	}{
		// The shipped list, by name at any depth.
		{"/etc/ld.so.cache", true},
		{"/etc/nologin", true},
		{"/etc/apt/sources.list.old", true},
		{"/etc/nginx/.nginx.conf.swp", true},
		{"/etc/nginx/nginx.conf~", true},
		{"/etc/#hosts#", true},
		{"/etc/.git/config", true},
		{"/etc/.etckeeper", true},
		{"/etc/python3/x.pyc", true},
		{"/etc/app/server.log", true},
		// The shipped list, by path under /etc.
		{"/etc/lvm/cache/.cache", true},
		{"/etc/udev/hwdb.bin", true},
		{"/etc/apparmor.d/cache/usr.bin.man", true},
		{"/etc/sv/ssh/supervise/status", true},
		{"/etc/random-seed", true},
		{"/etc/cups/certs/0", true},
		// The machine's identity, wherever a copy lies.
		{"/etc/machine-id", true},
		{"/var/lib/dbus/machine-id", true},
		{"/run/machine-id", true},
		{"/proc/sys/kernel/random/boot_id", true},
		// Real configuration stays.
		{"/etc/hosts", false},
		{"/etc/hosts.deny", false},
		{"/etc/lvm/lvm.conf", false},
		{"/etc/sub/random-seed", false},
		{"/etc/sub/machine-id", false},
		{"/etc/machine-id.d", false},
		{"/etc/udev/rules.d/hwdb.bin.rules", false},
		{"/etc/ssh/sshd_config.dpkg-dist", false},
		{"/etc/catalog", false},
		// Outside /etc, only the target's own exclusions apply.
		{"/usr/local/etc/ld.so.cache", false},
		{"/opt/app/cache/a/b", true},
		{"/opt/app/cachex", false},
		{"/etc/app/x.bak", true},
		{"/etc/app/sub/x.bak", false}, // "*" stays within one element
		{"/srv/x", true},
	}
	for _, tt := range tests {
		if got := e.Excluded(tt.path); got != tt.want {
			t.Errorf("Excluded(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
}

func TestMatchPaths(t *testing.T) {
	paths := []string{"/etc/app/token", "/etc/ssl/private", "/etc/*/secret.key"}
	for _, tt := range []struct {
		path string
		want bool
	}{
		{"/etc/app/token", true},
		{"/etc/app/token2", false},
		{"/etc/ssl/private/server.key", true},
		{"/etc/nginx/secret.key", true},
		{"/etc/nginx/sub/secret.key", false},
		{"/etc/hosts", false},
	} {
		if got := MatchPaths(paths, tt.path); got != tt.want {
			t.Errorf("MatchPaths(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
	if MatchPaths(nil, "/etc/hosts") {
		t.Error("no paths match nothing")
	}
}

func TestBinary(t *testing.T) {
	for _, tt := range []struct {
		in   []byte
		want bool
	}{
		{[]byte("text\n"), false},
		{[]byte("caf\xc3\xa9\n"), false},
		{[]byte{}, false},
		{[]byte("a\x00b"), true},
		{[]byte("\xff\xfe"), true},
	} {
		if got := Binary(tt.in); got != tt.want {
			t.Errorf("Binary(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestFoldParked(t *testing.T) {
	paths := []string{
		"/etc/ssh/sshd_config", "/etc/ssh/sshd_config.dpkg-dist", "/etc/ssh/sshd_config.dpkg-old",
		"/etc/default/grub", "/etc/default/grub.ucf-dist",
		"/etc/yum.conf", "/etc/yum.conf.rpmnew",
		"/etc/gone.conf.rpmsave",
		"/etc/hosts",
	}
	drop, parked := FoldParked(paths)
	wantDrop := map[string]bool{
		"/etc/ssh/sshd_config.dpkg-dist": true, "/etc/ssh/sshd_config.dpkg-old": true,
		"/etc/default/grub.ucf-dist": true, "/etc/yum.conf.rpmnew": true,
	}
	if diff := cmp.Diff(wantDrop, drop); diff != "" {
		t.Errorf("drop (-want +got):\n%s", diff)
	}
	wantParked := map[string][]string{
		"/etc/ssh/sshd_config": {"/etc/ssh/sshd_config.dpkg-dist", "/etc/ssh/sshd_config.dpkg-old"},
		"/etc/default/grub":    {"/etc/default/grub.ucf-dist"},
		"/etc/yum.conf":        {"/etc/yum.conf.rpmnew"},
	}
	if diff := cmp.Diff(wantParked, parked); diff != "" {
		t.Errorf("parked (-want +got):\n%s", diff)
	}
	if _, ok := ParkedBase("/etc/.rpmnew"); ok {
		t.Error("a bare suffix has no file to belong to")
	}
}

func TestParseContentLimit(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want int64
	}{
		{"1", 1}, {"1048576", 1 << 20}, {"512Ki", 512 << 10}, {"1Mi", 1 << 20},
		{"50M", 50_000_000}, {"47Mi", 47 << 20}, {"300k", 300_000},
	} {
		got, err := ParseContentLimit(tt.in)
		if err != nil || got != tt.want {
			t.Errorf("ParseContentLimit(%q) = %d, %v; want %d", tt.in, got, err, tt.want)
		}
	}
	for _, bad := range []string{"", "0", "-1", "51M", "48Mi", "50000001", "1G", "1 Mi", "Mi", "1.5M"} {
		if _, err := ParseContentLimit(bad); err == nil {
			t.Errorf("ParseContentLimit(%q) accepted", bad)
		}
	}
}
