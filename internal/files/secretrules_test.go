// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"strings"
	"testing"
)

func TestSecretName(t *testing.T) {
	tests := []struct {
		path, want string
	}{
		{"/srv/app/.env", RuleEnvFile},
		{"/srv/app/.env.production", RuleEnvFile},
		{"/srv/app/.ENV", RuleEnvFile},
		{"/srv/app/env", ""},
		{"/srv/app/.envrc", ""},
		{"/srv/app/app.env", ""},
		{"/etc/ssl/private/site.key", RuleKeyFile},
		{"/etc/app/store.p12", RuleKeyFile},
		{"/etc/app/store.pfx", RuleKeyFile},
		{"/etc/app/trust.jks", RuleKeyFile},
		{"/etc/app/app.keystore", RuleKeyFile},
		{"/etc/app/.key", ""},
		{"/etc/app/keyboard", ""},
		{"/etc/default/keyboard", ""},
		{"/etc/ssl/certs/site.pem", ""},
		{"/etc/ssl/certs/site.crt", ""},
		{"/root/.ssh/id_rsa", RuleSSHKeyFile},
		{"/home/a/.ssh/id_ed25519", RuleSSHKeyFile},
		{"/home/a/.ssh/id_ecdsa", RuleSSHKeyFile},
		{"/home/a/.ssh/id_ed25519.pub", ""},
		{"/etc/ssh/ssh_host_ed25519_key", RuleSSHKeyFile},
		{"/etc/ssh/ssh_host_ed25519_key.pub", ""},
		{"/root/.netrc", RuleCredentialsFile},
		{"/var/lib/postgresql/.pgpass", RuleCredentialsFile},
		{"/etc/nginx/.htpasswd", RuleCredentialsFile},
		{"/root/.git-credentials", RuleCredentialsFile},
		{"/root/.aws/credentials", RuleCredentialsFile},
		{"/etc/app/db-secret.yaml", RuleCredentialsFile},
		{"/etc/app/Secrets.conf", RuleCredentialsFile},
		{"/etc/hosts", ""},
		{"/etc/nsswitch.conf", ""},
		{"/etc/passwd", ""},
	}
	for _, tt := range tests {
		if got := SecretName(tt.path); got != tt.want {
			t.Errorf("SecretName(%q) = %q, want %q", tt.path, got, tt.want)
		}
	}
}

// fake builds a made-up secret at run time, so no file of the repository
// holds a string that looks like a live key.
func fake(prefix string, n int) string {
	return prefix + strings.Repeat("Q7", n/2) + strings.Repeat("x", n%2)
}

func TestSecretContent(t *testing.T) {
	dash := strings.Repeat("-", 5)
	tests := []struct {
		name, content, want string
	}{
		{"rsa key", dash + "BEGIN RSA PRIVATE KEY" + dash + "\nAAAA\n", RulePrivateKey},
		{"pkcs8 key", dash + "BEGIN PRIVATE KEY" + dash + "\nAAAA\n", RulePrivateKey},
		{"encrypted key", dash + "BEGIN ENCRYPTED PRIVATE KEY" + dash + "\n", RulePrivateKey},
		{"openssh key", dash + "BEGIN OPENSSH PRIVATE KEY" + dash + "\n", RulePrivateKey},
		{"pgp key", dash + "BEGIN PGP PRIVATE KEY BLOCK" + dash + "\n", RulePrivateKey},
		{"certificate", dash + "BEGIN CERTIFICATE" + dash + "\nAAAA\n", ""},
		{"public key", dash + "BEGIN PUBLIC KEY" + dash + "\nAAAA\n", ""},
		{"pgp public key", dash + "BEGIN PGP PUBLIC KEY BLOCK" + dash + "\n", ""},

		{"env password", "DB_PASSWORD=" + fake("p", 12) + "\n", RuleCredential},
		{"env quoted", `API_KEY="` + fake("k", 20) + `"`, RuleCredential},
		{"export", "export SECRET_KEY_BASE=" + fake("s", 30), RuleCredential},
		{"yaml", "database:\n  password: " + fake("y", 10) + "\n", RuleCredential},
		{"ini", "[db]\npasswd = " + fake("i", 8) + "\n", RuleCredential},
		{"camel case", "dbPassword=" + fake("c", 9), RuleCredential},
		{"client secret", "client_secret: " + fake("c", 16), RuleCredential},
		{"token", "token = \"" + fake("t", 24) + "\"", RuleCredential},
		{"commented with a value", "# password=" + fake("o", 10), RuleCredential},
		{"quoted with spaces", `password: "` + "two words" + `"`, RuleCredential},
		{"empty value", "DB_PASSWORD=\n", ""},
		{"empty quotes", `DB_PASSWORD=""`, ""},
		{"commented without a value", "# password:\n#password=\n", ""},
		{"reference", "DB_PASSWORD=${DB_PASSWORD}\npassword: {{ vault_db_password }}\nPASS=$PASS\n", ""},
		{"placeholder", "password = <your password>\n", ""},
		{"yes or no", "PasswordAuthentication=no\npassword_auth: yes\n", ""},
		{"about the password", "password_file=/run/secrets/db\nsmtp_sasl_password_maps = hash:/etc/postfix/sasl_passwd\nPASS_MAX_DAYS=99999\n", ""},
		{"whitespace separator", "PASS_MAX_DAYS\t99999\nPasswordAuthentication yes\n", ""},
		{"nsswitch", "passwd:         files systemd\ngroup:          files\nshadow: files\n", ""},
		{"pam", "password\trequisite\tpam_pwquality.so retry=3\n", ""},
		{"keyword inside a word", "bypass=1\ncompass = north\nsecretariat=x\n", ""},
		{"key alone", "key = value\nssh_key_type: ed25519\n", ""},

		{"url credentials", "DATABASE_URL=postgres://app:" + fake("u", 10) + "@db:5432/app", RuleURLCredential},
		{"url in yaml", "uri: amqp://guest:" + fake("g", 8) + "@rabbit/", RuleURLCredential},
		{"url without password", "url: https://user@example.com/x\nurl2: https://example.com:8443/x\n", ""},
		{"url with reference", "url: https://app:${PASS}@example.com/\n", ""},

		{"authorization", "Authorization: Bearer " + fake("b", 30), RuleAuthorization},
		{"proxy authorization", "proxy-authorization: Basic " + fake("b", 16), RuleAuthorization},
		{"authorization without a value", "# set the Authorization: header\nAuthorization: Bearer\n", ""},

		{"aws", "id " + "AK" + "IA" + strings.Repeat("Z7", 8), RuleAWSAccessKey},
		{"aws lower case", "id ak" + "ia" + strings.Repeat("z7", 8), ""},
		{"github", "x " + "gh" + "p_" + strings.Repeat("aB3", 12), RuleGitHubToken},
		{"github short", "x " + "gh" + "p_" + "abc", ""},
		{"github fine-grained", "x " + "github" + "_pat_" + strings.Repeat("aB3_", 6), RuleGitHubToken},
		{"gitlab", "x " + "gl" + "pat-" + strings.Repeat("aB3", 7), RuleGitLabToken},
		{"slack", "x " + "xo" + "xb-" + strings.Repeat("12345-", 3), RuleSlackToken},
		{"stripe live", "x " + "sk" + "_live_" + strings.Repeat("aB3", 8), RuleStripeKey},
		{"stripe test", "x " + "sk" + "_test_" + strings.Repeat("aB3", 8), ""},
		{"google", "x " + "AI" + "za" + strings.Repeat("aB3_x", 7), RuleGoogleAPIKey},
		{"npm", "x " + "np" + "m_" + strings.Repeat("aB3", 12), RuleNPMToken},
		{"anthropic", "x " + "sk" + "-ant-" + strings.Repeat("aB3", 8), RuleAnthropicAPIKey},

		{"plain config", "server {\n  listen 80;\n  root /var/www;\n}\n", ""},
		{"binary", "\x00\x01password=" + fake("z", 10), ""},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SecretContent([]byte(tt.content)); got != tt.want {
				t.Errorf("SecretContent = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSecretRuleNamesQuoteNothing(t *testing.T) {
	s := fake("leak", 20)
	for _, c := range []string{"password=" + s, "x://u:" + s + "@h", "Authorization: Bearer " + s} {
		r := SecretContent([]byte(c))
		if r == "" || strings.Contains(r, s) || strings.Contains(r, "leak") {
			t.Errorf("rule %q for a secret: want a name that quotes nothing", r)
		}
	}
}

func TestSecret(t *testing.T) {
	if got := Secret("/srv/.env", []byte("A=1")); got != RuleEnvFile {
		t.Errorf("Secret(.env) = %q", got)
	}
	if got := Secret("/srv/app.conf", []byte("password="+fake("x", 9))); got != RuleCredential {
		t.Errorf("Secret(app.conf) = %q", got)
	}
	if got := Secret("/srv/app.conf", []byte("a=1")); got != "" {
		t.Errorf("Secret(plain) = %q", got)
	}
}
