// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"path/filepath"
	"strings"
	"testing"
)

// The identities Ansible already has come first, in order; the options
// follow, a password file as the default identity; a path is absolute.
func TestVaultIdentityList(t *testing.T) {
	cfg := VaultConfig{IdentityList: []string{"dev@/etc/dev-pass", "prod@prompt"}, Identity: "default"}
	got, err := VaultIdentityList(cfg, []string{"ci@ci.pass", "/abs/other"}, []string{"rel.pass", "/abs/pw"})
	if err != nil {
		t.Fatal(err)
	}
	abs := func(p string) string {
		a, err := filepath.Abs(p)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	want := strings.Join([]string{"dev@/etc/dev-pass", "prod@prompt", "ci@" + abs("ci.pass"), abs("/abs/other"),
		"default@" + abs("rel.pass"), "default@" + abs("/abs/pw")}, ",")
	if got != want {
		t.Errorf("list = %q, want %q", got, want)
	}
}

// A relative path in the configured list is read from the folder this
// command runs in, as Ansible reads it from the folder it runs in: it is
// made absolute, so the commands that run from other folders read the
// same file.
func TestVaultIdentityListConfiguredRelativePath(t *testing.T) {
	cfg := VaultConfig{IdentityList: []string{"dev@vp", "bare.pass", "prod@prompt"}, Identity: "default"}
	got, err := VaultIdentityList(cfg, nil, nil)
	want := strings.Join([]string{"dev@" + abs(t, "vp"), abs(t, "bare.pass"), "prod@prompt"}, ",")
	if err != nil || got != want {
		t.Errorf("list = %q, %v; want %q", got, err, want)
	}
}

// A bare password file takes the identity Ansible is configured with.
func TestVaultIdentityListUsesTheConfiguredIdentity(t *testing.T) {
	got, err := VaultIdentityList(VaultConfig{Identity: "team"}, nil, []string{"/p"})
	if err != nil || got != "team@"+abs(t, "/p") {
		t.Errorf("list = %q, %v", got, err)
	}
}

func abs(t *testing.T, p string) string {
	t.Helper()
	a, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// A comma would split one identity in two in the variable: refused, and
// the message names the option.
func TestVaultIdentityListRefusesAComma(t *testing.T) {
	for _, tc := range []struct {
		ids, files []string
		want       string
	}{
		{files: []string{"/tmp/a,b"}, want: "--vault-password-file"},
		{ids: []string{"x@/tmp/a,b"}, want: "--vault-id"},
		{ids: []string{"/tmp/a,b"}, want: "--vault-id"},
	} {
		_, err := VaultIdentityList(VaultConfig{Identity: "default"}, tc.ids, tc.files)
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "comma") {
			t.Errorf("%+v: error %v", tc, err)
		}
	}
}

func TestVaultFromDump(t *testing.T) {
	dump := `[{"name":"DEFAULT_VAULT_IDENTITY","value":"team"},
		{"name":"DEFAULT_VAULT_IDENTITY_LIST","value":["a@/x","b@/y"]},{"name":"OTHER","value":1}]`
	got := vaultFromDump([]byte(dump))
	if got.Identity != "team" || strings.Join(got.IdentityList, ",") != "a@/x,b@/y" {
		t.Errorf("got %+v", got)
	}
	if got := vaultFromDump([]byte("not json")); got.Identity != "default" || got.IdentityList != nil {
		t.Errorf("unreadable dump: %+v", got)
	}
	// The list may come as the comma-separated text of the environment.
	if got := vaultFromDump([]byte(`[{"name":"DEFAULT_VAULT_IDENTITY_LIST","value":"a@/x, b@/y"}]`)); strings.Join(got.IdentityList, ",") != "a@/x,b@/y" {
		t.Errorf("text list: %+v", got)
	}
}

// Ansible's failure with a vault and no password is told apart from any
// other, and what it printed is not repeated.
func TestVaultProblem(t *testing.T) {
	if got := vaultProblem([]byte("ERROR! Attempting to decrypt but no vault secrets found")); !strings.Contains(got, "--vault-password-file") ||
		!strings.Contains(got, "ANSIBLE_VAULT_PASSWORD_FILE") {
		t.Errorf("no password: %q", got)
	}
	if got := vaultProblem([]byte("ERROR! Decryption failed (no vault secrets were found that could decrypt)")); !strings.Contains(got, "does not decrypt") {
		t.Errorf("wrong password: %q", got)
	}
	if got := vaultProblem([]byte("ERROR! something else, secret=hunter2")); got != "" {
		t.Errorf("other output: %q", got)
	}
}
