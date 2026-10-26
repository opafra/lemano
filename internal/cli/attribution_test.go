// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
)

func TestPrintAttribution(t *testing.T) {
	at := time.Date(2026, 10, 26, 12, 5, 0, 0, time.UTC)
	uid := int64(0)
	var b bytes.Buffer
	printAttribution(&b, []v1alpha1.Attribution{
		{ID: "File//etc/app.conf", DetectedBy: "pass-2", Confidence: v1alpha1.ConfidenceEvidence, Evidence: []v1alpha1.Evidence{
			{Source: "sshd", At: at.Add(-time.Minute), User: "alice", From: "172.18.0.1", Method: "publickey", Key: "SHA256:abc"},
			{Source: "sudo", At: at, User: "alice", RunAs: "root", Program: "/usr/bin/sed", Command: "hmac-sha256:3f1a"},
		}},
		{ID: "Package/cronie", DetectedBy: "pass-2", Confidence: v1alpha1.ConfidencePackage, Evidence: []v1alpha1.Evidence{
			{Source: "dnf", At: at, UID: &uid, Action: "install", Package: "cronie", Sensitive: []string{"command"}},
		}},
		{ID: "File//etc/hosts", DetectedBy: "pass-2", Confidence: v1alpha1.ConfidenceUnknown},
	})
	want := `
Attribution:
  File//etc/app.conf: evidence (pass-2)
    2026-10-26T12:04:00Z  sshd  alice logged in from 172.18.0.1 (publickey SHA256:abc)
    2026-10-26T12:05:00Z  sudo  alice as root ran /usr/bin/sed (command (sensitive value))
  Package/cronie: package (pass-2)
    2026-10-26T12:05:00Z  dnf  install cronie by uid 0 (command (sensitive value))
  File//etc/hosts: unknown (pass-2)
`
	if diff := cmp.Diff(want, b.String()); diff != "" {
		t.Errorf("(-want +got):\n%s", diff)
	}
	b.Reset()
	printAttribution(&b, nil)
	if b.Len() != 0 {
		t.Errorf("no attribution printed %q", b.String())
	}
}
