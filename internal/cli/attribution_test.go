// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
)

func TestPrintAttribution(t *testing.T) {
	at := time.Date(2026, 10, 26, 12, 5, 0, 0, time.UTC)
	uid := int64(0)
	list := []v1alpha1.Attribution{
		{ID: "File//etc/app.conf", DetectedBy: "pass-2", Confidence: v1alpha1.ConfidenceEvidence, Evidence: []v1alpha1.Evidence{
			{Source: "sshd", At: at.Add(-time.Minute), User: "alice", From: "172.18.0.1", Method: "publickey", Key: "SHA256:abc"},
			{Source: "sudo", At: at, User: "alice", RunAs: "root", Program: "/usr/bin/sed", CommandLine: "/usr/bin/sed -i s/off/on/ /etc/app.conf"},
		}},
		{ID: "File//etc/other.conf", DetectedBy: "pass-2", Confidence: v1alpha1.ConfidenceEvidence, Evidence: []v1alpha1.Evidence{
			{Source: "sudo", At: at, User: "bob", RunAs: "app", Program: "/usr/bin/tee", Sensitive: []string{"command"}},
		}},
		{ID: "FirewallRule/in/tcp/8080/", DetectedBy: "pass-2", Confidence: v1alpha1.ConfidenceEvidence, Evidence: []v1alpha1.Evidence{
			{Source: "sudo", At: at, User: "alice", RunAs: "app", Program: "/usr/sbin/ufw", CommandLine: "/usr/sbin/ufw allow 8080/tcp"},
		}},
		{ID: "Package/cronie", DetectedBy: "pass-2", Confidence: v1alpha1.ConfidencePackage, Evidence: []v1alpha1.Evidence{
			{Source: "dnf", At: at, UID: &uid, User: "alice", Action: "install", Package: "cronie", Sensitive: []string{"command"}},
		}},
		{ID: "File//etc/hosts", DetectedBy: "pass-2", Confidence: v1alpha1.ConfidenceUnknown},
		{ID: "Service/web.service", DetectedBy: "pass-2", Confidence: v1alpha1.ConfidenceRun, Run: &v1alpha1.RunAttribution{
			Tool: "ansible", ID: "r1", Title: "site.yml", Notes: []string{"restart web"},
		}},
	}
	d := v1alpha1.ObjectDiff{
		Added:   []string{"Package/cronie", "FirewallRule/in/tcp/8080/"},
		Changed: []string{"File//etc/app.conf", "File//etc/other.conf", "File//etc/hosts", "Service/web.service"},
	}
	var b bytes.Buffer
	printAttribution(&b, list, d)
	want := `
Attribution:
  File /etc/app.conf: changed by alice (sudo) at 12:05:00
    alice logged in from 172.18.0.1 (publickey SHA256:abc)
    sudo /usr/bin/sed -i s/off/on/ /etc/app.conf
  File /etc/other.conf: changed by bob (sudo) at 12:05:00
  FirewallRule in/tcp/8080/: added by alice (sudo) at 12:05:00
    sudo -u app /usr/sbin/ufw allow 8080/tcp
  Package cronie: installed by alice (dnf) at 12:05:00
  File /etc/hosts: no record of who changed it
  Service web.service: changed by ansible run site.yml
    task "restart web"
`
	if diff := cmp.Diff(want, b.String()); diff != "" {
		t.Errorf("(-want +got):\n%s", diff)
	}
	for _, word := range []string{"evidence", "pass-2", "sensitive value", "hmac-sha256"} {
		if strings.Contains(b.String(), word) {
			t.Errorf("the text holds %q:\n%s", word, b.String())
		}
	}
	b.Reset()
	printAttribution(&b, nil, d)
	if b.Len() != 0 {
		t.Errorf("no attribution printed %q", b.String())
	}
}

// A line says the date when the changes are not all of one day, and the
// text of a command cannot move the cursor.
func TestPrintAttributionDatesAndControls(t *testing.T) {
	at := time.Date(2026, 10, 26, 23, 59, 0, 0, time.UTC)
	list := []v1alpha1.Attribution{
		{ID: "File//a", Confidence: v1alpha1.ConfidenceEvidence, Evidence: []v1alpha1.Evidence{
			{Source: "sudo", At: at, User: "alice", CommandLine: "/bin/echo \x1b[2J"},
		}},
		{ID: "File//b", Confidence: v1alpha1.ConfidenceEvidence, Evidence: []v1alpha1.Evidence{
			{Source: "sudo", At: at.Add(2 * time.Minute), User: "alice"},
		}},
	}
	var b bytes.Buffer
	printAttribution(&b, list, v1alpha1.ObjectDiff{Changed: []string{"File//a", "File//b"}})
	want := `
Attribution:
  File /a: changed by alice (sudo) at 2026-10-26 23:59:00
    sudo /bin/echo \x1b[2J
  File /b: changed by alice (sudo) at 2026-10-27 00:01:00
`
	if diff := cmp.Diff(want, b.String()); diff != "" {
		t.Errorf("(-want +got):\n%s", diff)
	}
}
