// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"testing"

	"github.com/opafra/lemano/internal/dnfhistory"
)

func TestParseNEVRA(t *testing.T) {
	tests := []struct {
		evr  string
		want dnfhistory.NEVRA
		ok   bool
	}{
		{"5.1.8-9.el9", dnfhistory.NEVRA{Version: "5.1.8", Release: "9.el9"}, true},
		{"1:1.0.9-9.el9_8", dnfhistory.NEVRA{Epoch: 1, Version: "1.0.9", Release: "9.el9_8"}, true},
		{"0:2.34-100.el9", dnfhistory.NEVRA{Version: "2.34", Release: "100.el9"}, true},
		{"2026.2.92_v9.0.319-90.3.el9_8", dnfhistory.NEVRA{Version: "2026.2.92_v9.0.319", Release: "90.3.el9_8"}, true},
		{"", dnfhistory.NEVRA{}, false},
		{"no-release-", dnfhistory.NEVRA{}, false},
		{"-1", dnfhistory.NEVRA{}, false},
		{"1.0", dnfhistory.NEVRA{}, false},
		{"x:1.0-1", dnfhistory.NEVRA{}, false},
	}
	for _, tt := range tests {
		got, ok := parseNEVRA("bash", "x86_64", tt.evr)
		tt.want.Package = dnfhistory.Package{Name: "bash", Arch: "x86_64"}
		if ok != tt.ok || (ok && got != tt.want) {
			t.Errorf("parseNEVRA(%q) = %+v, %v, want %+v, %v", tt.evr, got, ok, tt.want, tt.ok)
		}
	}
}
