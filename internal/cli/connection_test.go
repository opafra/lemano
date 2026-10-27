// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

func TestPrintConnection(t *testing.T) {
	var b strings.Builder
	printConnection(&b, v1alpha1.Target{Status: &v1alpha1.TargetStatus{Connection: &v1alpha1.Connection{
		SSHConfig: "read", Host: "10.0.0.9", Port: 2222, User: "ops",
		Jumps: []string{"lemano@10.0.0.5:22"}, IdentityFiles: []string{"/home/me/.ssh/id_work"}, IdentitiesOnly: true,
		Sources: map[string]string{"host": "sshConfig", "port": "sshConfig", "user": "target", "proxyJump": "sshConfig"},
		Notes:   []string{"IdentityFile ignored: environment variable X is not set"},
	}}})
	want := `connection: user ops (target file), host 10.0.0.9 (ssh config), port 2222 (ssh config)
  through jump hosts: lemano@10.0.0.5:22 (ssh config)
  identity files: /home/me/.ssh/id_work (ssh config, only these)
  ssh config: read
  ignored: IdentityFile ignored: environment variable X is not set
`
	if b.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", b.String(), want)
	}

	b.Reset()
	printConnection(&b, v1alpha1.Target{Status: &v1alpha1.TargetStatus{Connection: &v1alpha1.Connection{
		SSHConfig: "off", SSHConfigReason: "spec.connector.sshConfig is false", Host: "h", Port: 22, User: "lemano",
		ProxyCommand: true, Sources: map[string]string{"host": "target", "port": "default", "user": "default", "proxyCommand": "target"},
	}}})
	for _, w := range []string{"user lemano (default)", "through a proxy command (target file)", "ssh config: off: spec.connector.sshConfig is false"} {
		if !strings.Contains(b.String(), w) {
			t.Errorf("output lacks %q:\n%s", w, b.String())
		}
	}
}

func TestSSHConfigNoteOnce(t *testing.T) {
	unavailable := &v1alpha1.Connection{SSHConfig: "unavailable", SSHConfigReason: "the ssh client was not found on PATH"}
	off := &v1alpha1.Connection{SSHConfig: "off", SSHConfigReason: "turned off"}
	var b strings.Builder
	printSSHConfigNotes(&b, []v1alpha1.DiscoverResult{{Connection: unavailable}, {Connection: unavailable}, {Connection: off}, {}})
	if got := strings.Count(b.String(), "note:"); got != 1 || !strings.Contains(b.String(), "not found on PATH") {
		t.Errorf("notes:\n%s\nwant one, naming the reason", b.String())
	}
}

func TestHintNamesJumpHost(t *testing.T) {
	e := &v1alpha1.Error{Reason: v1alpha1.ReasonHostKeyChanged, Target: "web", JumpHost: "10.0.0.5:22",
		HostKey: &v1alpha1.HostKey{Fingerprint: "SHA256:abc"}}
	if got := hint(e); !strings.Contains(got, "lemano target rekey web --jump 10.0.0.5:22 --fingerprint SHA256:abc") {
		t.Errorf("hint = %q", got)
	}
	e = &v1alpha1.Error{Reason: v1alpha1.ReasonHostKeyUnknown, JumpHost: "10.0.0.5:22"}
	if got := hint(e); !strings.Contains(got, "jump host 10.0.0.5:22") || !strings.Contains(got, "--accept-new-host-key") {
		t.Errorf("hint = %q", got)
	}
}
