// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import "testing"

func TestSecretCommand(t *testing.T) {
	v := fake("h", 9)
	tests := []struct {
		name, cmd string
		secret    bool
	}{
		{"mysql attached", "/usr/bin/mysql -uroot -p" + v, true},
		{"mysql after options", "mysql -h db -uroot -p" + v + " app", true},
		{"mysqldump", "mysqldump -p" + v + " db", true},
		{"long option", "mysql --password " + v, true},
		{"long option equals", "mysql --password=" + v, true},
		{"api key option", "tool --api-key " + v, true},
		{"curl user", "curl -u admin:" + v + " https://example.org/ping", true},
		{"curl user equals", "curl --user=admin:" + v + " https://example.org", true},
		{"curl quoted user", "curl -u 'admin:" + v + "' https://example.org", true},
		{"sshpass", "sshpass -p " + v + " ssh host", true},
		{"sshpass attached", "sshpass -p" + v + " ssh host", true},
		{"variable", "PGPASSWORD=" + v + " psql", true},
		{"token variable", "GITHUB_TOKEN=" + v + " gh pr list", true},
		{"key variable", "AWS_SECRET_ACCESS_KEY=" + v + " aws s3 ls", true},
		{"underscore key", "DEPLOY_KEY=" + v + " run", true},
		{"redis", "redis-cli -a " + v, true},
		{"htpasswd", "htpasswd -b /etc/htpasswd user " + v, true},
		{"htpasswd bcrypt", "htpasswd -Bb /etc/htpasswd user " + v, true},
		{"api key header", "curl -H 'X-Api-Key: " + v + "' https://example.org", true},
		{"token header", `curl --header "X-Auth-Token: ` + v + `" https://example.org`, true},
		{"url", "git clone https://ci:" + v + "@example.org/r.git", true},
		{"in a shell string", `sh -c "mysql -p` + v + ` db"`, true},

		{"port", "ssh -p 2222 host", false},
		{"port word", "ssh -p 22 host", false},
		{"port attached", "ssh -p2222 host", false},
		{"long port", "app --port 8080", false},
		{"chmod", "chmod -R 755 /srv/app", false},
		{"curl user without password", "curl -u admin https://example.org", false},
		{"mysql prompt", "mysql -uroot -p db", false},
		{"mysql port", "mysql -h db -P 3306", false},
		{"password file", "app --password-file /etc/app/pw", false},
		{"password file equals", "app --password-file=/etc/app/pw", false},
		{"token file", "app --token-file /etc/app/token", false},
		{"variable reference", "PGPASSWORD=${PGPASSWORD} psql", false},
		{"empty variable", `TOKEN="" run`, false},
		{"redis without password", "redis-cli -h host ping", false},
		{"htpasswd without b", "htpasswd -c /etc/htpasswd user", false},
		{"content type header", "curl -H 'Content-Type: application/json' https://example.org", false},
		{"plain command", "/usr/sbin/service nginx reload", false},
		{"ufw", "/usr/sbin/ufw allow 22/tcp", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SecretCommand(tt.cmd)
			if (got != "") != tt.secret {
				t.Errorf("SecretCommand(%q) = %q, want secret=%v", tt.cmd, got, tt.secret)
			}
		})
	}
}

func TestSecretCommandKeepsContentRules(t *testing.T) {
	if got := SecretCommand("password=" + fake("x", 9)); got != RuleCredential {
		t.Errorf("SecretCommand = %q, want the content rule", got)
	}
}
