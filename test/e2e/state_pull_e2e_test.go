// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/opafra/lemano/internal/kinds"
)

type declaredItemOutput struct {
	Name string         `json:"name"`
	Spec map[string]any `json:"spec"`
}

type declaredGroupOutput struct {
	Kind     string               `json:"kind"`
	Defaults map[string]any       `json:"defaults"`
	Names    []string             `json:"names"`
	Items    []declaredItemOutput `json:"items"`
}

type declarationOutput struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Resources []declaredGroupOutput `json:"resources"`
	} `json:"spec"`
}

// declaredResource is one resource of a group with the group's defaults
// written into it.
type declaredResource struct {
	Kind, Name string
	Spec       map[string]any
}

// expand writes each group's defaults into its names and items, as a
// reader of the document applies them: an item's value overrides the
// default, a null removes it, and an item that is absent takes none.
func (d declarationOutput) expand() []declaredResource {
	var out []declaredResource
	for _, g := range d.Spec.Resources {
		for _, n := range g.Names {
			out = append(out, declaredResource{g.Kind, n, maps.Clone(g.Defaults)})
		}
		for _, it := range g.Items {
			spec := map[string]any{}
			if it.Spec["ensure"] != "absent" {
				maps.Copy(spec, g.Defaults)
			}
			for k, v := range it.Spec {
				if v == nil {
					delete(spec, k)
					continue
				}
				spec[k] = v
			}
			out = append(out, declaredResource{g.Kind, it.Name, spec})
		}
	}
	return out
}

// TestStatePullDeclaration pulls the declaration of every lab host after
// its first discovery, as one document and into a folder, and checks that
// it is YAML that reads back as the JSON form, that it holds one group
// for each kind, that each resource's spec, once its group's defaults are
// written into it, is valid against its kind's schema, that the files of
// the folder are private and named by their resources, and that no keyed
// hash and no content of a file that may hold a secret is written. It
// changes nothing on the hosts.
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
		t.Logf("declaration, access and firewall (excerpt):\n%s", declExcerpt(doc))
		var fromYAML declarationOutput
		if err := yaml.Unmarshal([]byte(doc), &fromYAML); err != nil {
			t.Fatalf("the document is not YAML: %v", err)
		}
		asJSON := decode[declarationOutput](t, e.expect(0, "state", "pull", h.name, "-o", "json"))
		if asJSON.Kind != "Spec" || asJSON.Metadata.Name != h.name || len(asJSON.Spec.Resources) == 0 {
			t.Fatalf("JSON declaration = %+v", asJSON)
		}
		if len(fromYAML.Spec.Resources) != len(asJSON.Spec.Resources) || len(fromYAML.expand()) != len(asJSON.expand()) {
			t.Errorf("YAML has %d groups and %d resources, JSON %d and %d",
				len(fromYAML.Spec.Resources), len(fromYAML.expand()), len(asJSON.Spec.Resources), len(asJSON.expand()))
		}
		kindsSeen := map[string]bool{}
		for _, g := range asJSON.Spec.Resources {
			if kindsSeen[g.Kind] {
				t.Errorf("two groups of the kind %s", g.Kind)
			}
			kindsSeen[g.Kind] = true
			// A group's defaults come from its kind, never from its
			// resources.
			k, _ := set.Get(g.Kind)
			fixed := map[string]any{}
			if k != nil {
				for _, d := range k.GroupDefaults() {
					fixed[d.Field] = d.Value
				}
			}
			for field, v := range g.Defaults {
				if fixed[field] != v {
					t.Errorf("group %s: default %s = %v, which the kind does not fix", g.Kind, field, v)
				}
			}
		}
		for _, r := range asJSON.expand() {
			k, ok := set.Get(r.Kind)
			if !ok {
				t.Errorf("unknown kind %s", r.Kind)
				continue
			}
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
		for _, r := range inDir.expand() {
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
		for _, r := range append(asJSON.expand(), inDir.expand()...) {
			if r.Name != "/etc/shadow" && r.Name != "/etc/gshadow" {
				continue
			}
			if r.Spec["content"] != nil || r.Spec["source"] != nil {
				t.Errorf("%s has content in its declaration", r.Name)
			}
		}
		// A cron command is written only from a file every user can read: a
		// system crontab or a script of a periodic folder is written. A
		// sudoers file is declared by its content, its commands included,
		// and the system crontab by its location; the key of an authorized
		// key is written whole.
		cronCommands, crons, crontabs, sudoers, keys, keysWhole := 0, 0, 0, 0, 0, 0
		for _, r := range asJSON.expand() {
			switch r.Kind {
			case "SudoRule":
				sudoers++
				if r.Spec["users"] == nil && r.Spec["group"] == nil && r.Spec["rules"] == nil {
					t.Errorf("%s: no rule is declared: %v", r.Name, r.Spec)
				}
			case "Cron":
				crons++
				if r.Spec["command"] != nil {
					cronCommands++
				}
				if r.Spec["location"] == "crontab" {
					crontabs++
				}
			case "SshAuthorizedKey":
				keys++
				if k, _ := r.Spec["key"].(string); strings.HasPrefix(k, "ssh-") || strings.HasPrefix(k, "ecdsa-") {
					keysWhole++
				}
			case "FirewallRule":
				if r.Spec["policy"] != nil && (r.Spec["action"] != nil || r.Spec["port"] != nil) {
					t.Errorf("%s: a policy with the fields of a rule: %v", r.Name, r.Spec)
				}
			}
		}
		if crons > 0 && cronCommands == 0 {
			t.Errorf("none of the %d cron entries has its command written", crons)
		}
		if h.hasSudo() && sudoers == 0 {
			t.Error("no sudoers file is declared")
		}
		if keys > 0 && keysWhole != keys {
			t.Errorf("%d of the %d authorized keys are written whole", keysWhole, keys)
		}
		if h.name != "rocky-9" && h.hasSudo() && crontabs == 0 && hasSystemCrontab(t, h) {
			t.Errorf("no entry of /etc/crontab is declared, with its location")
		}
		for _, bad := range []string{"cannot place", "which a rule does not declare", "holds its fingerprint, not the key"} {
			if strings.Contains(all, bad) {
				t.Errorf("the declaration still says %q", bad)
			}
		}
		if b, err := json.Marshal(inDir); err != nil || len(b) == 0 {
			t.Errorf("the document of the folder does not encode: %v", err)
		}
	})
}
