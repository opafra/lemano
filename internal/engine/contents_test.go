// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
)

func TestContentsOfAGeneration(t *testing.T) {
	h := changedFile(t, target("web-07", nil), "/etc/hosts", "0644", []byte(hostsOld), []byte(hostsNew))
	zero := int64(0)
	got, err := h.eng.Contents(t.Context(), v1alpha1.ContentsRequest{Name: "web-07", Generation: &zero,
		Paths: []string{"/etc/hosts", "/etc/none"}, Content: v1alpha1.ContentSafe})
	if err != nil {
		t.Fatalf("Contents: %v", err)
	}
	want := map[string]v1alpha1.FileContent{
		"/etc/hosts": {Data: []byte(hostsOld)},
		"/etc/none":  {Reason: v1alpha1.ContentNotAFile},
	}
	if diff := cmp.Diff(want, got.Files); diff != "" {
		t.Errorf("generation 0 (-want +got):\n%s", diff)
	}
	latest, err := h.eng.Contents(t.Context(), v1alpha1.ContentsRequest{Name: "web-07", Paths: []string{"/etc/hosts"}, Content: v1alpha1.ContentSafe})
	if err != nil {
		t.Fatalf("Contents: %v", err)
	}
	if latest.Generation != 1 || string(latest.Files["/etc/hosts"].Data) != hostsNew {
		t.Errorf("latest = generation %d %q, want 1 %q", latest.Generation, latest.Files["/etc/hosts"].Data, hostsNew)
	}
	if _, err := h.eng.Contents(t.Context(), v1alpha1.ContentsRequest{Name: "web-07", Paths: []string{"/etc/hosts"}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("no content mode gave %v, want ErrInvalid", err)
	}
}

func TestContentsOfARestrictedFile(t *testing.T) {
	const secret = "db_password=hunter2\n"
	h := changedFile(t, target("web-07", nil), "/etc/app/secret.conf", "0600", []byte(secret), []byte(secret+"x=1\n"))
	safe, err := h.eng.Contents(t.Context(), v1alpha1.ContentsRequest{Name: "web-07", Paths: []string{"/etc/app/secret.conf"}, Content: v1alpha1.ContentSafe})
	if err != nil {
		t.Fatalf("Contents: %v", err)
	}
	if diff := cmp.Diff(v1alpha1.FileContent{Reason: v1alpha1.ContentNotShownRestricted}, safe.Files["/etc/app/secret.conf"]); diff != "" {
		t.Errorf("safe mode (-want +got):\n%s", diff)
	}
	all, err := h.eng.Contents(t.Context(), v1alpha1.ContentsRequest{Name: "web-07", Paths: []string{"/etc/app/secret.conf"}, Content: v1alpha1.ContentAll})
	if err != nil {
		t.Fatalf("Contents: %v", err)
	}
	if got := string(all.Files["/etc/app/secret.conf"].Data); got != secret+"x=1\n" {
		t.Errorf("all mode = %q", got)
	}
}

func TestContentsOfAFileOfSecrets(t *testing.T) {
	const rule = "deploy ALL=(ALL) NOPASSWD: ALL\n"
	h := changedFile(t, target("web-07", nil), "/etc/sudoers.d/deploy", "0644", []byte(rule), []byte(rule+"#\n"))
	safe, err := h.eng.Contents(t.Context(), v1alpha1.ContentsRequest{Name: "web-07", Paths: []string{"/etc/sudoers.d/deploy"}, Content: v1alpha1.ContentSafe})
	if err != nil {
		t.Fatalf("Contents: %v", err)
	}
	if got := safe.Files["/etc/sudoers.d/deploy"]; got.Reason != v1alpha1.ContentNotShownSensitive || got.Data != nil {
		t.Errorf("safe mode = %+v, want sensitive and no data", got)
	}
}

func TestContentsOfASigningKey(t *testing.T) {
	pub := []byte{0x99, 0x00, 0x02, 0xff, 0x00, 0xb4, 0x01, 'a'}
	secret := []byte{0x95, 0x00, 0x02, 0xff, 0x00}
	for _, c := range []struct {
		name, path string
		data       []byte
		given      bool
	}{
		{"public key in a keyring folder", "/etc/apt/keyrings/x.gpg", pub, true},
		{"public key under /usr/share/keyrings", "/usr/share/keyrings/x.gpg", pub, true},
		{"secret key in a keyring folder", "/etc/apt/keyrings/x.gpg", secret, false},
		{"public key elsewhere", "/etc/app/x.gpg", pub, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := changedFile(t, target("web-07", nil), c.path, "0644", c.data, append(append([]byte{}, c.data...), 0xb4, 0x01, 'b'))
			got, err := h.eng.Contents(t.Context(), v1alpha1.ContentsRequest{Name: "web-07", Paths: []string{c.path}, Content: v1alpha1.ContentSafe})
			if err != nil {
				t.Fatalf("Contents: %v", err)
			}
			fc := got.Files[c.path]
			if c.given && fc.Data == nil || !c.given && (fc.Data != nil || fc.Reason != v1alpha1.ContentNotShownBinary) {
				t.Errorf("content = %+v, given = %v", fc, c.given)
			}
		})
	}
}
