// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/files"
)

// madeUpSecret is built at run time, so no file of the repository holds a
// string that looks like a live secret.
var madeUpSecret = "mk" + strings.Repeat("Qz4", 7)

// A world-readable file whose name or content looks like it holds secrets
// is exported as a variable, or encrypted with --with-secrets: never in
// plain text.
func TestExportHidesWorldReadableSecrets(t *testing.T) {
	envC := "DB_HOST=db\nDB_PASSWORD=" + madeUpSecret + "\n"
	iniC := "[db]\npassword = " + madeUpSecret + "\n"
	for _, vault := range []bool{false, true} {
		h := fixtureHost("web1")
		h.Objects.Items = append(h.Objects.Items, file("/etc/app/.env", "0644", "none", false), file("/etc/app/app.ini", "0644", "none", false))
		opts := ExportOptions{All: true}
		if vault {
			// What the store gives when every content is asked for: the
			// data, with the rule that found a secret.
			h.Contents["/etc/app/.env"] = v1alpha1.FileContent{Data: []byte(envC), SecretRule: files.RuleEnvFile}
			h.Contents["/etc/app/app.ini"] = v1alpha1.FileContent{Data: []byte(iniC), SecretRule: files.RuleCredential}
			opts.Vault = func(b []byte) (string, error) { return VaultEncrypt([]byte("pw"), b) }
		} else {
			h.Contents["/etc/app/.env"] = v1alpha1.FileContent{Reason: v1alpha1.ContentNotShownSecret, SecretRule: files.RuleEnvFile}
			h.Contents["/etc/app/app.ini"] = v1alpha1.FileContent{Reason: v1alpha1.ContentNotShownSecret, SecretRule: files.RuleCredential}
		}
		p := mustExport(t, opts, h)
		for name, b := range p.Files {
			if bytes.Contains(b, []byte(madeUpSecret)) || bytes.Contains(b, []byte("DB_HOST")) {
				t.Errorf("vault %v: %s holds the content in plain text", vault, name)
			}
		}
		readme := string(p.Files["README.md"])
		for _, v := range []string{"files_content_etc_app_env", "files_content_etc_app_app_ini"} {
			if !strings.Contains(readme, "`"+v+"`") {
				t.Errorf("vault %v: README lacks %s:\n%s", vault, v, readme)
			}
		}
		hv := string(p.Files["host_vars/web1.yml"])
		if vault != strings.Contains(hv, "files_content_etc_app_env: !vault |") {
			t.Errorf("vault %v: host_vars:\n%s", vault, hv)
		}
	}
}

// A name that looks like it holds secrets is enough, whatever content a
// caller hands in.
func TestExportSecretByNameAlone(t *testing.T) {
	h := fixtureHost("web1")
	h.Objects.Items = append(h.Objects.Items, file("/etc/app/.env", "0644", "none", false))
	h.Contents["/etc/app/.env"] = v1alpha1.FileContent{Data: []byte("A=" + madeUpSecret + "\n")}
	p := mustExport(t, ExportOptions{All: true}, h)
	for name, b := range p.Files {
		if bytes.Contains(b, []byte(madeUpSecret)) {
			t.Errorf("%s holds the content in plain text", name)
		}
	}
}

func TestCodifyHidesWorldReadableSecrets(t *testing.T) {
	root := codifyProject(t)
	h := codifyHost(root, "web1", "9090")
	h.Objects.Items = append(h.Objects.Items, file("/etc/app/.env", "0644", "none", false))
	h.Check.Objects = append(h.Check.Objects, CheckedObject{ID: "File//etc/app/.env", State: StateForgotten})
	h.Contents["/etc/app/.env"] = v1alpha1.FileContent{Reason: v1alpha1.ContentNotShownSecret, SecretRule: files.RuleEnvFile}
	plan, err := Codify([]CodifyHost{h}, CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")},
		Only: []string{"/etc/app/.env"}})
	if err != nil {
		t.Fatal(err)
	}
	defaults := string(plan.Files["roles/app/defaults/main.yml"].New)
	if !strings.Contains(defaults, "app_content_etc_app_env: ") || !strings.Contains(defaults, "undef(hint=") {
		t.Errorf("defaults:\n%s", defaults)
	}
	if all := Patch(plan) + CodifyText(plan, []CodifyHost{h}, nil); strings.Contains(all, madeUpSecret) {
		t.Error("the secret is in the patch or the preview")
	}
}

func TestNotShownWhyNamesTheRule(t *testing.T) {
	got := notShownWhy(v1alpha1.FileContent{Reason: v1alpha1.ContentNotShownSecret, SecretRule: files.RulePrivateKey})
	if got != "it looks like it holds secrets: private key" {
		t.Errorf("notShownWhy = %q", got)
	}
}
