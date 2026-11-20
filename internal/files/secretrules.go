// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"bytes"
	"path"
	"regexp"
	"strings"
	"unicode"
)

// The rules by which a file looks like it holds secrets, whoever can read
// it. A rule's name says what kind of thing it found and never quotes the
// file: it is printed where the content is not.
const (
	RuleEnvFile         = "environment file"
	RuleKeyFile         = "key or keystore file"
	RuleSSHKeyFile      = "SSH private key file"
	RuleCredentialsFile = "credentials file"
	RulePrivateKey      = "private key"
	RuleCredential      = "credential assignment" //nolint:gosec // G101: the name of a rule, not a credential
	RuleURLCredential   = "credentials in a URL"
	RuleAuthorization   = "authorization header"
	RuleAWSAccessKey    = "AWS access key"
	RuleGitHubToken     = "GitHub token"
	RuleGitLabToken     = "GitLab token"
	RuleSlackToken      = "Slack token"
	RuleStripeKey       = "Stripe live key"
	RuleGoogleAPIKey    = "Google API key" //nolint:gosec // G101: as above
	RuleNPMToken        = "npm token"
	RuleAnthropicAPIKey = "Anthropic API key" //nolint:gosec // G101: as above
)

// keyFileSuffixes end the names of files that hold keys or keystores.
// A certificate (.pem, .crt) is public: a .pem file is hidden by the
// private key rule when it holds one.
var keyFileSuffixes = []string{".key", ".p12", ".pfx", ".jks", ".keystore"}

// sshKeyNames are the names ssh-keygen gives private keys.
var sshKeyNames = map[string]bool{
	"id_rsa": true, "id_dsa": true, "id_ecdsa": true, "id_ed25519": true,
	"id_ecdsa_sk": true, "id_ed25519_sk": true, "id_xmss": true,
}

// credentialFileNames are files that hold logins and passwords by their
// format.
var credentialFileNames = map[string]bool{
	".netrc": true, "_netrc": true, ".pgpass": true, ".htpasswd": true, ".git-credentials": true,
}

// SecretName returns the name of the rule by which the file at p looks,
// from its name alone, like it holds secrets, or "" when none does.
func SecretName(p string) string {
	if r := RefusedName(p); r != "" {
		return r
	}
	base := path.Base(path.Clean(p))
	lower := strings.ToLower(base)
	switch {
	case lower == ".env" || strings.HasPrefix(lower, ".env."):
		return RuleEnvFile
	case sshKeyNames[lower] || strings.HasPrefix(lower, "ssh_host_") && strings.HasSuffix(lower, "_key"):
		return RuleSSHKeyFile
	case credentialFileNames[lower] || strings.Contains(lower, "credentials") || strings.Contains(lower, "secret"):
		return RuleCredentialsFile
	}
	for _, s := range keyFileSuffixes {
		if strings.HasSuffix(lower, s) && len(lower) > len(s) {
			return RuleKeyFile
		}
	}
	return ""
}

// tokenRules are the prefixes of well-known tokens and keys, each a
// pattern precise enough not to fire on ordinary text.
var tokenRules = []struct {
	name string
	re   *regexp.Regexp
}{
	{RuleAWSAccessKey, regexp.MustCompile(`\b(?:AKIA|ASIA|AGPA|AIDA|AROA)[0-9A-Z]{16}\b`)},
	{RuleGitHubToken, regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{22,})\b`)},
	{RuleGitLabToken, regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}`)},
	{RuleSlackToken, regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`)},
	{RuleStripeKey, regexp.MustCompile(`\b[rs]k_live_[A-Za-z0-9]{20,}`)},
	{RuleGoogleAPIKey, regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)},
	{RuleNPMToken, regexp.MustCompile(`\bnpm_[A-Za-z0-9]{36}\b`)},
	{RuleAnthropicAPIKey, regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}`)},
}

var (
	// privateKeyRe matches the armour line of a private key: PEM (RSA,
	// EC, DSA, PKCS#8, encrypted), OpenSSH and OpenPGP.
	privateKeyRe = regexp.MustCompile(`-----BEGIN[ A-Z0-9]*PRIVATE KEY(?: BLOCK)?-----`)
	// urlCredentialRe matches a URL that carries a user and a password.
	urlCredentialRe = regexp.MustCompile(`\b[A-Za-z][A-Za-z0-9+.-]*://[^\s/:@'"]+:([^\s/@'"]+)@`)
	// authorizationRe matches an HTTP authorization header with a value.
	authorizationRe = regexp.MustCompile(`(?i)\b(?:proxy-)?authorization\s*[:=]\s*["']?(?:basic|bearer|token|digest|negotiate|apikey)\s+[A-Za-z0-9+/=._~-]{8,}`)
	// assignmentRe splits a line into a key, a separator and a value:
	// key=value, key: value, KEY="value", export KEY=value.
	assignmentRe = regexp.MustCompile(`^\s*(?:export\s+)?["']?([A-Za-z_][A-Za-z0-9_.-]*)["']?\s*(=|:)\s*(.*)$`)
	// referenceRe matches a value that names a secret held elsewhere (a
	// variable or a template) rather than holding it.
	referenceRe = regexp.MustCompile(`^(?:\$\{?[A-Za-z_][A-Za-z0-9_]*(?::?[-=?][^}]*)?\}?|\{\{.*\}\}|%\([A-Za-z_]+\)s|<[^<>]*>)$`)
)

// credentialWords are the key segments that name a credential.
var credentialWords = map[string]bool{
	"password": true, "passwd": true, "pwd": true, "pass": true, "passphrase": true,
	"secret": true, "token": true, "apikey": true, "credential": true, "credentials": true,
}

// keyQualifiers make "key" name a credential when they come before it.
var keyQualifiers = map[string]bool{
	"api": true, "access": true, "private": true, "encryption": true, "signing": true, "master": true, "auth": true,
}

// trailingWords may follow a credential word in a key that still names
// the credential itself (secret_key, secret_key_base, password_value);
// any other word after it names something about the credential (its
// file, its length, its policy), which is not the credential.
var trailingWords = map[string]bool{"key": true, "base": true, "value": true}

// emptyValues are values that hold no credential.
var emptyValues = map[string]bool{
	"yes": true, "no": true, "true": true, "false": true, "on": true, "off": true,
	"none": true, "null": true, "nil": true, "0": true, "1": true, "~": true,
}

// SecretContent returns the name of the rule by which the content looks
// like it holds secrets, or "" when none does. It reads the content in
// memory and keeps nothing of it.
func SecretContent(data []byte) string {
	if len(data) == 0 || Binary(data) {
		return ""
	}
	if r := RefusedContent(data); r != "" {
		return r
	}
	for _, r := range tokenRules {
		if r.re.Match(data) {
			return r.name
		}
	}
	if authorizationRe.Match(data) {
		return RuleAuthorization
	}
	for _, m := range urlCredentialRe.FindAllSubmatch(data, -1) {
		if !referenceRe.Match(m[1]) {
			return RuleURLCredential
		}
	}
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		if credentialLine(string(line)) {
			return RuleCredential
		}
	}
	return ""
}

// Secret returns the name of the rule by which the file at p, with the
// content data, looks like it holds secrets, or "" when none does.
func Secret(p string, data []byte) string {
	if r := SecretName(p); r != "" {
		return r
	}
	return SecretContent(data)
}

// credentialLine reports whether the line assigns a value to a key that
// names a credential. A comment counts when it holds a value: a password
// commented out is still a password.
func credentialLine(line string) bool {
	line = strings.TrimLeft(line, " \t")
	for _, c := range []string{"#", ";", "//"} {
		line = strings.TrimLeft(strings.TrimPrefix(line, c), " \t#")
	}
	if m := assignmentRe.FindStringSubmatch(line); m != nil && credentialKey(m[1], m[2]) && populated(m[3]) {
		return true
	}
	return embeddedCredential(line)
}

// embeddedCredential reports whether a key=value pair later on the line
// assigns a value to a key that names a credential: a variable set inside
// a value (Environment=DB_PASSWORD=..., Environment="TOKEN=..."), a
// command-line option (--password=...) or a list item
// (- POSTGRES_PASSWORD=...). The key must start the line or follow a
// space, a quote, an equals sign, a comma, a semicolon or a bracket; the
// dashes of an option are not part of it.
func embeddedCredential(line string) bool {
	for i := strings.IndexByte(line, '='); i >= 0; {
		start := i
		for start > 0 && keyChar(line[start-1]) {
			start--
		}
		bounded := start == 0 || strings.IndexByte(" \t\"'=,;([", line[start-1]) >= 0
		key := strings.TrimLeft(line[start:i], "-.")
		end := i + 1
		for end < len(line) && strings.IndexByte(" \t\"',;)]=", line[end]) < 0 {
			end++
		}
		if bounded && key != "" && credentialKey(key, "=") && populated(line[i+1:end]) {
			return true
		}
		next := strings.IndexByte(line[i+1:], '=')
		if next < 0 {
			break
		}
		i += 1 + next
	}
	return false
}

// keyChar reports whether c may be part of a key.
func keyChar(c byte) bool {
	return c == '_' || c == '.' || c == '-' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// credentialKey reports whether the key names a credential. passwd with
// a colon is the name of a database in name service switch files, not a
// password, so passwd counts only with an equals sign.
func credentialKey(key, sep string) bool {
	segs := keySegments(key)
	for i, s := range segs {
		named := credentialWords[s] && (s != "passwd" || sep != ":" || len(segs) != 1)
		if !named && s == "key" && i > 0 && keyQualifiers[segs[i-1]] {
			named = true
		}
		if !named {
			continue
		}
		rest := segs[i+1:]
		ok := true
		for _, r := range rest {
			if !trailingWords[r] {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// keySegments splits a key into lowercase words at punctuation and at
// camel-case boundaries: dbPassword and DB_PASSWORD both end in password.
func keySegments(key string) []string {
	var segs []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			segs = append(segs, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	rs := []rune(key)
	for i, r := range rs {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
			continue
		case unicode.IsUpper(r) && i > 0 && unicode.IsLower(rs[i-1]):
			flush()
		}
		cur = append(cur, r)
	}
	flush()
	return segs
}

// populated reports whether an assigned value holds something: not empty,
// not an empty pair of quotes, not a yes or no, not a reference to a
// value held elsewhere.
func populated(v string) bool {
	v = strings.TrimSpace(v)
	if v == "" || referenceRe.MatchString(v) {
		return false
	}
	if q := v[0]; q == '"' || q == '\'' {
		if end := strings.IndexByte(v[1:], q); end >= 0 {
			v = v[1 : 1+end]
		} else {
			v = v[1:]
		}
	} else {
		// An unquoted value ends at a comment or a separator.
		if i := strings.IndexAny(v, " \t#;,"); i >= 0 {
			v = v[:i]
		}
	}
	v = strings.TrimSpace(v)
	if v == "" || emptyValues[strings.ToLower(v)] || referenceRe.MatchString(v) {
		return false
	}
	return true
}
