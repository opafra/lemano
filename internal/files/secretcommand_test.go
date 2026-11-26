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
		{"docker login short", "docker login -u u -p " + v + " registry.example.org", true},
		{"docker login long", "docker login --username u --password " + v, true},
		{"podman login equals", "podman login --password=" + v + " r.example.org", true},
		{"helm registry login", "helm registry login r.example.org -u u -p " + v, true},
		{"openssl pass", "openssl enc -aes-256-cbc -pass pass:" + v + " -in f", true},
		{"openssl passin", "openssl rsa -passin pass:" + v + " -in k.pem", true},
		{"openssl passout", "openssl genrsa -passout 'pass:" + v + "' 2048", true},
		{"openssl k", "openssl enc -d -k " + v + " -in f", true},
		{"openssl key", "openssl enc -aes-256-cbc -K 00112233445566778899aabbccddeeff -iv 00 -in f", true},
		{"ldapsearch", "ldapsearch -x -D cn=admin -w " + v + " -b dc=x", true},
		{"ldappasswd", "ldappasswd -x -w " + v + " uid=a", true},
		{"ldapmodify attached", "ldapmodify -w" + v + " -f f.ldif", true},
		{"7z", "7z a -p" + v + " out.7z dir", true},
		{"zip", "zip -P " + v + " out.zip f", true},
		{"unzip", "unzip -P " + v + " out.zip", true},
		{"smbclient", "smbclient //h/s -U user%" + v, true},
		{"mysqladmin password", "mysqladmin -u root password " + v, true},
		{"chpasswd echo", `sh -c "echo 'alice:` + v + `' | chpasswd"`, true},
		{"chpasswd printf sudo", "printf 'alice:" + v + "\\n' | sudo chpasswd", true},
		{"chpasswd here string", "chpasswd <<< alice:" + v, true},
		{"secret key space", "tool --secret-key " + v, true},
		{"access key space", "tool --access-key " + v, true},
		{"secret space", "tool --secret " + v, true},
		{"docker run user name pair", "docker exec -u root:" + v + " c id", true},

		{"no password", "pg_dump --no-password db", false},
		{"no ask password", "systemctl --no-ask-password restart x", false},
		{"no token auth", "app --no-token-auth serve", false},
		{"docker run uid gid", "docker run -u 1000:1000 img", false},
		{"docker user uid gid quoted", `docker run --user "1000:1000" img`, false},
		{"docker run user equals", "docker run --user=0:0 img", false},
		{"docker run publish", "docker run -p 8080:80 img", false},
		{"docker login stdin", "docker login -u u --password-stdin r.example.org", false},
		{"docker login no password", "docker login r.example.org", false},
		{"docker ps", "docker ps -a", false},
		{"openssl x509", "openssl x509 -in f -noout", false},
		{"openssl pass file", "openssl enc -pass file:/etc/p -in f", false},
		{"openssl pass env", "openssl enc -pass env:P -in f", false},
		{"zip recursive", "zip -r out.zip dir", false},
		{"unzip list", "unzip -l out.zip", false},
		{"7z list", "7z l out.7z", false},
		{"ldapsearch prompt", "ldapsearch -x -W -b dc=x", false},
		{"smbclient list", "smbclient -L //h -N", false},
		{"mysqladmin status", "mysqladmin -u root status", false},
		{"echo then chpasswd file", "chpasswd < /root/list", false},
		{"echo pipe other", "echo hi | tee f", false},
		{"secret key file", "tool --secret-key-file /etc/k", false},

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
