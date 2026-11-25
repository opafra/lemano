// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

// A name or a value a YAML 1.1 reader takes for a boolean or a null is
// quoted, so it reads back as a string; an ordinary word, and a real
// boolean, are not.
func TestDeclarationYAMLQuotesBooleanLookingStrings(t *testing.T) {
	d := &v1alpha1.Declaration{
		TypeMeta: v1alpha1.TypeMeta{APIVersion: v1alpha1.APIVersion, Kind: v1alpha1.KindSpec},
		Metadata: v1alpha1.DeclarationMeta{Name: "web-07"},
		Spec: v1alpha1.DeclarationSpec{
			Targets: v1alpha1.DeclarationTargets{Names: []string{"web-07"}},
			Resources: []v1alpha1.DeclaredGroup{
				{Kind: "Package", Names: []string{"yes", "No", "ON", "off", "y", "n", "true", "False", "null", "~", "nginx"},
					Items: []v1alpha1.DeclaredItem{
						{Name: "Yes", Spec: map[string]any{"version": "no", "hold": true}, Order: []string{"version", "hold"}},
					}},
			},
		},
	}
	b, err := declarationYAML(d)
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	for _, want := range []string{`"yes"`, `"No"`, `"ON"`, `"off"`, `"y"`, `"n"`, `"true"`, `"False"`, `"null"`, `"~"`, `name: "Yes"`, `version: "no"`, "hold: true", "nginx"} {
		if !strings.Contains(out, want) {
			t.Errorf("the document lacks %s:\n%s", want, out)
		}
	}
	if strings.Contains(out, `"nginx"`) || strings.Contains(out, `"hold`) {
		t.Errorf("an ordinary word or a real boolean is quoted:\n%s", out)
	}
}
