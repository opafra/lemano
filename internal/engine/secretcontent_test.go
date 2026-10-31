// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/files"
)

// madeUp is a made-up secret, built at run time.
var madeUp = "zq" + strings.Repeat("Xy7", 6)

func TestContentOfAWorldReadableEnvFile(t *testing.T) {
	oldC := "APP_PORT=8080\nDB_HOST=db\n"
	newC := oldC + "LOG_LEVEL=" + madeUp + "\n"
	h := changedFile(t, target("web-07", nil), "/srv/app/.env", "0644", []byte(oldC), []byte(newC))
	d := h.diffContent(t, v1alpha1.ContentSafe)
	got := d.Objects.Content["File//srv/app/.env"]
	want := v1alpha1.ContentChange{Reason: v1alpha1.ContentNotShownSecret, SecretRule: files.RuleEnvFile}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("safe mode (-want +got):\n%s", diff)
	}
	if b, err := json.Marshal(d); err != nil || bytes.Contains(b, []byte(madeUp)) || bytes.Contains(b, []byte("DB_HOST")) {
		t.Errorf("the result holds the content: %s (%v)", b, err)
	}
	c, err := h.eng.Contents(t.Context(), v1alpha1.ContentsRequest{Name: "web-07", Paths: []string{"/srv/app/.env"}, Content: v1alpha1.ContentSafe})
	if err != nil {
		t.Fatalf("Contents: %v", err)
	}
	if diff := cmp.Diff(v1alpha1.FileContent{Reason: v1alpha1.ContentNotShownSecret, SecretRule: files.RuleEnvFile}, c.Files["/srv/app/.env"]); diff != "" {
		t.Errorf("Contents safe (-want +got):\n%s", diff)
	}
	all, err := h.eng.Contents(t.Context(), v1alpha1.ContentsRequest{Name: "web-07", Paths: []string{"/srv/app/.env"}, Content: v1alpha1.ContentAll})
	if err != nil {
		t.Fatalf("Contents: %v", err)
	}
	if fc := all.Files["/srv/app/.env"]; string(fc.Data) != newC || fc.SecretRule != files.RuleEnvFile {
		t.Errorf("Contents all = %q rule %q, want the content and the rule", fc.Data, fc.SecretRule)
	}
}

func TestContentThatLooksLikeASecret(t *testing.T) {
	oldC := "[db]\nhost = db\n"
	newC := oldC + "password = " + madeUp + "\n"
	h := changedFile(t, target("web-07", nil), "/etc/app/app.ini", "0644", []byte(oldC), []byte(newC))
	d := h.diffContent(t, v1alpha1.ContentSafe)
	got := d.Objects.Content["File//etc/app/app.ini"]
	if diff := cmp.Diff(v1alpha1.ContentChange{Reason: v1alpha1.ContentNotShownSecret, SecretRule: files.RuleCredential}, got); diff != "" {
		t.Errorf("safe mode (-want +got):\n%s", diff)
	}
	if b, _ := json.Marshal(d); bytes.Contains(b, []byte(madeUp)) {
		t.Errorf("the result holds the secret: %s", b)
	}
	if all := h.diffContent(t, v1alpha1.ContentAll).Objects.Content["File//etc/app/app.ini"]; !strings.Contains(all.Unified, madeUp) {
		t.Errorf("all mode: %+v, want the lines that changed", all)
	}
	// A secret removed is as secret as one added.
	h2 := changedFile(t, target("web-07", nil), "/etc/app/app.ini", "0644", []byte(newC), []byte(oldC))
	if got := h2.diffContent(t, v1alpha1.ContentSafe).Objects.Content["File//etc/app/app.ini"]; got.Reason != v1alpha1.ContentNotShownSecret {
		t.Errorf("secret removed: %+v, want hidden", got)
	}
	c, err := h.eng.Contents(t.Context(), v1alpha1.ContentsRequest{Name: "web-07", Paths: []string{"/etc/app/app.ini"}, Content: v1alpha1.ContentSafe})
	if err != nil {
		t.Fatalf("Contents: %v", err)
	}
	if fc := c.Files["/etc/app/app.ini"]; fc.Data != nil || fc.SecretRule != files.RuleCredential {
		t.Errorf("Contents safe = %+v, want no data and the rule", fc)
	}
}

func TestContentThatLooksLikeNoSecret(t *testing.T) {
	h := changedFile(t, target("web-07", nil), "/etc/app/app.ini", "0644", []byte("a = 1\n"), []byte("a = 2\npassword_file = /run/app/pw\n"))
	got := h.diffContent(t, v1alpha1.ContentSafe).Objects.Content["File//etc/app/app.ini"]
	if got.Reason != "" || !strings.Contains(got.Unified, "+a = 2") {
		t.Errorf("safe mode: %+v, want the lines that changed", got)
	}
}
