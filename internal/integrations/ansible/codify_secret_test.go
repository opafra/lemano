// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

// A forgotten file whose content Lemano does not show is added with its
// content as a variable left undefined: never in plain text, in the
// edits, the patch or the preview.
func TestCodifyNeverWritesASecret(t *testing.T) {
	root := codifyProject(t)
	h := codifyHost(root, "web1", "9090")
	const secret = "token = s3cr3t-codify"
	h.Objects.Items = append(h.Objects.Items, file("/etc/app/secret.conf", "0600", "none", false))
	h.Check.Objects = append(h.Check.Objects, CheckedObject{ID: "File//etc/app/secret.conf", State: StateForgotten})
	// What a store would never give under the content rules; the plan
	// must not use it even when it is there with a reason.
	h.Contents["/etc/app/secret.conf"] = v1alpha1.FileContent{Reason: v1alpha1.ContentNotShownRestricted}
	plan, err := Codify([]CodifyHost{h}, CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")},
		Only: []string{"/etc/app/secret.conf"}})
	if err != nil {
		t.Fatal(err)
	}
	tasks := string(plan.Files["roles/app/tasks/main.yml"].New)
	defaults := string(plan.Files["roles/app/defaults/main.yml"].New)
	if !strings.Contains(tasks, "content: '{{ app_content_etc_app_secret_conf }}'") ||
		!strings.Contains(defaults, "app_content_etc_app_secret_conf: \"{{ undef(hint=") && !strings.Contains(defaults, "app_content_etc_app_secret_conf: '{{ undef(hint=") {
		t.Errorf("tasks:\n%s\ndefaults:\n%s", tasks, defaults)
	}
	all := Patch(plan) + CodifyText(plan, []CodifyHost{h}, nil)
	if strings.Contains(all, secret) || strings.Contains(all, "s3cr3t") {
		t.Error("the secret is in the patch or the preview")
	}
	if !strings.Contains(defaults, "app_port: 8080  # the port\n") {
		t.Errorf("the defaults file was rewritten:\n%s", defaults)
	}
}
