// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/opafra/lemano/api/v1alpha1"
)

// The rules and aliases of a sudoers file are objects in lists: their keys
// are written in the order a reader looks at them, and their short lists
// on one line; a list that is long, or that is not inside such an object,
// stays in block style.
func TestDeclarationYAMLListsOfObjects(t *testing.T) {
	long := make([]any, 0, 8)
	for _, c := range []string{"/usr/bin/systemctl restart nginx", "/usr/bin/systemctl reload nginx", "/usr/bin/journalctl -u nginx"} {
		long = append(long, c)
	}
	d := &v1alpha1.Declaration{
		TypeMeta: v1alpha1.TypeMeta{APIVersion: v1alpha1.APIVersion, Kind: v1alpha1.KindSpec},
		Spec: v1alpha1.DeclarationSpec{Resources: []v1alpha1.DeclaredGroup{{Kind: "SudoRule", Items: []v1alpha1.DeclaredItem{{
			Name: "/etc/sudoers.d/ops",
			Spec: map[string]any{
				"defaults": []any{"Defaults env_reset"},
				"rules": []any{
					map[string]any{"commands": []any{"ALL"}, "tags": []any{"NOPASSWD"}, "runAs": "ALL:ALL", "hosts": []any{"web1"}, "users": []any{"%deploy"}},
					map[string]any{"commands": long, "users": []any{"alice"}},
				},
			},
			Order: []string{"defaults", "rules"},
		}}}}},
	}
	out, err := declarationYAML(d)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	for _, want := range []string{
		"            defaults:\n              - Defaults env_reset\n",
		"              - users: ['%deploy']\n                hosts: [web1]\n                runAs: ALL:ALL\n                tags: [NOPASSWD]\n                commands: [ALL]\n",
		"              - users: [alice]\n                commands:\n                  - /usr/bin/systemctl restart nginx\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("document lacks %q:\n%s", want, text)
		}
	}
	var back map[string]any
	if err := yaml.Unmarshal(out, &back); err != nil {
		t.Fatalf("not YAML: %v", err)
	}
}
