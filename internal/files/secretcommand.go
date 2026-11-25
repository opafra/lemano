// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import "regexp"

// RuleCommandCredential names the rule by which a command line passes a
// credential as an argument or an environment variable.
const RuleCommandCredential = "credential on a command line" //nolint:gosec // G101: the name of a rule, not a credential

// A command line is not a file: a password is given as an option's value
// (--password x, -u user:pass), as a variable ahead of the program
// (PGPASSWORD=x psql), or attached to a short option of a known program
// (mysql -pSECRET). A short option such as -p means a port for most
// programs, so it counts only for the programs named below.
var (
	// commandAssignmentRe matches a variable whose name ends in a
	// credential word or in _KEY (PGPASSWORD=, AWS_SECRET=, DB_TOKEN=).
	commandAssignmentRe = regexp.MustCompile(`(?i)(?:^|[\s"'=;(,])[A-Za-z0-9_.-]*(?:password|passwd|passphrase|secret|token|api-?key|[_-]key)\s*=\s*(\S+)`)
	// commandOptionRe matches a long option that names a credential and
	// takes its value as the next word (--password x, --api-key x).
	commandOptionRe = regexp.MustCompile(`(?i)(?:^|\s)--[a-z0-9-]*?(?:password|passwd|passphrase|secret|token|api-?key)\s+(['"]?[^\s'"-]\S*)`)
	// curlUserRe matches the user:password argument of curl and wget.
	curlUserRe = regexp.MustCompile(`(?:^|\s)(?:-u|--user|--proxy-user|--http-user)(?:=|\s+)(?:'[^:'\s]+:[^']+'|"[^:"\s]+:[^"]+"|[^:\s'"-][^:\s'"]*:[^\s'"]+)`)
	// headerRe matches a header option with a key or token header.
	headerRe = regexp.MustCompile(`(?i)(?:^|\s)(?:-H|--header)(?:=|\s+)["']\s*[A-Za-z0-9-]*(?:key|token|secret|auth)[A-Za-z0-9-]*\s*:\s*[\w=~@.+/-]{8,}`)
	// mysqlPasswordRe matches -pPASSWORD (attached, as the client takes
	// it) of the MySQL and MariaDB clients.
	mysqlPasswordRe = regexp.MustCompile(`(?:^|[\s;|&"'(])(?:\S*/)?(?:mysql|mysqldump|mysqladmin|mysqlcheck|mysqlimport|mysqlshow|mysqlpump|mariadb|mariadb-dump|mariadb-admin|mariadb-check|mariadb-import|mariadb-show)\s(?:\S+\s+)*?-p\S`)
	// sshpassRe matches the password of sshpass, given with -p.
	sshpassRe = regexp.MustCompile(`(?:^|[\s;|&"'(])(?:\S*/)?sshpass\s(?:\S+\s+)*?-p\s*\S`)
	// redisPasswordRe matches the redis-cli password option -a.
	redisPasswordRe = regexp.MustCompile(`(?:^|[\s;|&"'(])(?:\S*/)?redis-cli\s(?:\S+\s+)*?-a\s+\S`)
	// htpasswdRe matches htpasswd with -b, which takes the password as an
	// argument.
	htpasswdRe = regexp.MustCompile(`(?:^|[\s;|&"'(])(?:\S*/)?htpasswd\s(?:\S+\s+)*?-[A-Za-z]*b`)
)

// SecretCommand returns the name of the rule by which the command line
// text looks like it holds a secret, or "" when none does: the rules of
// SecretContent, then the ways a command line carries a credential.
func SecretCommand(text string) string {
	if r := SecretContent([]byte(text)); r != "" {
		return r
	}
	for _, m := range commandAssignmentRe.FindAllStringSubmatch(text, -1) {
		if populated(m[1]) {
			return RuleCommandCredential
		}
	}
	for _, re := range []*regexp.Regexp{
		commandOptionRe, curlUserRe, headerRe,
		mysqlPasswordRe, sshpassRe, redisPasswordRe, htpasswdRe,
	} {
		if re.MatchString(text) {
			return RuleCommandCredential
		}
	}
	return ""
}
