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
		{"a reset, then both families on one port", "ssh.socket", "Listen=0.0.0.0:24713 (Stream)\nListen=[::]:24713 (Stream)\n", "permitrootlogin no\nlistenaddress 0.0.0.0:24713\nport 24713\nlistenaddress [::]:24713"},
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

// TestFactsContainerEngineWithoutNetworks: a container engine that has
// only its default networks makes the count of the others zero, and the
// command that counts them then exits with a failure. That must not stop
// the step: every fact after the container read, the SSH settings
// included, is still reported.
func TestFactsContainerEngineWithoutNetworks(t *testing.T) {
	const docker = `case "$1" in
info) echo inactive ;;
network) printf 'bridge\nhost\nnone\n' ;;
esac`
	const sshd = `printf 'port 22\npermitrootlogin no\n'`
	got := runFactsStep(t, stepEnv{Tools: map[string]string{"docker": docker, "sshd": sshd, "id": "echo 0"}})
	if g, want := got.Values["containers"], "docker\t0\t0\t0\t0\t\t"; g != want {
		t.Errorf("containers = %q, want %q", g, want)
	}
	if got.Values[FactSSHEffective] != "port 22\npermitrootlogin no" {
		t.Errorf("ssh.effective = %q, not reported after the container read", got.Values[FactSSHEffective])
	}
	if got.Values[FactSSHPermitRootLogin] != "no" {
		t.Errorf("ssh.permitRootLogin = %q", got.Values[FactSSHPermitRootLogin])
	}
}
