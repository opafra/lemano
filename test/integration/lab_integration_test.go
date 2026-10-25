// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build integration

package integration

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/connector/ssh"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/targets"
)

const (
	// stateEnv names the folder with the lab's target files. A relative
	// path is taken from the repository root, as the Makefile takes it.
	stateEnv = "LEMANO_LAB_STATE"
	// defaultState is where lab/up.sh writes them.
	defaultState = "lab/.state"
	// repoRoot is the repository root, seen from this package.
	repoRoot = "../.."
)

// labHost is one host of the lab, as its target file describes it.
type labHost struct {
	name string
	// target is ready for the SSH connector. Its credential names a private
	// copy of the lab's key, with the file mode the connector demands.
	target connector.Target
}

// platform is what the tests expect to find on a lab host.
type platform struct {
	osID, versionPrefix string
	family              discovery.Family
	idLike              string // an entry that os-release's ID_LIKE must hold; "" for none
	user                string // the account a script runs as: root with sudo, lemano without
}

// platforms are keyed by target name, as lab/up.sh names them. A target
// with another name (a VM, say) is tested for what every host must have.
var platforms = map[string]platform{
	"debian-12":        {osID: "debian", versionPrefix: "12", family: discovery.FamilyDebian, user: "root"},
	"debian-12-nosudo": {osID: "debian", versionPrefix: "12", family: discovery.FamilyDebian, user: "lemano"},
	"debian-13":        {osID: "debian", versionPrefix: "13", family: discovery.FamilyDebian, user: "root"},
	"ubuntu-24-04":     {osID: "ubuntu", versionPrefix: "24.04", family: discovery.FamilyDebian, idLike: "debian", user: "root"},
	"ubuntu-26-04":     {osID: "ubuntu", versionPrefix: "26.04", family: discovery.FamilyDebian, idLike: "debian", user: "root"},
	"rocky-9":          {osID: "rocky", versionPrefix: "9", family: discovery.FamilyRHEL, idLike: "rhel", user: "root"},
}

// stateDir returns the folder with the lab's target files, or skips the
// test when the lab was not started.
func stateDir(t *testing.T) string {
	t.Helper()
	dir := os.Getenv(stateEnv)
	if dir == "" {
		dir = defaultState
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(repoRoot, dir)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		t.Fatalf("locate lab state %q: %v", dir, err)
	}
	if _, err := os.Stat(abs); errors.Is(err, fs.ErrNotExist) { //nolint:gosec // the folder the person running the tests names
		t.Skipf("no lab state in %s: start the lab with `make lab-up`", abs)
	}
	return abs
}

// labHosts loads the lab's target files, through the same loader the
// engine uses, so the files are validated as well as read.
func labHosts(t *testing.T) []labHost {
	t.Helper()
	dir := stateDir(t)
	loaded, err := targets.Load(t.Context(), dir)
	if err != nil {
		t.Fatalf("load the lab's target files from %s: %v", dir, err)
	}
	if len(loaded) == 0 {
		t.Fatalf("no target files in %s", dir)
	}
	hosts := make([]labHost, 0, len(loaded))
	for _, tgt := range loaded {
		ct := tgt.ToConnector()
		ct.Credential = privateKeyCopy(t, ct.Credential)
		ct.Timeouts = connector.Timeouts{
			Connect: 20 * time.Second,
			Command: 60 * time.Second,
			Pass:    3 * time.Minute,
		}
		hosts = append(hosts, labHost{name: tgt.Name, target: ct})
	}
	return hosts
}

// skippedHosts reads the hosts lab/up.sh did not start, with the reason.
func skippedHosts(t *testing.T) map[string]string {
	t.Helper()
	skipped := map[string]string{}
	raw, err := os.ReadFile(filepath.Join(stateDir(t), "skipped"))
	if errors.Is(err, fs.ErrNotExist) {
		return skipped
	}
	if err != nil {
		t.Fatalf("read the list of skipped hosts: %v", err)
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		name, reason, _ := strings.Cut(line, "\t")
		if name != "" {
			skipped[name] = reason
		}
	}
	return skipped
}

// privateKeyCopy copies the key file a credential reference names into the
// test's own folder with mode 0600 and returns a reference to the copy.
// The lab's key sits in a folder that Docker may have mounted from a host
// that has no Unix file modes, and the connector refuses keys others can
// read, as OpenSSH does.
func privateKeyCopy(t *testing.T, ref string) string {
	t.Helper()
	cred, err := connector.ParseCredential(ref)
	if err != nil || cred.Kind != connector.CredentialFile {
		t.Fatalf("a lab target must use a file: credential, got %q", ref)
	}
	data, err := os.ReadFile(cred.Value)
	if err != nil {
		t.Fatalf("read the lab key: %v", err)
	}
	path := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(path, data, 0o600); err != nil { //nolint:gosec // a file in the test's own temporary folder
		t.Fatalf("copy the lab key: %v", err)
	}
	return connector.Credential{Kind: connector.CredentialFile, Value: path}.String()
}

// forEachHost runs fn as a subtest for every lab host.
func forEachHost(t *testing.T, fn func(t *testing.T, h labHost)) {
	t.Helper()
	for _, h := range labHosts(t) {
		t.Run(h.name, func(t *testing.T) { fn(t, h) })
	}
}

// newConnector returns an SSH connector that pins host keys in knownHosts.
func newConnector(t *testing.T, knownHosts string, acceptNew bool) *ssh.Connector {
	t.Helper()
	c, err := ssh.New(ssh.Config{KnownHostsPath: knownHosts, AcceptNewHostKey: acceptNew})
	if err != nil {
		t.Fatalf("new SSH connector: %v", err)
	}
	return c
}

// knownHostsPath returns the path of a known hosts file in a new folder.
// The file does not exist yet: the connector creates it when it pins a key.
func knownHostsPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "known_hosts")
}

// openSession opens a session and closes it when the test ends.
func openSession(t *testing.T, c *ssh.Connector, h labHost) connector.Session {
	t.Helper()
	s, err := c.Open(t.Context(), h.target)
	if err != nil {
		t.Fatalf("open %s at %s: %v", h.name, h.target.Address(), err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// runScript runs a script and returns its standard output.
func runScript(t *testing.T, s connector.Session, script string, sudo connector.SudoMode) (string, connector.Result) {
	t.Helper()
	var out bytes.Buffer
	res, err := s.Run(t.Context(), connector.Request{Script: []byte(script), Sudo: sudo, Stdout: &out})
	if err != nil {
		t.Fatalf("run script: %v", err)
	}
	return out.String(), res
}

// identity is the outcome of one identity pass on one host.
type identity struct {
	doc     *discovery.Document
	result  connector.Result
	hostKey connector.HostKey
}

// runIdentity runs the identity pass the way a discovery run does: connect
// (pinning the host key on first contact), send the script, build the
// discovery document from the stream.
func runIdentity(t *testing.T, h labHost) identity {
	t.Helper()
	s := openSession(t, newConnector(t, knownHostsPath(t), true), h)
	passID := "pass-lab-" + h.name
	script, err := discovery.IdentityScript(passID)
	if err != nil {
		t.Fatalf("identity script: %v", err)
	}
	var stream bytes.Buffer
	res, err := s.Run(t.Context(), connector.Request{Script: script, Sudo: connector.SudoIfPermitted, Stdout: &stream})
	if err != nil {
		t.Fatalf("run the identity script on %s: %v", h.name, err)
	}
	if res.ExitStatus != 0 {
		t.Fatalf("identity script on %s exited with status %d; stderr: %q", h.name, res.ExitStatus, res.Stderr)
	}
	doc, err := discovery.Build(t.Context(), &stream, discovery.Input{
		Target:        h.name,
		PassID:        passID,
		Privilege:     discovery.Privilege(res.Privilege),
		HostKeySHA256: s.HostKey().Fingerprint,
		EndedAt:       time.Now(),
		Seal:          testSeal,
	})
	if err != nil {
		t.Fatalf("build the discovery document for %s: %v", h.name, err)
	}
	return identity{doc: doc, result: res, hostKey: s.HostKey()}
}

// testSeal stands for the store's keyed hash of a sensitive value: an
// HMAC-SHA-256 under a fixed key, in the stored form, so that documents
// built here hold no sensitive value and are the same on every run.
func testSeal(value []byte) string {
	m := hmac.New(sha256.New, []byte("a test hash key"))
	m.Write(value)
	return "hmac-sha256:" + hex.EncodeToString(m.Sum(nil))
}
