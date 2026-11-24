// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"encoding/json"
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
			Resources: []v1alpha1.DeclaredResource{
				{Kind: "Package", Name: "nginx", Spec: map[string]any{"version": "1.22.1-9", "hold": true}, Order: []string{"version", "hold"}},
				{Kind: "Package", Name: "tzdata", Spec: map[string]any{"version": "2024a"}, Order: []string{"version"},
					Comments: []string{"changed in generation 5 by alice (sudo)"}},
				{Kind: "File", Name: "/etc/nginx/nginx.conf",
					Spec:  map[string]any{"type": "file", "content": "user www-data;\nworker_processes 2;\n", "owner": "root", "group": "root", "mode": "0644"},
					Order: []string{"type", "content", "owner", "group", "mode"}},
				{Kind: "File", Name: "/etc/app/long-name-for-a-configuration-file.conf",
					Spec:  map[string]any{"owner": "application-owner", "group": "application-group", "mode": "0640", "source": "files/etc/app/long-name-for-a-configuration-file.conf"},
					Order: []string{"owner", "group", "mode", "source"}},
				{Kind: "Cron", Name: "alice/aaaa", Spec: map[string]any{"user": "alice"}, Order: []string{"user"},
					Comments: []string{"command left out: it is sensitive"}},
				{Kind: "ContainerMount", Name: "web/etc", Spec: map[string]any{}},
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
		"    - kind: Package\n      name: nginx\n      spec: {version: 1.22.1-9, hold: true}\n",
		"    # changed in generation 5 by alice (sudo)\n    - kind: Package\n",
		"        content: |\n          user www-data;\n          worker_processes 2;\n",
		"    - kind: ContainerMount\n      name: web/etc\n      spec: {}\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("document lacks %q", want)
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

// A spec that does not fit the line is written in blocks.
func TestDeclarationYAMLBlockWhenLong(t *testing.T) {
	out, err := declarationYAML(sampleDeclaration())
	if err != nil {
		t.Fatal(err)
	}
	want := "      spec:\n        owner: application-owner\n        group: application-group\n"
	if !strings.Contains(string(out), want) {
		t.Errorf("a long spec is not in block style:\n%s", out)
	}
	for _, l := range strings.Split(string(out), "\n") {
		if strings.Contains(l, "spec: {") && len(l) > lineWidth {
			t.Errorf("a one-line spec of %d columns: %s", len(l), l)
		}
	}
}

// Awkward text stays what it is: a version that reads as a number, a
// content with a leading space or trailing white space.
func TestDeclarationYAMLKeepsValues(t *testing.T) {
	d := sampleDeclaration()
	odd := " leading\ntrailing  \n\ttab\nno newline at the end"
	d.Spec.Resources = []v1alpha1.DeclaredResource{
		{Kind: "Package", Name: "perl", Spec: map[string]any{"version": "5.10"}, Order: []string{"version"}},
		{Kind: "Package", Name: "off", Spec: map[string]any{"version": "no"}, Order: []string{"version"}},
		{Kind: "File", Name: "/etc/odd", Spec: map[string]any{"content": odd}, Order: []string{"content"}},
	}
	out, err := declarationYAML(d)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Spec struct {
			Resources []struct {
				Spec map[string]any
			}
		}
	}
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("not YAML: %v\n%s", err, out)
	}
	rs := doc.Spec.Resources
	if rs[0].Spec["version"] != "5.10" || rs[1].Spec["version"] != "no" || rs[2].Spec["content"] != odd {
		t.Errorf("values changed: %v\n%s", rs, out)
	}
}
