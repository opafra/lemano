// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/opafra/lemano/internal/kinds"
)

type declarationOutput struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Resources []struct {
			Kind string         `json:"kind"`
			Name string         `json:"name"`
			Spec map[string]any `json:"spec"`
		} `json:"resources"`
	} `json:"spec"`
}

// TestStatePullDeclaration pulls the declaration of every lab host after
// its first discovery, as one document and into a folder, and checks that
// it is YAML that reads back as the JSON form, that each resource's spec
// is valid against its kind's schema, that the files of the folder are
// private and named by their resources, and that no keyed hash and no
// content of a file that may hold a secret is written. It changes nothing
// on the hosts.
func TestStatePullDeclaration(t *testing.T) {
	t.Parallel()
	set, err := kinds.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	forEachHost(t, func(t *testing.T, h labHost) {
		e := firstPass(t, h).env(t)

		doc := e.expect(0, "state", "pull", h.name).Stdout
		if !strings.Contains(doc, "kind: Spec\n") || !strings.HasPrefix(doc, "# Declaration of the ") || strings.Contains(doc, "formatVersion") {
			t.Fatalf("the document is not a declaration with its head:\n%.600s", doc)
		}
		var fromYAML declarationOutput
		if err := yaml.Unmarshal([]byte(doc), &fromYAML); err != nil {
			t.Fatalf("the document is not YAML: %v", err)
		}
		asJSON := decode[declarationOutput](t, e.expect(0, "state", "pull", h.name, "-o", "json"))
		if asJSON.Kind != "Spec" || asJSON.Metadata.Name != h.name || len(asJSON.Spec.Resources) == 0 {
			t.Fatalf("JSON declaration = %+v", asJSON)
		}
		if len(fromYAML.Spec.Resources) != len(asJSON.Spec.Resources) {
			t.Errorf("YAML has %d resources, JSON %d", len(fromYAML.Spec.Resources), len(asJSON.Spec.Resources))
		}
		kindsSeen := map[string]bool{}
		for _, r := range asJSON.Spec.Resources {
			k, ok := set.Get(r.Kind)
			if !ok {
				t.Errorf("unknown kind %s", r.Kind)
				continue
			}
			kindsSeen[r.Kind] = true
			if err := k.ValidateSpec(r.Spec); err != nil {
				t.Errorf("%s %s: %v", r.Kind, r.Name, err)
			}
			if _, observed := r.Spec["sha256Mac"]; observed {
				t.Errorf("%s %s: an observed field is part of its spec", r.Kind, r.Name)
			}
		}
		if len(kindsSeen) < 3 {
			t.Errorf("the declaration holds only the kinds %v", kindsSeen)
		}

		// Into a folder: content is beside the document, never inside it.
		dir := filepath.Join(t.TempDir(), "decl")
		e.expect(0, "state", "pull", h.name, "--out-dir", dir)
		written, err := os.ReadFile(filepath.Join(dir, h.name+".yaml")) //nolint:gosec // G304: a file of this test's own folder
		if err != nil {
			t.Fatal(err)
		}
		var inDir declarationOutput
		if err := yaml.Unmarshal(written, &inDir); err != nil {
			t.Fatalf("the document of the folder is not YAML: %v", err)
		}
		for _, r := range inDir.Spec.Resources {
			if _, inline := r.Spec["content"]; inline {
				t.Errorf("%s %s: content inside the document of a folder", r.Kind, r.Name)
			}
			if src, ok := r.Spec["source"].(string); ok {
				fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(src)))
				if err != nil || fi.Mode().Perm() != 0o600 {
					t.Errorf("%s %s: source %s: %v, %v; want a private file", r.Kind, r.Name, src, fi, err)
				}
			}
		}
		if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
			t.Errorf("folder: %v, %v; want mode 0700", fi, err)
		}

		// Nothing a store keeps sealed, and no file that may hold a
		// secret, is written.
		all := doc + string(written)
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				b, _ := os.ReadFile(p) //nolint:gosec // G304: a file of this test's own folder
				all += string(b)
			}
			return nil
		})
		for _, bad := range []string{"hmac-sha256:", "(sensitive value)", "-----BEGIN"} {
			if strings.Contains(all, bad) {
				t.Errorf("the declaration holds %q", bad)
			}
		}
		for _, r := range append(asJSON.Spec.Resources, inDir.Spec.Resources...) {
			if r.Name != "/etc/shadow" && r.Name != "/etc/gshadow" {
				continue
			}
			if r.Spec["content"] != nil || r.Spec["source"] != nil {
				t.Errorf("%s has content in its declaration", r.Name)
			}
		}
		if b, err := json.Marshal(inDir); err != nil || len(b) == 0 {
			t.Errorf("the document of the folder does not encode: %v", err)
		}
	})
}
