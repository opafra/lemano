// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"fmt"
	"slices"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/opafra/lemano/api/v1alpha1"
)

// ufw applies the first rule that matches, and the module appends each
// rule it adds: the rules must come in the source's order, not in the
// order of their identities.
func TestExportUfwRulesInSourceOrder(t *testing.T) {
	rule := func(id string, pos int, family, action, port, expr string) v1alpha1.ObjectItem {
		return obj("FirewallRule", id, map[string]any{"entry": "rule", "backend": "ufw", "action": action,
			"direction": "in", "protocol": "tcp", "port": port, "family": family, "position": float64(pos),
			"expression": expr, "enabled": true})
	}
	items := []v1alpha1.ObjectItem{
		// Identity order puts 22 before 80 before 99; ufw's order is
		// deny 80 from a host, allow 80, then 22, then the IPv6 copies.
		rule("in/tcp/22/", 3, "ip", "accept", "22", "allow tcp 22 0.0.0.0/0 any 0.0.0.0/0 in"),
		rule("in/tcp/22/#2", 6, "ip6", "accept", "22", "allow tcp 22 ::/0 any ::/0 in"),
		rule("in/tcp/80/", 2, "ip", "accept", "80", "allow tcp 80 0.0.0.0/0 any 0.0.0.0/0 in"),
		rule("in/tcp/80/#2", 5, "ip6", "accept", "80", "allow tcp 80 ::/0 any ::/0 in"),
		rule("in/tcp/99/", 4, "ip", "accept", "99", "allow tcp 99 0.0.0.0/0 53 0.0.0.0/0 in"),
		obj("FirewallRule", "in/tcp/80/192.0.2.7", map[string]any{"entry": "rule", "backend": "ufw", "action": "drop",
			"direction": "in", "protocol": "tcp", "port": "80", "source": "192.0.2.7", "family": "ip", "position": float64(1),
			"expression": "deny tcp 80 0.0.0.0/0 any 192.0.2.7 in", "enabled": true}),
	}
	h := ExportHost{Host: "web1", Objects: &v1alpha1.ObjectList{Target: "web1", Generation: 1, Items: items}}
	p := mustExport(t, ExportOptions{}, h)
	var defaults map[string]any
	if err := yaml.Unmarshal(p.Files["roles/firewall/defaults/main.yml"], &defaults); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range defaults["firewall_ufw_rules"].([]any) {
		m := r.(map[string]any)
		s := fmt.Sprint(m["rule"], " ", m["port"])
		if f, ok := m["from_ip"]; ok {
			s += " from " + fmt.Sprint(f)
		}
		if f, ok := m["from_port"]; ok {
			s += " sport " + fmt.Sprint(f)
		}
		got = append(got, s)
	}
	want := []string{"deny 80 from 192.0.2.7", "allow 80", "allow 22", "allow 99 sport 53"}
	if !slices.Equal(got, want) {
		t.Errorf("ufw rules = %q, want %q", got, want)
	}
}
