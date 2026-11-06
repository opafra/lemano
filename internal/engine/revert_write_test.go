// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"testing"

	"github.com/opafra/lemano/internal/connector"
)

// The host's listener check uses the connection the pass resolved, with
// the user's ssh configuration applied, not the target file's fields.
func TestConnectsToUsesTheResolvedConnection(t *testing.T) {
	for _, tc := range []struct {
		name    string
		ct      connector.Target
		port    int
		address string
	}{
		{"default port", connector.Target{Host: "web-07"}, connector.DefaultPort, ""},
		{"port and address from the ssh configuration", connector.Target{Host: "10.0.0.7", Port: 2222}, 2222, "10.0.0.7"},
		{"jump hosts from the ssh configuration", connector.Target{Host: "10.0.0.7", Port: 2222, Jumps: []connector.Hop{{Host: "gw"}}}, 0, ""},
		{"jump host named in the target", connector.Target{Host: "10.0.0.7", ProxyJump: "gw"}, 0, ""},
		{"proxy command", connector.Target{Host: "10.0.0.7", ProxyCommand: "nc %h %p"}, 0, ""},
		{"settings turned off", connector.Target{Host: "10.0.0.7", ProxyJump: "none", ProxyCommand: "none"}, connector.DefaultPort, "10.0.0.7"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			port, address := connectsTo(tc.ct)
			if port != tc.port || address != tc.address {
				t.Errorf("connectsTo(%+v) = %d, %q, want %d, %q", tc.ct, port, address, tc.port, tc.address)
			}
		})
	}
}
