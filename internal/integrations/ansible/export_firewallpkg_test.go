// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"slices"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/opafra/lemano/api/v1alpha1"
)

// The modules that write a firewall's rules need its package on the
// target, so the project installs it even where the source's image came
// with it.
func TestExportInstallsTheFirewallBackendsPackage(t *testing.T) {
	ufwRule := obj("FirewallRule", "in/tcp/22/", map[string]any{"entry": "rule", "backend": "ufw", "action": "accept",
		"direction": "in", "protocol": "tcp", "port": "22", "family": "ip", "position": float64(1), "enabled": true,
		"expression": "allow tcp 22 0.0.0.0/0 any 0.0.0.0/0 in"})
	firewalldRule := obj("FirewallRule", "firewalld/public/5da6a6703306", map[string]any{"entry": "rule", "backend": "firewalld",
		"zone": "public", "expression": "service https", "action": "accept", "enabled": true})
	zone := file("/etc/firewalld/zones/public.xml", "0644", "none", false)
	pkg := func(name string, system bool) v1alpha1.ObjectItem {
		return obj("Package", name, map[string]any{"version": "1.0", "manual": true, "installedWithSystem": system,
			"origin": "http://deb.debian.org/debian bookworm/main"})
	}
	local := obj("Package", "ufw", map[string]any{"version": "1.0", "manual": true, "origin": "local"})
	for _, tc := range []struct {
		name  string
		items []v1alpha1.ObjectItem
		opts  ExportOptions
		want  []string
	}{
		{"ufw of the image", []v1alpha1.ObjectItem{pkg("ufw", true), ufwRule}, ExportOptions{}, []string{"ufw"}},
		{"ufw not recorded", []v1alpha1.ObjectItem{ufwRule}, ExportOptions{}, []string{"ufw"}},
		{"ufw kept once with --all", []v1alpha1.ObjectItem{pkg("ufw", true), ufwRule}, ExportOptions{All: true}, []string{"ufw"}},
		{"firewalld of the image", []v1alpha1.ObjectItem{pkg("firewalld", true), firewalldRule, zone}, ExportOptions{}, []string{"firewalld"}},
		{"both", []v1alpha1.ObjectItem{ufwRule, firewalldRule, zone}, ExportOptions{}, []string{"firewalld", "ufw"}},
		{"no rule, no package", []v1alpha1.ObjectItem{pkg("ufw", true)}, ExportOptions{}, nil},
		{"a package from a local file cannot be installed", []v1alpha1.ObjectItem{local, ufwRule}, ExportOptions{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ExportHost{Host: "web1", Objects: &v1alpha1.ObjectList{Target: "web1", Generation: 1, Items: tc.items}}
			p := mustExport(t, tc.opts, h)
			var defaults map[string]any
			if raw, ok := p.Files["roles/packages/defaults/main.yml"]; ok {
				if err := yaml.Unmarshal(raw, &defaults); err != nil {
					t.Fatal(err)
				}
			}
			var got []string
			names, _ := defaults["packages_names"].([]any)
			for _, n := range names {
				got = append(got, n.(string))
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("packages = %q, want %q", got, tc.want)
			}
		})
	}
}
