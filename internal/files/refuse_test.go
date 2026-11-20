// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"regexp"
	"strings"
	"testing"
)

func TestRefusedName(t *testing.T) {
	tests := []struct{ path, want string }{
		{"/home/a/.ssh/id_rsa", RuleSSHKeyFile},
		{"/home/a/.ssh/ID_ED25519", RuleSSHKeyFile},
		{"/etc/ssh/ssh_host_ed25519_key", RuleSSHKeyFile},
		{"/home/a/keys/server.ppk", RuleKeyFile},
		{"/home/a/.gnupg/private-keys-v1.d/ABCD.key", RuleKeyFile},
		{"/home/a/.local/share/keyrings/login.keyring", RuleKeyFile},
		{"/root/.netrc", RuleCredentialsFile},
		{"/var/lib/postgresql/.pgpass", RuleCredentialsFile},
		{"/home/a/.git-credentials", RuleCredentialsFile},
		{"/home/a/.aws/credentials", RuleCredentialsFile},
		{"/home/a/.docker/config.json", RuleCredentialsFile},
		{"/home/a/.kube/config", RuleCredentialsFile},
		{"/home/a/.config/gh/hosts.yml", RuleCredentialsFile},
		{"/home/a/.Xauthority", RuleCredentialsFile},
		{"/home/a/.bash_history", RuleHistoryFile},
		{"/home/a/.zsh_history", RuleHistoryFile},
		{"/home/a/.mysql_history", RuleHistoryFile},
		{"/home/a/.psql_history", RuleHistoryFile},
		{"/home/a/.python_history", RuleHistoryFile},
		{"/home/a/.zhistory", RuleHistoryFile},
		{"/home/a/.lesshst", RuleHistoryFile},
		{"/home/a/.viminfo", RuleHistoryFile},

		{"/home/a/.ssh/id_rsa.pub", ""},
		{"/etc/ssh/ssh_host_ed25519_key.pub", ""},
		{"/home/a/.ssh/config", ""},
		{"/home/a/.ssh/known_hosts", ""},
		{"/home/a/.bashrc", ""},
		{"/home/a/.gitconfig", ""},
		{"/home/a/.config/docker/config.json", ""},
		{"/home/a/config.json", ""},
		{"/home/a/.kube/cache", ""},
		{"/etc/kube/config", ""},
		{"/home/a/history", ""},
		{"/home/a/.gnupg/pubring.kbx", ""},
		{"/etc/ssl/private/site.key", ""},
	}
	all := regexp.MustCompile(RefusedRegexp())
	for _, tt := range tests {
		if got := RefusedName(tt.path); got != tt.want {
			t.Errorf("RefusedName(%q) = %q, want %q", tt.path, got, tt.want)
		}
		// The host marks files with the one expression: it must agree.
		if got := all.MatchString(strings.ToLower(tt.path)); got != (tt.want != "") {
			t.Errorf("RefusedRegexp on %q = %v, want %v", tt.path, got, tt.want != "")
		}
		// What is never read is never shown either.
		if tt.want != "" && SecretName(tt.path) == "" {
			t.Errorf("SecretName(%q) is empty for a refused file", tt.path)
		}
	}
}

// The host's script checks the patterns with find and awk: they must use
// only what both read the same way.
func TestRefusedPatternsArePortable(t *testing.T) {
	for _, p := range RefusedPatterns() {
		if p != strings.ToLower(p) || strings.ContainsAny(p, "[]\\\n\t '\"") || strings.HasPrefix(p, "/") {
			t.Errorf("pattern %q: want lowercase, relative, with no brackets, quotes, spaces or backslashes", p)
		}
	}
	if strings.ContainsAny(RefusedRegexp(), "\\\n'") && strings.Contains(RefusedRegexp(), "'") {
		t.Errorf("the expression holds a quote")
	}
}

func TestRefusedContent(t *testing.T) {
	dash := strings.Repeat("-", 5)
	tests := []struct{ name, content, want string }{
		{"openssh key", dash + "BEGIN OPENSSH PRIVATE KEY" + dash + "\n", RulePrivateKey},
		{"pem key", "x\n" + dash + "BEGIN EC PRIVATE KEY" + dash + "\n", RulePrivateKey},
		{"kube client key", "users:\n- user:\n    client-key-data: " + fake("L", 40) + "\n", RulePrivateKey},
		{"npm token", "//registry.example/:_authToken=" + fake("t", 20) + "\n", RuleNPMToken},
		{"npm auth", "_auth = " + fake("a", 16) + "\n", RuleNPMToken},
		{"docker auth", `{"auths":{"r.example":{"auth":"` + fake("Zm", 20) + `"}}}`, RuleRegistryLogin},

		{"npm reference", "//registry.example/:_authToken=${NPM_TOKEN}\n", ""},
		{"npm registry", "registry=https://registry.example/\n", ""},
		{"docker helper", `{"credsStore":"desktop","auths":{"r.example":{}}}`, ""},
		{"kube key file", "    client-key: /home/a/.kube/key.pem\n", ""},
		{"certificate", dash + "BEGIN CERTIFICATE" + dash + "\n", ""},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		if got := RefusedContent([]byte(tt.content)); got != tt.want {
			t.Errorf("%s: RefusedContent = %q, want %q", tt.name, got, tt.want)
		}
		if tt.want != "" && SecretContent([]byte(tt.content)) == "" {
			t.Errorf("%s: SecretContent is empty for refused content", tt.name)
		}
	}
}

// The preset is the users' own settings, never what holds credentials.
func TestUserFilesPreset(t *testing.T) {
	for _, p := range UserFilesPreset {
		if !ValidUserPath(p) {
			t.Errorf("%q is not a valid user path", p)
		}
		if r := RefusedName("/home/a/" + p); r != "" {
			t.Errorf("%q is refused (%s)", p, r)
		}
		if strings.Contains(p, "history") || strings.Contains(p, "cache") {
			t.Errorf("%q holds a history or a cache", p)
		}
	}
	for _, want := range []string{".bashrc", ".profile", ".ssh/config", ".ssh/known_hosts", ".gitconfig", ".tmux.conf"} {
		if !slicesContains(UserFilesPreset, want) {
			t.Errorf("the preset lacks %s", want)
		}
	}
}

func slicesContains(list []string, s string) bool {
	for _, e := range list {
		if e == s {
			return true
		}
	}
	return false
}

func TestValidUserPath(t *testing.T) {
	for p, want := range map[string]bool{
		".bashrc": true, ".config/nvim/init.lua": true, ".config/*/config": true, "a b/c": true,
		"": false, "/etc/passwd": false, "../bob": false, "a/../b": false, "./a": false, "a//b": false,
		"a/": false, "a\tb": false, "[": false,
	} {
		if got := ValidUserPath(p); got != want {
			t.Errorf("ValidUserPath(%q) = %v, want %v", p, got, want)
		}
	}
}
