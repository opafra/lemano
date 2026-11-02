// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import "testing"

// TestFactsSSHSocket: when the systemd socket of sshd is active, the ports
// and addresses sshd listens on are the socket's, as systemd merged them,
// and not the Port and ListenAddress settings sshd -T prints.
func TestFactsSSHSocket(t *testing.T) {
	const sshd = `printf 'port 22\nlistenaddress 0.0.0.0:22\nlistenaddress [::]:22\npermitrootlogin no\n'`
	const plain = "port 22\nlistenaddress 0.0.0.0:22\nlistenaddress [::]:22\npermitrootlogin no"
	tests := []struct {
		name   string
		active string // the unit systemctl reports active, "" for none
		listen string // what systemctl show -p Listen prints
		want   string
	}{
		{"a drop-in with a reset", "ssh.socket", "Listen=[::]:2222 (Stream)\n", "permitrootlogin no\nlistenaddress [::]:2222\nport 2222"},
		{"a drop-in without a reset", "ssh.socket", "Listen=0.0.0.0:22 (Stream)\nListen=[::]:22 (Stream)\nListen=[::]:2222 (Stream)\n", "permitrootlogin no\nlistenaddress 0.0.0.0:22\nport 22\nlistenaddress [::]:22\nlistenaddress [::]:2222\nport 2222"},
		{"several ports, both families", "ssh.socket", "Listen=0.0.0.0:2200 (Stream)\nListen=[::]:2200 (Stream)\nListen=0.0.0.0:2201 (Stream)\n", "permitrootlogin no\nlistenaddress 0.0.0.0:2200\nport 2200\nlistenaddress [::]:2200\nlistenaddress 0.0.0.0:2201\nport 2201"},
		{"an address with a port", "sshd.socket", "Listen=10.0.0.5:2222 (Stream)\n", "permitrootlogin no\nlistenaddress 10.0.0.5:2222\nport 2222"},
		{"other kinds of listener are ignored", "ssh.socket", "Listen=/run/ssh.sock (Stream)\nListen=[::]:2222 (Datagram)\nListen=[::]:2223 (Stream)\n", "permitrootlogin no\nlistenaddress [::]:2223\nport 2223"},
		{"the socket is not active", "", "Listen=[::]:2222 (Stream)\n", plain},
		{"the socket holds nothing usable", "ssh.socket", "", plain},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			systemctl := `case "$1" in
is-active) [ "$3" = "` + tc.active + `" ] ;;
show) cat "$LEMANO_ROOT/listen" ;;
esac`
			got := runFactsStep(t, stepEnv{
				Tools: map[string]string{"sshd": sshd, "id": "echo 0", "systemctl": systemctl},
				Files: map[string]string{"listen": tc.listen},
			})
			if g := got.Values[FactSSHEffective]; g != tc.want {
				t.Errorf("ssh.effective = %q, want %q", g, tc.want)
			}
		})
	}
}

// TestFactsSSHSocketBindIPv6Only: a wildcard IPv6 address takes IPv4 only
// when the socket is not IPv6-only, so the setting is sent with the
// addresses.
func TestFactsSSHSocketBindIPv6Only(t *testing.T) {
	const sshd = `printf 'port 22
permitrootlogin no
'`
	for _, v6 := range []string{"ipv6-only", "both", "default"} {
		t.Run(v6, func(t *testing.T) {
			systemctl := `case "$1" in
is-active) [ "$3" = "ssh.socket" ] ;;
show) printf 'Listen=[::]:2222 (Stream)\n' ; printf 'BindIPv6Only=` + v6 + `\n' ;;
esac`
			got := runFactsStep(t, stepEnv{Tools: map[string]string{"sshd": sshd, "id": "echo 0", "systemctl": systemctl}})
			want := "permitrootlogin no\n" + "socketbindipv6only " + v6 + "\n" + "listenaddress [::]:2222\nport 2222"
			if g := got.Values[FactSSHEffective]; g != want {
				t.Errorf("ssh.effective = %q, want %q", g, want)
			}
		})
	}
}
