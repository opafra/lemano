// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"slices"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

func TestSSHPorts(t *testing.T) {
	tests := []struct {
		name  string
		eff   map[string][]string
		ports []int
		every bool
	}{
		{"both families", map[string][]string{"port": {"22"}, "listenaddress": {"0.0.0.0:22", "[::]:22"}}, []int{22}, true},
		{"several ports", map[string][]string{"port": {"22", "2222"}, "listenaddress": {"0.0.0.0:22", "[::]:22", "0.0.0.0:2222", "[::]:2222"}}, []int{22, 2222}, true},
		{"an address of one interface", map[string][]string{"port": {"2222"}, "listenaddress": {"10.0.0.5:2222"}}, []int{2222}, false},
		{"an IPv6 wildcard of a dual-stack socket", map[string][]string{"port": {"2222"}, "listenaddress": {"[::]:2222"}, "socketbindipv6only": {"both"}}, []int{2222}, true},
		{"an IPv6 wildcard of an IPv6-only socket", map[string][]string{"port": {"2222"}, "listenaddress": {"[::]:2222"}, "socketbindipv6only": {"ipv6-only"}}, []int{2222}, false},
		{"an IPv6-only socket with an IPv4 wildcard", map[string][]string{"port": {"2222"}, "listenaddress": {"0.0.0.0:2222", "[::]:2222"}, "socketbindipv6only": {"ipv6-only"}}, []int{2222}, true},
		{"one port reached, another not", map[string][]string{"port": {"22", "2222"}, "listenaddress": {"0.0.0.0:22", "10.0.0.5:2222"}}, []int{22, 2222}, false},
		{"no address reported", map[string][]string{"port": {"22"}}, []int{22}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ports, every := sshPorts(&v1alpha1.Facts{SSH: &v1alpha1.SSH{Effective: tc.eff}})
			if !slices.Equal(ports, tc.ports) || every != tc.every {
				t.Errorf("sshPorts = %v, %v; want %v, %v", ports, every, tc.ports, tc.every)
			}
		})
	}
}

func TestSSHSocketFiles(t *testing.T) {
	for p, want := range map[string]bool{
		"/etc/systemd/system/ssh.socket.d/any-name.conf": true,
		"/etc/systemd/system/sshd.socket.d/x.conf":       true,
		"/etc/systemd/system/ssh.socket":                 true,
		"/etc/systemd/system/other.socket.d/x.conf":      false,
		"/etc/systemd/system/ssh.service.d/x.conf":       false,
		"/etc/systemd/system/ssh.socket.wants/x":         false,
	} {
		if got := isSSHSocketFile(p); got != want {
			t.Errorf("isSSHSocketFile(%q) = %v, want %v", p, got, want)
		}
	}
}
