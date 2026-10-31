// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

// maxLine is the longest line the linters of Ansible projects allow.
const maxLine = 160

// A secret file with a very long path gives a variable and a hint that
// stay within the line length a linter allows.
func TestExportLinesWithALongPath(t *testing.T) {
	long := "/etc/" + strings.Repeat("deeply-nested-folder/", 8) + "settings-of-the-application.conf"
	if len(long) <= maxLine {
		t.Fatalf("the path is %d characters, want more than %d", len(long), maxLine)
	}
	h := fixtureHost("web1")
	h.Objects.Items = append(h.Objects.Items, file(long, "0600", "none", false))
	h.Contents[long] = v1alpha1.FileContent{Reason: v1alpha1.ContentNotShownRestricted}
	p := mustExport(t, ExportOptions{Only: map[string]bool{"File/" + long: true}}, h)
	seen := false
	for name, b := range p.Files {
		if !strings.HasSuffix(name, ".yml") {
			continue
		}
		for i, line := range strings.Split(string(b), "\n") {
			seen = seen || strings.Contains(line, "undef(hint=")
			if len(line) > maxLine && !strings.Contains(line, long) {
				t.Errorf("%s:%d: %d characters: %s", name, i+1, len(line), line)
			}
		}
	}
	if !seen {
		t.Error("no variable left undefined for the secret file")
	}
	if !strings.Contains(string(p.Files["README.md"]), long) {
		t.Error("the README does not give the file's whole path")
	}
}
