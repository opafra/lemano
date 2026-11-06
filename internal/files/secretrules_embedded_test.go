// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import "testing"

func TestSecretContentLaterOnALine(t *testing.T) {
	v := fake("p", 12)
	tests := []struct {
		name, content, want string
	}{
		{"unit environment", "Environment=DB_PASSWORD=" + v + "\n", RuleCredential},
		{"unit environment quoted", "Environment=\"API_TOKEN=" + v + "\"\n", RuleCredential},
		{"two variables", "Environment=\"MODE=prod\" \"APP_SECRET=" + v + "\"\n", RuleCredential},
		{"command option", "ExecStart=/usr/bin/app --listen :80 --password=" + v + "\n", RuleCredential},
		{"list item", "      - POSTGRES_PASSWORD=" + v + "\n", RuleCredential},
		{"dashed key", "ExecStart=/usr/bin/app --db-password=" + v + "\n", RuleCredential},

		{"password file option", "ExecStart=/usr/bin/app --password-file=/etc/app/pw\n", ""},
		{"reference", "Environment=DB_PASSWORD=${DB_PASSWORD}\n", ""},
		{"empty", "Environment=\"API_TOKEN=\"\n", ""},
		{"yes or no", "ExecStart=/usr/sbin/sshd -o PasswordAuthentication=no\n", ""},
		{"inside a word", "ExecStart=/usr/bin/app --url=http://x/?token=" + v + "\n", ""},
		{"other keys", "Environment=LANG=C.UTF-8 TZ=UTC\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SecretContent([]byte(tt.content)); got != tt.want {
				t.Errorf("SecretContent(%q) = %q, want %q", tt.content, got, tt.want)
			}
		})
	}
}
