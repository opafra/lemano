// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/connector/ssh"
)

// connection is how a target was reached, as discover and target show give
// it.
type connection struct {
	SSHConfig       string            `json:"sshConfig"`
	SSHConfigReason string            `json:"sshConfigReason"`
	Host            string            `json:"host"`
	Port            int               `json:"port"`
	User            string            `json:"user"`
	IdentityFiles   []string          `json:"identityFiles"`
	Jumps           []string          `json:"jumps"`
	ProxyCommand    bool              `json:"proxyCommand"`
	Password        string            `json:"password"`
	SudoPassword    string            `json:"sudoPassword"`
	Sources         map[string]string `json:"sources"`
}

// requireOpenSSH skips a test that needs the ssh client where it runs.
func requireOpenSSH(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no OpenSSH client on PATH")
	}
}

// jumpLab is the bastion and the host behind it, which lab/up.sh starts
// for these tests, and a private copy of the lab's key.
type jumpLab struct {
	bastion, behind string // addresses
	key             string // path of the key file
}

func newJumpLab(t *testing.T) jumpLab {
	t.Helper()
	dir := stateDir(t)
	f, err := os.Open(filepath.Join(dir, "jump", "addresses")) //nolint:gosec // the lab state the person running the tests names
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("the lab has no bastion: restart it with `make lab-up`")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var j jumpLab
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		name, addr, _ := strings.Cut(sc.Text(), "=")
		switch name {
		case "bastion":
			j.bastion = addr
		case "behind-bastion":
			j.behind = addr
		}
	}
	if j.bastion == "" || j.behind == "" {
		t.Fatalf("lab/.state/jump/addresses lacks an address: %+v", j)
	}
	j.key = credentialPath(t, privateKeyCopy(t, "file:"+filepath.Join(dir, "id_ed25519")))
	return j
}

// writeSSHConfig writes the test's ssh configuration.
func (e *env) writeSSHConfig(content string) {
	e.t.Helper()
	if err := os.WriteFile(e.sshConfigPath(), []byte(content), 0o600); err != nil {
		e.t.Fatalf("write the ssh configuration: %v", err)
	}
}

// writeRawTarget writes a target file with only a name and a host, plus
// extra connector lines: everything else is left to the ssh configuration.
func (e *env) writeRawTarget(name, host string, extra ...string) {
	e.t.Helper()
	port := connector.DefaultPort
	for _, l := range extra {
		if v, ok := strings.CutPrefix(l, "port: "); ok {
			if n, err := strconv.Atoi(v); err == nil {
				port = n
			}
		}
	}
	needLeaseOnAddr(e.t, host, port)
	doc := fmt.Sprintf("apiVersion: lemano.dev/v1alpha1\nkind: Target\nmetadata:\n  name: %s\nspec:\n  connector:\n    type: ssh\n    host: %s\n", name, host)
	for _, l := range extra {
		doc += "    " + l + "\n"
	}
	if err := os.WriteFile(filepath.Join(e.targetsDir, name+".yaml"), []byte(doc), 0o600); err != nil {
		e.t.Fatalf("write the target file: %v", err)
	}
}

// knownHostsHas reports whether the known_hosts file pins a key for addr.
func (e *env) knownHostsHas(addr string) bool {
	e.t.Helper()
	b, err := os.ReadFile(e.knownHostsPath())
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if host, _, ok := strings.Cut(line, " "); ok && host == knownhosts.Normalize(addr) {
			return true
		}
	}
	return false
}

// plantKey replaces the key pinned for addr with a new one, as if the host
// had changed its key since, and returns the new key's fingerprint.
func (e *env) plantKey(addr string) string {
	e.t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		e.t.Fatal(err)
	}
	planted, err := gossh.NewPublicKey(pub)
	if err != nil {
		e.t.Fatal(err)
	}
	b, err := os.ReadFile(e.knownHostsPath())
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if host, _, _ := strings.Cut(line, " "); host != knownhosts.Normalize(addr) {
			out = append(out, line)
		}
	}
	out = append(out, knownhosts.Line([]string{addr}, planted))
	if err := os.WriteFile(e.knownHostsPath(), []byte(strings.Join(out, "\n")+"\n"), 0o600); err != nil { //nolint:gosec // the test's own known_hosts
		e.t.Fatal(err)
	}
	return gossh.FingerprintSHA256(planted)
}

// TestSSHConfigAlias checks that a target whose host is an alias
// of the ssh configuration is reached with its HostName, User,
// Port and IdentityFile, and a value the target file states wins.
func TestSSHConfigAlias(t *testing.T) {
	t.Parallel()
	requireOpenSSH(t)
	h := pickHost(t, false, "debian-12")
	lease(t, h.name)
	key := credentialPath(t, h.conn.Credential)
	e := newEnv(t)
	e.initStore()
	e.writeSSHConfig(fmt.Sprintf(`Host lab-alias
  HostName %s
  User lemano
  Port %d
  IdentityFile %s
  IdentitiesOnly yes

Host lab-wrong-user
  HostName %s
  User nobody-here
  Port %d
  IdentityFile %s
`, h.conn.Host, h.conn.Port, key, h.conn.Host, h.conn.Port, key))
	e.writeRawTarget("alias", "lab-alias")
	e.writeRawTarget("stated", "lab-wrong-user", "user: lemano")

	res := e.discover(0, "alias", "--accept-new-host-key")
	c := res.Connection
	if c == nil || c.SSHConfig != "read" || c.Host != h.conn.Host || c.User != "lemano" || c.Port != h.conn.Port {
		t.Fatalf("connection = %+v, want %s as lemano from the ssh configuration", c, h.conn.Host)
	}
	if c.Sources["host"] != "sshConfig" || c.Sources["user"] != "sshConfig" || len(c.IdentityFiles) != 1 || c.IdentityFiles[0] != key {
		t.Errorf("connection = %+v", c)
	}
	// The key is pinned under the address connected to.
	if !e.knownHostsHas(h.conn.Address()) {
		t.Errorf("no key pinned for %s:\n%s", h.conn.Address(), readFile(t, e.knownHostsPath()))
	}
	human := e.expect(0, "target", "show", "alias")
	if !strings.Contains(human.Stdout, "connection: user lemano (ssh config), host "+h.conn.Host+" (ssh config)") {
		t.Errorf("target show does not say where the settings came from:\n%s", human.Stdout)
	}

	stated := e.discover(0, "stated")
	if stated.Connection.User != "lemano" || stated.Connection.Sources["user"] != "target" {
		t.Errorf("the target file's user did not win: %+v", stated.Connection)
	}
}

// TestSSHConfigMatchAndInclude checks against a real host that the
// settings come from an Include and a Match final block, as ssh
// applies them.
func TestSSHConfigMatchAndInclude(t *testing.T) {
	t.Parallel()
	requireOpenSSH(t)
	h := pickHost(t, false, "debian-13")
	lease(t, h.name)
	key := credentialPath(t, h.conn.Credential)
	e := newEnv(t)
	e.initStore()
	inc := filepath.Join(e.sshDir(), "conf.d")
	if err := os.Mkdir(inc, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inc, "lab.conf"), []byte("Host lab-inc\n  HostName "+h.conn.Host+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The user and the key only apply once HostName has made the host
	// the lab's address, in the final pass.
	e.writeSSHConfig(fmt.Sprintf("Include %s/*.conf\n\nMatch final host %s\n  User lemano\n  Port %d\n  IdentityFile %s\n", inc, h.conn.Host, h.conn.Port, key))
	e.writeRawTarget("inc", "lab-inc")

	res := e.discover(0, "inc", "--accept-new-host-key")
	if c := res.Connection; c == nil || c.Host != h.conn.Host || c.User != "lemano" || len(c.IdentityFiles) != 1 {
		t.Errorf("connection = %+v", c)
	}
}

// TestJumpHostFromSSHConfig covers jump hosts from the ssh
// configuration: the host behind the bastion is reached through it,
// the bastion's key is pinned, refused while unknown, always refused
// when changed, and re-pinned with --jump.
func TestJumpHostFromSSHConfig(t *testing.T) {
	t.Parallel()
	requireOpenSSH(t)
	j := newJumpLab(t)
	e := newEnv(t)
	e.initStore()
	e.writeSSHConfig(fmt.Sprintf(`Host lab-bastion
  HostName %[1]s
  User lemano
  IdentityFile %[3]s

Host lab-behind
  HostName %[2]s
  User lemano
  IdentityFile %[3]s
  ProxyJump lab-bastion
`, j.bastion, j.behind, j.key))
	e.writeRawTarget("behind", "lab-behind")
	bastion := j.bastion + ":22"

	// The host is not reachable but through the bastion.
	e.writeRawTarget("direct", j.behind, "sshConfig: false", "user: lemano", "credential: file:"+j.key, "timeouts: { connect: 3s }")
	e.discover(3, "direct", "--accept-new-host-key")

	unknown := e.discover(4, "behind")
	if unknown.Error == nil || unknown.Error.Reason != "HostKeyUnknown" || unknown.Error.JumpHost != bastion {
		t.Fatalf("error = %+v, want the bastion's key unknown", unknown.Error)
	}
	human := e.expect(4, "discover", "behind", "-f", e.targetsDir)
	if !strings.Contains(human.Stderr, "jump host "+bastion) || !strings.Contains(human.Stderr, "--accept-new-host-key") {
		t.Errorf("stderr should name the jump host and the flag:\n%s", human.Stderr)
	}
	if e.knownHostsHas(bastion) {
		t.Error("the bastion's key was pinned without --accept-new-host-key")
	}

	ok := e.discover(0, "behind", "--accept-new-host-key")
	if c := ok.Connection; c == nil || c.Host != j.behind || len(c.Jumps) != 1 || c.Jumps[0] != "lemano@"+bastion || c.Sources["proxyJump"] != "sshConfig" {
		t.Errorf("connection = %+v", ok.Connection)
	}
	if !e.knownHostsHas(bastion) || !e.knownHostsHas(j.behind+":22") {
		t.Errorf("both keys should be pinned:\n%s", readFile(t, e.knownHostsPath()))
	}

	// A changed bastion key is refused, even with --accept-new-host-key.
	planted := e.plantKey(bastion)
	var presented string
	for _, flags := range [][]string{nil, {"--accept-new-host-key"}} {
		res := e.discover(4, "behind", flags...)
		if res.Error == nil || res.Error.Reason != "HostKeyChanged" || res.Error.JumpHost != bastion || res.Error.HostKey == nil {
			t.Fatalf("flags %v: error = %+v, want the bastion's key changed", flags, res.Error)
		}
		presented = res.Error.HostKey.Fingerprint
	}
	human = e.expect(4, "discover", "behind", "-f", e.targetsDir)
	rekey := "lemano target rekey behind --jump " + bastion + " --fingerprint " + presented
	if !strings.Contains(human.Stderr, rekey) || !strings.Contains(human.Stderr, planted) {
		t.Errorf("stderr should show the pinned key and %q:\n%s", rekey, human.Stderr)
	}
	if !e.target("behind").Status.hasCondition("HostKeyChanged") {
		t.Error("no HostKeyChanged condition after the refusals")
	}

	// The wrong fingerprint is refused; the bastion's own re-pins it.
	e.expect(4, "target", "rekey", "behind", "--jump", bastion, "--fingerprint", planted)
	out := e.expect(0, "target", "rekey", "behind", "--jump", j.bastion, "--fingerprint", presented)
	if !strings.Contains(out.Stdout, "for jump host "+bastion+" of behind") {
		t.Errorf("rekey output:\n%s", out.Stdout)
	}
	e.discover(0, "behind")
}

// TestProxyCommandFromSSHConfig covers a proxy command from the
// ssh configuration: the host behind the bastion is reached through
// "ssh -W", and a failing command gives its exit status and standard
// error, never the command.
func TestProxyCommandFromSSHConfig(t *testing.T) {
	t.Parallel()
	requireOpenSSH(t)
	j := newJumpLab(t)
	e := newEnv(t)
	e.initStore()
	const marker = "PROXY-COMMAND-LINE-0f7d"
	e.writeSSHConfig(fmt.Sprintf(`Host lab-proxied
  HostName %[2]s
  User lemano
  IdentityFile %[3]s
  ProxyCommand ssh -F none -i %[3]s -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -W %%h:%%p lemano@%[1]s

Host lab-broken
  HostName %[2]s
  User lemano
  IdentityFile %[3]s
  ProxyCommand sh -c 'echo the proxy broke >&2; exit 7' %[4]s
`, j.bastion, j.behind, j.key, marker))
	e.writeRawTarget("proxied", "lab-proxied")
	e.writeRawTarget("broken", "lab-broken")

	res := e.discover(0, "proxied", "--accept-new-host-key")
	if c := res.Connection; c == nil || !c.ProxyCommand || c.Host != j.behind || c.Sources["proxyCommand"] != "sshConfig" {
		t.Errorf("connection = %+v", res.Connection)
	}
	if !e.knownHostsHas(j.behind + ":22") {
		t.Errorf("the host's key is not pinned under its address:\n%s", readFile(t, e.knownHostsPath()))
	}

	broken := e.discover(3, "broken", "--accept-new-host-key")
	if broken.Error == nil || !strings.Contains(broken.Error.Message, "exited with status 7") || !strings.Contains(broken.Error.Message, "the proxy broke") {
		t.Errorf("error = %+v, want the exit status and standard error", broken.Error)
	}
	e.expect(0, "target", "show", "proxied")
	if strings.Contains(e.allOutput(), marker) || strings.Contains(e.allOutput(), "-o BatchMode") {
		t.Error("a proxy command line appeared in the output")
	}
}

// TestSSHConfigCannotWeakenHostKeys checks that settings of the ssh
// configuration about host keys change nothing.
func TestSSHConfigCannotWeakenHostKeys(t *testing.T) {
	t.Parallel()
	requireOpenSSH(t)
	h := pickHost(t, false, "ubuntu-24-04", "debian-12")
	lease(t, h.name)
	key := credentialPath(t, h.conn.Credential)
	e := newEnv(t)
	e.initStore()
	e.writeSSHConfig(fmt.Sprintf(`Host lab-weak
  HostName %s
  User lemano
  Port %d
  IdentityFile %s
  StrictHostKeyChecking no
  UserKnownHostsFile /dev/null
  GlobalKnownHostsFile /dev/null
  HostKeyAlias somewhere-else
  UpdateHostKeys yes
  VerifyHostKeyDNS yes
`, h.conn.Host, h.conn.Port, key))
	e.writeRawTarget("weak", "lab-weak")

	if res := e.discover(4, "weak"); res.Error == nil || res.Error.Reason != "HostKeyUnknown" {
		t.Fatalf("error = %+v, want an unknown key refused", res.Error)
	}
	e.discover(0, "weak", "--accept-new-host-key")
	if !e.knownHostsHas(h.conn.Address()) {
		t.Errorf("the key is not pinned under the host's own address:\n%s", readFile(t, e.knownHostsPath()))
	}
	e.plantKey(h.conn.Address())
	if res := e.discover(4, "weak", "--accept-new-host-key"); res.Error == nil || res.Error.Reason != "HostKeyChanged" {
		t.Errorf("error = %+v, want a changed key refused", res.Error)
	}
}

// TestWithoutSSHConfig checks that without OpenSSH a target works
// from its own file and Lemano says, once, that the configuration
// was not read; with resolution turned off, it is not read at all
// (a Match exec block would leave a trace).
func TestWithoutSSHConfig(t *testing.T) {
	t.Parallel()
	requireOpenSSH(t)
	var hosts []labHost
	for _, h := range labHosts(t) {
		if h.hasSudo() {
			hosts = append(hosts, h)
		}
	}
	if len(hosts) == 0 {
		t.Skip("no lab host with sudo")
	}
	var used []string
	for _, h := range hosts[:min(2, len(hosts))] {
		used = append(used, h.name)
	}
	lease(t, used...)
	e := newEnv(t)
	e.initStore()
	trace := filepath.Join(e.home, "match-exec-ran")
	e.writeSSHConfig(fmt.Sprintf("Match exec \"touch %s\"\n  User nobody-here\n", trace))
	var names []string
	for _, h := range hosts[:min(2, len(hosts))] {
		e.addHost(h)
		names = append(names, h.name)
	}

	// No ssh on PATH: the lemano binary needs nothing else.
	noSSH := t.TempDir()
	r := e.runWith([]string{"PATH=" + noSSH}, append([]string{"discover", "-f", e.targetsDir, "--accept-new-host-key"}, names...)...)
	if r.Code != 0 && r.Code != 7 {
		t.Fatalf("discover without ssh: exit %d\n%s", r.Code, r.output())
	}
	if n := strings.Count(r.Stderr, "your ssh configuration was not read (the ssh client was not found on PATH)"); n != 1 {
		t.Errorf("the note appears %d times, want once:\n%s", n, r.Stderr)
	}
	got := e.expect(0, "target", "show", names[0])
	if !strings.Contains(got.Stdout, "ssh config: not read: the ssh client was not found on PATH") {
		t.Errorf("target show does not say the configuration was not read:\n%s", got.Stdout)
	}

	// Turned off for the run, and for one target: nothing runs.
	e.expect(0, "--ssh-config", "none", "discover", "-f", e.targetsDir, names[0])
	if _, err := os.Stat(trace); err == nil {
		t.Fatal("the ssh configuration was read with --ssh-config none")
	}
	off := e.target(names[0]).Status.Connection
	if off == nil || off.SSHConfig != "off" {
		t.Errorf("connection = %+v, want the configuration off", off)
	}
	e.writeRawTarget("own-only", hosts[0].conn.Host, "sshConfig: false", "user: lemano", "port: "+strconv.Itoa(hosts[0].conn.Port),
		"credential: file:"+credentialPath(t, hosts[0].conn.Credential))
	e.expect(0, "discover", "own-only", "-f", e.targetsDir, "--accept-new-host-key")
	if _, err := os.Stat(trace); err == nil {
		t.Fatal("the ssh configuration was read for a target with sshConfig: false")
	}

	// And on, it is read: the Match exec block runs (and its User loses
	// to the target file's).
	e.expect(0, "discover", names[0], "-f", e.targetsDir)
	if _, err := os.Stat(trace); err != nil {
		t.Errorf("the ssh configuration was not read with resolution on: %v", err)
	}
}

// TestConnectorProxyFields reaches the host behind the bastion with the
// connector's own ProxyJump and ProxyCommand fields, the ones a target
// file's spec.connector.proxyJump and proxyCommand fill, without any ssh
// configuration: the bastion takes the target's key.
func TestConnectorProxyFields(t *testing.T) {
	t.Parallel()
	j := newJumpLab(t)
	for name, mod := range map[string]func(*connector.Target){
		"proxyJump": func(c *connector.Target) { c.ProxyJump = "lemano@" + j.bastion },
		"proxyCommand": func(c *connector.Target) {
			c.ProxyCommand = "ssh -F none -i " + j.key + " -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -W %h:%p lemano@" + j.bastion
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if name == "proxyCommand" {
				requireOpenSSH(t) // the command is ssh -W
			}
			tgt := connector.Target{Name: "behind", Host: j.behind, User: "lemano", Credential: "file:" + j.key,
				Timeouts: connector.Timeouts{Connect: 20 * time.Second}}
			mod(&tgt)
			c, err := ssh.New(ssh.Config{KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"), AcceptNewHostKey: true})
			if err != nil {
				t.Fatal(err)
			}
			s, err := c.Open(t.Context(), tgt)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			defer func() { _ = s.Close() }()
			var out strings.Builder
			res, err := s.Run(t.Context(), connector.Request{Script: []byte("hostname\n"), Stdout: &out, Sudo: connector.SudoNever})
			if err != nil || res.ExitStatus != 0 || strings.TrimSpace(out.String()) != "behind-bastion" {
				t.Errorf("hostname = %q, %+v, %v; want behind-bastion", out.String(), res, err)
			}
		})
	}
}

// TestProxyFieldsFromTargetFile reaches the host behind the bastion with a
// jump host and with a proxy command declared in the target file itself,
// with the ssh configuration off.
func TestProxyFieldsFromTargetFile(t *testing.T) {
	t.Parallel()
	j := newJumpLab(t)
	e := newEnv(t)
	e.initStore()
	bastion := j.bastion + ":22"
	e.writeRawTarget("via-jump", j.behind, "sshConfig: false", "user: lemano", "credential: file:"+j.key,
		"proxyJump: lemano@"+j.bastion)
	ok := e.discover(0, "via-jump", "--accept-new-host-key")
	if c := ok.Connection; c == nil || len(c.Jumps) != 1 || c.Jumps[0] != "lemano@"+bastion {
		t.Errorf("connection = %+v, want one jump host lemano@%s", ok.Connection, bastion)
	}
	if !e.knownHostsHas(bastion) || !e.knownHostsHas(j.behind+":22") {
		t.Errorf("both keys should be pinned:\n%s", readFile(t, e.knownHostsPath()))
	}

	requireOpenSSH(t) // the proxy command is ssh -W
	const marker = "lemano-e2e-proxy-marker"
	cmdLine := "ssh -F none -i " + j.key + " -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o SetEnv=M=" + marker + " -W %h:%p lemano@" + j.bastion
	e.writeRawTarget("via-proxy", j.behind, "sshConfig: false", "user: lemano", "credential: file:"+j.key,
		"proxyCommand: '"+cmdLine+"'")
	ok = e.discover(0, "via-proxy", "--accept-new-host-key")
	if c := ok.Connection; c == nil || !c.ProxyCommand {
		t.Errorf("connection = %+v, want the proxy command used", ok.Connection)
	}
	if strings.Contains(storeText(t, e), marker) {
		t.Errorf("the store holds the proxy command")
	}
}

// runWith runs the binary with extra environment entries for this run.
func (e *env) runWith(vars []string, args ...string) result {
	e.t.Helper()
	saved := e.vars
	e.vars = append(append([]string(nil), saved...), vars...)
	defer func() { e.vars = saved }()
	return e.run(args...)
}
