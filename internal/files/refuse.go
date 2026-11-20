// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"path"
	"regexp"
	"strings"
)

// RuleHistoryFile names the files where shells and other programs keep
// the commands typed into them, passwords given on a command line
// included.
const RuleHistoryFile = "history file"

// RuleRegistryLogin names a container registry login kept in a client's
// configuration.
const RuleRegistryLogin = "registry login"

// refusedFiles are the files that hold credentials by their name or their
// place: private keys, login files, cloud and container clients' logins,
// and command histories. Discovery never reads them, wherever they are
// and whatever the target names: only their metadata is kept, never their
// content nor a hash of it, and they are moved or replaced by hand. A
// pattern without "/" matches a file's name; one with "/" matches the end
// of its path. "*" and "?" match any characters; case is ignored.
var refusedFiles = []struct{ pattern, rule string }{
	{"id_rsa", RuleSSHKeyFile},
	{"id_dsa", RuleSSHKeyFile},
	{"id_ecdsa", RuleSSHKeyFile},
	{"id_ed25519", RuleSSHKeyFile},
	{"id_ecdsa_sk", RuleSSHKeyFile},
	{"id_ed25519_sk", RuleSSHKeyFile},
	{"id_xmss", RuleSSHKeyFile},
	{"ssh_host_*_key", RuleSSHKeyFile},
	{"*.ppk", RuleKeyFile},
	{".gnupg/private-keys-v1.d/*", RuleKeyFile},
	{".gnupg/secring.gpg", RuleKeyFile},
	{".local/share/keyrings/*", RuleKeyFile},
	{".netrc", RuleCredentialsFile},
	{"_netrc", RuleCredentialsFile},
	{".pgpass", RuleCredentialsFile},
	{".git-credentials", RuleCredentialsFile},
	{".aws/credentials", RuleCredentialsFile},
	{".s3cfg", RuleCredentialsFile},
	{".config/gh/hosts.yml", RuleCredentialsFile},
	{".docker/config.json", RuleCredentialsFile},
	{".kube/config", RuleCredentialsFile},
	{".xauthority", RuleCredentialsFile},
	{".iceauthority", RuleCredentialsFile},
	{"*_history", RuleHistoryFile},
	{".history", RuleHistoryFile},
	{".zhistory", RuleHistoryFile},
	{".lesshst", RuleHistoryFile},
	{".viminfo", RuleHistoryFile},
}

// RefusedPatterns returns the patterns of the files discovery never
// reads, in the order they are checked.
func RefusedPatterns() []string {
	out := make([]string, len(refusedFiles))
	for i, r := range refusedFiles {
		out[i] = r.pattern
	}
	return out
}

// refusedRes are the patterns of refusedFiles as regular expressions, in
// the same order, and refusedRe all of them in one.
var refusedRes, refusedRe = compileRefused()

func compileRefused() ([]*regexp.Regexp, string) {
	res := make([]*regexp.Regexp, len(refusedFiles))
	parts := make([]string, len(refusedFiles))
	for i, r := range refusedFiles {
		parts[i] = globRegexp(r.pattern)
		res[i] = regexp.MustCompile(parts[i])
	}
	return res, strings.Join(parts, "|")
}

// globRegexp turns a pattern of refusedFiles into a POSIX extended
// regular expression on a lowercase path. A name pattern matches the
// last element; in a path pattern, as for find's -path, "*" and "?" may
// match "/".
func globRegexp(p string) string {
	anyRun, anyOne, start := "[^/]*", "[^/]", "(^|/)"
	if strings.Contains(p, "/") {
		anyRun, anyOne, start = ".*", ".", "/"
	}
	var b strings.Builder
	b.WriteString("(" + start)
	for _, c := range p {
		switch {
		case c == '*':
			b.WriteString(anyRun)
		case c == '?':
			b.WriteString(anyOne)
		case strings.ContainsRune(`\.+()|{}[]^$`, c):
			b.WriteString(`\` + string(c))
		default:
			b.WriteRune(c)
		}
	}
	b.WriteString("$)")
	return b.String()
}

// RefusedRegexp returns one POSIX extended regular expression that
// matches, on a lowercase absolute path, the files discovery never
// reads: the host's script marks them with it.
func RefusedRegexp() string { return refusedRe }

// RefusedName returns the rule by which the file at p is never read, or
// "" when it may be.
func RefusedName(p string) string {
	lower := strings.ToLower(path.Clean(p))
	for i, re := range refusedRes {
		if re.MatchString(lower) {
			return refusedFiles[i].rule
		}
	}
	return ""
}

var (
	// kubeKeyRe matches a client key given inline in a Kubernetes client
	// configuration.
	kubeKeyRe = regexp.MustCompile(`(?m)^\s*client-key-data\s*:\s*["']?[A-Za-z0-9+/=]{16,}`)
	// npmAuthRe matches a registry login in an npm configuration:
	// "//registry/:_authToken=...", "_auth=..." or "_password=...".
	npmAuthRe = regexp.MustCompile(`(?m)^\s*(?:\S*:)?_(?:authToken|auth|password)\s*=\s*["']?[^\s"'$]{8,}`)
	// registryAuthRe matches a login kept by a container client: an
	// "auth" or "identitytoken" member holding a value.
	registryAuthRe = regexp.MustCompile(`"(?:auth|identitytoken)"\s*:\s*"[A-Za-z0-9+/=._-]{8,}"`)
)

// RefusedContent returns the rule by which content is never kept, or ""
// when it may be: a private key, or the login of a registry client. It
// reads the content in memory and keeps nothing of it.
func RefusedContent(data []byte) string {
	if len(data) == 0 || Binary(data) {
		return ""
	}
	switch {
	case privateKeyRe.Match(data), kubeKeyRe.Match(data):
		return RulePrivateKey
	case npmAuthRe.Match(data):
		return RuleNPMToken
	case registryAuthRe.Match(data):
		return RuleRegistryLogin
	}
	return ""
}
