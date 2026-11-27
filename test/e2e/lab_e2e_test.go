// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/connector/ssh"
	"github.com/opafra/lemano/internal/targets"
)

const (
	// stateEnv names the folder with the lab's target files. A relative path
	// is taken from the repository root, as the Makefile takes it.
	stateEnv = "LEMANO_LAB_STATE"
	// defaultState is where lab/up.sh writes them.
	defaultState = "lab/.state"
)

// labHost is one host of the lab, as its target file describes it.
type labHost struct {
	name string
	// conn reaches the host. Its credential names a private copy of the lab's
	// key, with the file mode the connector demands.
	conn connector.Target
	// privilege is the target file's spec.connector.privilege: user for
	// the host the lab declares to run without sudo, root otherwise.
	privilege string
}

// partialWithoutSudo reports whether a pass on the host is partial: it
// has no sudo and its target file does not declare that it runs without
// root on purpose.
func (h labHost) partialWithoutSudo() bool {
	return !h.hasSudo() && h.privilege != targets.PrivilegeUser
}

// platform is what the tests expect to find on a lab host.
type platform struct {
	osID, versionPrefix string
	family              string
	// root is false on the host where the lemano account has no sudo.
	root bool
}

// platforms are keyed by target name, as lab/up.sh names them. A host with
// another name (the virtual machine, say) is tested for what every host
// must have.
var platforms = map[string]platform{
	"debian-12":        {osID: "debian", versionPrefix: "12", family: "debian", root: true},
	"debian-12-nosudo": {osID: "debian", versionPrefix: "12", family: "debian"},
	"debian-13":        {osID: "debian", versionPrefix: "13", family: "debian", root: true},
	"ubuntu-24-04":     {osID: "ubuntu", versionPrefix: "24.04", family: "debian", root: true},
	"ubuntu-26-04":     {osID: "ubuntu", versionPrefix: "26.04", family: "debian", root: true},
	"rocky-9":          {osID: "rocky", versionPrefix: "9", family: "rhel", root: true},
}

// hasSudo reports whether the lemano account may use sudo on the host. A
// host the table does not know is taken to allow it.
func (h labHost) hasSudo() bool {
	p, known := platforms[h.name]
	return !known || p.root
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
		t.Fatalf("locate the lab state %q: %v", dir, err)
	}
	if _, err := os.Stat(abs); errors.Is(err, fs.ErrNotExist) { //nolint:gosec // the folder the person running the tests names
		t.Skipf("no lab state in %s: start the lab with `make lab-up`", abs)
	}
	return abs
}

// labHosts loads the lab's target files, through the loader the engine
// uses, so the files are validated as well as read. Only the files directly
// in the state folder count: the virtual machine's folder lies inside it,
// and its target is for a run of its own.
func labHosts(t *testing.T) []labHost {
	t.Helper()
	dir := stateDir(t)
	files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		t.Fatalf("list the lab's target files in %s: %v", dir, err)
	}
	var hosts []labHost
	for _, file := range files {
		loaded, err := targets.Load(t.Context(), file)
		if err != nil {
			t.Fatalf("load the lab's target file %s: %v", file, err)
		}
		for _, tgt := range loaded {
			conn := tgt.ToConnector()
			conn.Credential = privateKeyCopy(t, conn.Credential)
			conn.Timeouts = connector.Timeouts{Connect: 20 * time.Second, Command: time.Minute, Pass: 3 * time.Minute}
			hosts = append(hosts, labHost{name: tgt.Name, conn: conn, privilege: tgt.Connector.Privilege})
			hostAddrs.Store(addrKey(conn.Host, conn.Port), tgt.Name)
		}
	}
	if len(hosts) == 0 {
		t.Skipf("no target files in %s: start the lab with `make lab-up`", dir)
	}
	return hosts
}

// pickHost returns the first of the preferred hosts that the lab has, or
// else the first host that has sudo when needSudo is set, or else the first
// host there is.
func pickHost(t *testing.T, needSudo bool, preferred ...string) labHost {
	t.Helper()
	hosts := labHosts(t)
	for _, name := range preferred {
		for _, h := range hosts {
			if h.name == name {
				return h
			}
		}
	}
	for _, h := range hosts {
		if !needSudo || h.hasSudo() {
			return h
		}
	}
	t.Skip("no lab host with sudo")
	return labHost{}
}

// hostAddrs maps the host and port of a lab host to its name, for the
// checks that a target file which names an address belongs to a host the
// test holds a lease on. The port is part of the key: the virtual machine
// is reached on the loopback address, as are the servers that tests start
// on other ports.
var hostAddrs sync.Map

// addrKey is the key of a host's address in hostAddrs.
func addrKey(host string, port int) string {
	return net.JoinHostPort(strings.ToLower(host), strconv.Itoa(port))
}

// containerAddrKey is the key of a container host, which listens on the
// default port.
func containerAddrKey(host string) string {
	return addrKey(host, connector.DefaultPort)
}

// needLeaseOnAddr fails the test if the address is that of a lab host the
// test holds no lease on. An address that is no lab host's is nobody's to
// lease.
func needLeaseOnAddr(t *testing.T, host string, port int) {
	t.Helper()
	if name, ok := hostAddrs.Load(addrKey(host, port)); ok {
		needLease(t, name.(string), false)
	}
}

// forEachHost runs fn as a parallel subtest for every lab host, under a
// shared lease on the subtest's host. Only tests that leave the hosts as
// they are use it.
func forEachHost(t *testing.T, fn func(t *testing.T, h labHost)) {
	t.Helper()
	for _, h := range labHosts(t) {
		t.Run(h.name, func(t *testing.T) {
			t.Parallel()
			lease(t, h.name)
			fn(t, h)
		})
	}
}

var (
	keyCopiesMu sync.Mutex
	keyCopies   = map[string]string{}
)

// privateKeyCopy copies the key file a credential reference names into the
// scratch folder with mode 0600 and returns a reference to the copy. The
// lab's key sits in a folder that Docker may have mounted from a system
// without Unix file modes, and the connector refuses keys that others can
// read.
func privateKeyCopy(t *testing.T, ref string) string {
	t.Helper()
	cred, err := connector.ParseCredential(ref)
	if err != nil || cred.Kind != connector.CredentialFile {
		t.Fatalf("a lab target must use a file: credential, got %q", ref)
	}
	keyCopiesMu.Lock()
	defer keyCopiesMu.Unlock()
	if path, ok := keyCopies[cred.Value]; ok {
		return connector.Credential{Kind: connector.CredentialFile, Value: path}.String()
	}
	data, err := os.ReadFile(cred.Value)
	if err != nil {
		t.Fatalf("read the lab's key: %v", err)
	}
	path := filepath.Join(scratchDir, fmt.Sprintf("lab-key-%d", len(keyCopies)))
	if err := os.WriteFile(path, data, 0o600); err != nil { //nolint:gosec // a file in the scratch folder this package made
		t.Fatalf("copy the lab's key: %v", err)
	}
	keyCopies[cred.Value] = path
	return connector.Credential{Kind: connector.CredentialFile, Value: path}.String()
}

// credentialPath is the file a file: credential reference names.
func credentialPath(t *testing.T, ref string) string {
	t.Helper()
	cred, err := connector.ParseCredential(ref)
	if err != nil || cred.Kind != connector.CredentialFile {
		t.Fatalf("want a file: credential, got %q", ref)
	}
	return cred.Value
}

// throwawayKey writes a new private key, one that no host accepts, into a
// file of the test's own and returns a file: reference to it. Targets that
// are never reached use it so that they still name a credential that loads.
func throwawayKey(t *testing.T) string {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate a key: %v", err)
	}
	block, err := gossh.MarshalPrivateKey(key, "")
	if err != nil {
		t.Fatalf("marshal the key: %v", err)
	}
	path := filepath.Join(t.TempDir(), "throwaway")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatalf("write the key: %v", err)
	}
	return connector.Credential{Kind: connector.CredentialFile, Value: path}.String()
}

// targetSpec describes a target file the test writes.
type targetSpec struct {
	name       string
	host       string
	port       int
	user       string
	credential string
	// connect is the connect timeout, for example "5s"; empty for the default.
	connect string
	// privilege is spec.connector.privilege; empty leaves it out.
	privilege string
	// interval is spec.discovery.interval, for example "30m"; empty leaves
	// it out.
	interval string
	// hostKeys is spec.connector.hostKey; empty leaves it out.
	hostKeys []string
}

// specOf describes how to reach a lab host, under its own name, as its
// target file declares it.
func specOf(h labHost) targetSpec {
	return targetSpec{name: h.name, host: h.conn.Host, port: h.conn.Port, user: h.conn.User, credential: h.conn.Credential, privilege: h.privilege}
}

// specWithInterval is specOf with spec.discovery.interval set.
func specWithInterval(h labHost, interval string) targetSpec {
	s := specOf(h)
	s.interval = interval
	return s
}

// writeTarget writes the target file for s into the test's targets folder,
// replacing the file of an earlier target with the same name.
func (e *env) writeTarget(s targetSpec) {
	e.t.Helper()
	needLeaseOnAddr(e.t, s.host, s.port)
	if s.user == "" {
		s.user = connector.DefaultUser
	}
	var b strings.Builder
	fmt.Fprintf(&b, "apiVersion: lemano.dev/v1alpha1\nkind: Target\nmetadata:\n  name: %s\nspec:\n  connector:\n    type: ssh\n", s.name)
	fmt.Fprintf(&b, "    host: %s\n    port: %d\n    user: %s\n    credential: %s\n", strconv.Quote(s.host), s.port, strconv.Quote(s.user), strconv.Quote(s.credential))
	if s.privilege != "" {
		fmt.Fprintf(&b, "    privilege: %s\n", s.privilege)
	}
	if s.connect != "" {
		fmt.Fprintf(&b, "    timeouts:\n      connect: %s\n", strconv.Quote(s.connect))
	}
	if len(s.hostKeys) > 0 {
		b.WriteString("    hostKey:\n")
		for _, k := range s.hostKeys {
			fmt.Fprintf(&b, "      - %s\n", strconv.Quote(k))
		}
	}
	if s.interval != "" {
		fmt.Fprintf(&b, "  discovery:\n    interval: %s\n", s.interval)
	}
	path := filepath.Join(e.targetsDir, s.name+".yaml")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		e.t.Fatalf("write the target file %s: %v", path, err)
	}
}

// addHost writes the target file of a lab host.
func (e *env) addHost(h labHost) {
	e.t.Helper()
	e.writeTarget(specOf(h))
}

// remote is a way to change and read a lab host over SSH with the lab's key,
// as a person with a shell on the host would. It never goes through lemano,
// so a test can change a host behind lemano's back.
type remote struct {
	host       labHost
	knownHosts string
}

// newRemote returns a remote with a known_hosts file of its own.
func newRemote(t *testing.T, h labHost) remote {
	t.Helper()
	needLease(t, h.name, false)
	return remote{host: h, knownHosts: filepath.Join(t.TempDir(), "known_hosts")}
}

// run runs a script on the host, with sudo when sudo is set, and returns
// what it wrote to standard output.
func (r remote) run(ctx context.Context, script string, sudo bool) (string, error) {
	c, err := ssh.New(ssh.Config{KnownHostsPath: r.knownHosts, AcceptNewHostKey: true})
	if err != nil {
		return "", fmt.Errorf("new SSH connector: %w", err)
	}
	s, err := c.Open(ctx, r.host.conn)
	if err != nil {
		return "", fmt.Errorf("open %s at %s: %w", r.host.name, r.host.conn.Address(), err)
	}
	defer func() { _ = s.Close() }()
	mode := connector.SudoNever
	if sudo {
		mode = connector.SudoRequired
	}
	var out bytes.Buffer
	res, err := s.Run(ctx, connector.Request{Script: []byte("set -eu\n" + script), Sudo: mode, Stdout: &out})
	if err != nil {
		return "", fmt.Errorf("run on %s: %w", r.host.name, err)
	}
	if res.ExitStatus != 0 {
		return "", fmt.Errorf("script on %s exited with status %d; stderr: %q", r.host.name, res.ExitStatus, res.Stderr)
	}
	return out.String(), nil
}

// must runs a script on the host and fails the test if it does not succeed.
func (r remote) must(t *testing.T, script string, sudo bool) string {
	t.Helper()
	out, err := r.run(t.Context(), script, sudo)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// restore runs a script as root when the test ends, to put back what the
// test changed. The test's own context is already cancelled by then, so it
// has a deadline of its own. A host that cannot be restored is a failure:
// the tests after this one would run against a changed host.
func (r remote) restore(t *testing.T, script string) {
	t.Helper()
	needLease(t, r.host.name, true)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := r.run(ctx, script, true); err != nil {
			t.Errorf("restore %s: %v", r.host.name, err)
		}
	})
}

// read returns the contents of a file on the host, without its final
// newline.
func (r remote) read(t *testing.T, path string) string {
	t.Helper()
	return strings.TrimSpace(r.must(t, "cat "+path, false))
}

// randomHex returns n random bytes written as lower-case hex.
func randomHex(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("read random bytes: %v", err)
	}
	return hex.EncodeToString(b)
}
