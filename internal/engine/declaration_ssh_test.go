// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/testutil"
)

const (
	sshBlob  = "AAAAC3NzaC1lZDI1NTE5AAAAIE2Ufxi4PwYrkTaMMs9TfqYl8nYcTKKVXbTADAK8Fzr+"
	sshOther = "AAAAC3NzaC1lZDI1NTE5AAAAIL3b/i/0KA3tnfAROFsA9bgjirwnT3naUWbXe2ofFMt9"
)

func sshKeyIn(fp string, fields ...[2]string) testutil.Object {
	base := [][2]string{{"type", "ssh-ed25519"}, {"bits", "256"}, {"file", "/home/alice/.ssh/authorized_keys"}}
	return testutil.Object{Kind: "SshAuthorizedKey", ID: "alice/SHA256:" + fp, Fields: append(base, fields...)}
}

func declaredSSHKeys(t *testing.T, objects ...testutil.Object) *v1alpha1.Declaration {
	t.Helper()
	h := newBuiltinHarness(t)
	h.host("web-07", inventory(objects...))
	h.discoverFull(t, target("web-07", nil))
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// A key is declared whole: its type and text, its comment and its options
// in order, with the text of a forced command and of an environment
// setting written back where they stood.
func TestDeclarationWritesTheKeyAndItsOptions(t *testing.T) {
	d := declaredSSHKeys(t, sshKeyIn("full",
		[2]string{"key", sshBlob}, [2]string{"comment", "alice@laptop"},
		[2]string{"options.0", `from="10.0.0.0/8"`}, [2]string{"options.1", "command"},
		[2]string{"options.2", `environment="LANG"`}, [2]string{"options.3", "no-pty"},
		[2]string{"command", `/usr/bin/rsync --server "a b"`}, [2]string{"environment.0", "LANG=C"}))
	got := resourceOf(t, d, "SshAuthorizedKey", "alice/SHA256:full")
	want := map[string]any{
		"user": "alice", "key": "ssh-ed25519 " + sshBlob, "comment": "alice@laptop",
		"options": []any{`from="10.0.0.0/8"`, `command="/usr/bin/rsync --server \"a b\""`, `environment="LANG=C"`, "no-pty"},
	}
	if diff := cmp.Diff(want, got.Spec); diff != "" {
		t.Errorf("spec (-want +got):\n%s", diff)
	}
	if len(got.Comments) != 0 {
		t.Errorf("comments = %v", got.Comments)
	}
}

// An option that looks like it holds a secret is left out with its reason,
// and the rest of the key is written.
func TestDeclarationLeavesOutSecretOptions(t *testing.T) {
	d := declaredSSHKeys(t, sshKeyIn("secret",
		[2]string{"key", sshOther}, [2]string{"options.0", "command"}, [2]string{"options.1", `environment="DB_PASSWORD"`},
		[2]string{"options.2", "restrict"}, [2]string{"options.3", `environment="TZ"`},
		[2]string{"command", "/usr/local/bin/sync --password=hunter2value"},
		[2]string{"environment.0", "DB_PASSWORD=hunter2value"}, [2]string{"environment.1", "TZ=UTC"}))
	got := resourceOf(t, d, "SshAuthorizedKey", "alice/SHA256:secret")
	if diff := cmp.Diff([]any{"restrict", `environment="TZ=UTC"`}, got.Spec["options"]); diff != "" {
		t.Errorf("options (-want +got):\n%s", diff)
	}
	notes := strings.Join(got.Comments, "\n")
	for _, want := range []string{"option command left out: its text was not kept (too long, looks like a secret, or read before texts were kept)", "option environment left out: its text was not kept (too long, looks like a secret, or read before texts were kept)"} {
		if !strings.Contains(notes, want) {
			t.Errorf("comments lack %q:\n%s", want, notes)
		}
	}
	if all := notes + strings.Join(d.Head, "\n"); strings.Contains(all, "hunter2") {
		t.Errorf("the declaration names the secret: %s", all)
	}
}

// A record read before the key was recorded says so, and still declares
// the account and the options it has.
func TestDeclarationKeyNotRecorded(t *testing.T) {
	d := declaredSSHKeys(t, sshKeyIn("old", [2]string{"options.0", "no-pty"}))
	got := resourceOf(t, d, "SshAuthorizedKey", "alice/SHA256:old")
	if _, ok := got.Spec["key"]; ok {
		t.Errorf("a key is written: %v", got.Spec)
	}
	if notes := strings.Join(got.Comments, "\n"); !strings.Contains(notes, "key not written: this generation was read before the key was recorded") {
		t.Errorf("comments = %q", notes)
	}
}
