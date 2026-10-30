// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

// With --with-secrets, the content of a file Lemano does not show is
// written as a Vault value, never in plain text.
func TestCodifyWithSecretsVaults(t *testing.T) {
	root := codifyProject(t)
	h := codifyHost(root, "web1", "9090")
	const secret = "token = s3cr3t-codify"
	h.Objects.Items = append(h.Objects.Items, file("/etc/app/secret.conf", "0600", "none", false))
	h.Check.Objects = append(h.Check.Objects, CheckedObject{ID: "File//etc/app/secret.conf", State: StateForgotten})
	h.Contents["/etc/app/secret.conf"] = v1alpha1.FileContent{Reason: v1alpha1.ContentNotShownRestricted}
	h.Secrets = map[string]v1alpha1.FileContent{"/etc/app/secret.conf": {Data: []byte(secret + "\n")}}
	pw := []byte("correct horse")
	plan, err := Codify([]CodifyHost{h}, CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")},
		Only: []string{"/etc/app/secret.conf"}, Vault: func(b []byte) (string, error) { return VaultEncrypt(pw, b) }})
	if err != nil {
		t.Fatal(err)
	}
	defaults := string(plan.Files["roles/app/defaults/main.yml"].New)
	if !strings.Contains(defaults, "app_content_etc_app_secret_conf: !vault |") {
		t.Errorf("defaults:\n%s", defaults)
	}
	all := Patch(plan) + CodifyText(plan, []CodifyHost{h}, nil)
	for _, fe := range plan.Files {
		all += string(fe.New)
	}
	if strings.Contains(all, "s3cr3t") {
		t.Error("the secret is in plain text")
	}
}
