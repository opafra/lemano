// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.yaml.in/yaml/v3"

	"github.com/opafra/lemano/api/v1alpha1"
)

func sampleDeclaration() *v1alpha1.Declaration {
	return &v1alpha1.Declaration{
		TypeMeta: v1alpha1.TypeMeta{APIVersion: v1alpha1.APIVersion, Kind: v1alpha1.KindSpec},
		Metadata: v1alpha1.DeclarationMeta{Name: "web-07", Annotations: map[string]string{
			"lemano.dev/generated-from": "web-07, generation 5 (2026-11-24T09:15:00Z), baseline generation 4"}},
		Spec: v1alpha1.DeclarationSpec{
			Targets: v1alpha1.DeclarationTargets{Names: []string{"web-07"}},
			Resources: []v1alpha1.DeclaredGroup{
				{Kind: "Package", Items: []v1alpha1.DeclaredItem{
					{Name: "nginx", Spec: map[string]any{"version": "1.22.1-9", "hold": true}, Order: []string{"version", "hold"}},
					{Name: "tzdata", Spec: map[string]any{"version": "2024a"}, Order: []string{"version"},
						Comments: []string{"changed in generation 5 by alice (sudo)"}},
				}},
				{Kind: "Service",
					Defaults: map[string]any{"state": "running"}, DefaultsOrder: []string{"state"},
					Names: []string{"cron", "dbus", "ssh"},
					Items: []v1alpha1.DeclaredItem{
						{Name: "nginx", Spec: map[string]any{"enabled": true}, Order: []string{"enabled"}},
						{Name: "getty@", Spec: map[string]any{"state": nil, "enabled": true}, Order: []string{"state", "enabled"}},
					}},
				{Kind: "File",
					Defaults: map[string]any{"owner": "root", "group": "root", "mode": "0644"}, DefaultsOrder: []string{"owner", "group", "mode"},
					Items: []v1alpha1.DeclaredItem{
						{Name: "/etc/nginx/nginx.conf", Spec: map[string]any{"content": "user www-data;\nworker_processes 2;\n"}, Order: []string{"content"}},
						{Name: "/etc/app/long-name-for-a-configuration-file.conf",
							Spec:  map[string]any{"owner": "application-owner", "source": "files/etc/app/long-name-for-a-configuration-file.conf"},
							Order: []string{"owner", "source"}},
					}},
				{Kind: "Cron", Items: []v1alpha1.DeclaredItem{
					{Name: "alice/aaaa", Spec: map[string]any{"user": "alice", "command": "/usr/bin/true"}, Order: []string{"user", "command"}},
					{Name: "alice/bbbb", Spec: map[string]any{"user": "alice"}, Order: []string{"user"},
						Comments: []string{"command left out: /var/spool/cron/crontabs/alice is not readable by every user"}},
				}},
				{Kind: "Group", Names: []string{"empty"}},
			},
		},
		Head: []string{"Declaration of the 6 of the 90 objects read on web-07 that define the server.", "The others are counted, not listed:", "  Sysctl 84: rule"},
	}
}

func TestDeclarationYAMLShape(t *testing.T) {
	out, err := declarationYAML(sampleDeclaration())
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	t.Log("\n" + text)
	for _, want := range []string{
		"# Declaration of the 6 of the 90 objects read on web-07 that define the server.\n",
		"kind: Spec\n",
		"    - kind: Service\n      defaults:\n        state: running\n      names: [cron, dbus, ssh]\n      items:\n        - name: nginx\n          spec:\n            enabled: true\n",
		"        - name: getty@\n          spec:\n            state: null\n            enabled: true\n",
		"      defaults:\n        owner: root\n        group: root\n        mode: \"0644\"\n",
		"        # changed in generation 5 by alice (sudo)\n        - name: tzdata\n",
		"            content: |\n              user www-data;\n              worker_processes 2;\n",
		"        - name: alice/aaaa\n          spec:\n            user: alice\n            command: /usr/bin/true\n",
		"        # command left out: /var/spool/cron/crontabs/alice is not readable by every user\n        - name: alice/bbbb\n",
		"    - kind: Group\n      names: [empty]\n",
		"  targets:\n    names: [web-07]\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("document lacks %q", want)
		}
	}
	// Block style for every mapping; only a group's names are in flow
	// style.
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		if strings.Contains(l, ": {") || strings.Contains(l, "{}") {
			t.Errorf("a mapping in flow style: %s", l)
		}
		if strings.Contains(l, ": [") && !strings.Contains(l, "names: [") {
			t.Errorf("a list in flow style: %s", l)
		}
	}
}

// The document is YAML that reads back as the declaration: its data is
// what the JSON form holds, the comments aside.
func TestDeclarationYAMLRoundTrips(t *testing.T) {
	d := sampleDeclaration()
	out, err := declarationYAML(d)
	if err != nil {
		t.Fatal(err)
	}
	var fromYAML map[string]any
	if err := yaml.Unmarshal(out, &fromYAML); err != nil {
		t.Fatalf("not YAML: %v\n%s", err, out)
	}
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	var fromJSON map[string]any
	if err := json.Unmarshal(raw, &fromJSON); err != nil {
		t.Fatal(err)
	}
	if _, ok := fromYAML["formatVersion"]; ok {
		t.Error("the document carries a formatVersion: its apiVersion is its version")
	}
	if diff := cmp.Diff(normalise(fromJSON), normalise(fromYAML)); diff != "" {
		t.Errorf("YAML and JSON differ (-json +yaml):\n%s", diff)
	}
}

// normalise turns every number into a float64, as JSON reads them.
func normalise(v any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

// Names that do not fit on one line are written one to a line, in block
// style; those that fit stay on one line.
func TestDeclarationYAMLNamesBlockWhenLong(t *testing.T) {
	d := sampleDeclaration()
	var names []string
	for i := range 20 {
		names = append(names, fmt.Sprintf("service-number-%02d", i))
	}
	d.Spec.Resources = []v1alpha1.DeclaredGroup{{Kind: "Service", Names: names}}
	out, err := declarationYAML(d)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	if !strings.Contains(text, "      names:\n        - service-number-00\n        - service-number-01\n") {
		t.Errorf("long names are not in block style:\n%s", text)
	}
	if strings.Contains(text, "names: [service") {
		t.Errorf("long names on one line:\n%s", text)
	}
	var back struct {
		Spec struct{ Resources []struct{ Names []string } }
	}
	if err := yaml.Unmarshal(out, &back); err != nil || len(back.Spec.Resources[0].Names) != 20 {
		t.Errorf("names do not read back: %v, %v", back, err)
	}
}

// Awkward text stays what it is: a version that reads as a number, a
// content with a leading space or trailing white space.
func TestDeclarationYAMLKeepsValues(t *testing.T) {
	d := sampleDeclaration()
	odd := " leading\ntrailing  \n\ttab\nno newline at the end"
	d.Spec.Resources = []v1alpha1.DeclaredGroup{
		{Kind: "Package", Items: []v1alpha1.DeclaredItem{
			{Name: "perl", Spec: map[string]any{"version": "5.10"}, Order: []string{"version"}},
			{Name: "off", Spec: map[string]any{"version": "no"}, Order: []string{"version"}},
		}},
		{Kind: "File", Items: []v1alpha1.DeclaredItem{
			{Name: "/etc/odd", Spec: map[string]any{"content": odd}, Order: []string{"content"}},
		}},
	}
	out, err := declarationYAML(d)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Spec struct {
			Resources []struct {
				Items []struct {
					Name string
					Spec map[string]any
				}
			}
		}
	}
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("not YAML: %v\n%s", err, out)
	}
	rs := doc.Spec.Resources
	if rs[0].Items[0].Spec["version"] != "5.10" || rs[0].Items[1].Spec["version"] != "no" || rs[1].Items[0].Spec["content"] != odd {
		t.Errorf("values changed: %v\n%s", rs, out)
	}
}
