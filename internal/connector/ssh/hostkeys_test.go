// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ssh

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // builds a hashed known_hosts entry, which OpenSSH defines with HMAC-SHA1
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/opafra/lemano/internal/connector"
)

func fingerprint(s gossh.Signer) string { return gossh.FingerprintSHA256(s.PublicKey()) }

// pinLine is the known_hosts line pinning key for the server's address.
func pinLine(srv *testServer, key gossh.Signer) string {
	return knownhosts.Line([]string{fmt.Sprintf("127.0.0.1:%d", srv.port())}, key.PublicKey()) + "\n"
}

func writeKnownHosts(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // the test reads files it created in its temporary directory
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestUnknownHostKeyRefused(t *testing.T) {
	srv := startServer(t, serverOptions{})
	c := newTestConnector(t, Config{})
	_, err := c.Open(context.Background(), srv.target("file:"+writeKeyFile(t, keys().clientPEM, 0o600)))
	var ue *connector.UnknownHostKeyError
	if !errors.As(err, &ue) {
		t.Fatalf("Open error = %v, want UnknownHostKeyError", err)
	}
	if ue.Presented.Fingerprint != fingerprint(keys().hostA) {
		t.Errorf("fingerprint = %s, want %s", ue.Presented.Fingerprint, fingerprint(keys().hostA))
	}
	if !strings.Contains(err.Error(), fingerprint(keys().hostA)) {
		t.Errorf("message %q does not show the fingerprint", err)
	}
	if _, err := os.Stat(c.knownHosts); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("known hosts file was created for a refused key")
	}
}

func TestAcceptNewHostKeyPins(t *testing.T) {
	srv := startServer(t, serverOptions{})
	cred := "file:" + writeKeyFile(t, keys().clientPEM, 0o600)
	c := newTestConnector(t, Config{AcceptNewHostKey: true})
	s, err := c.Open(context.Background(), srv.target(cred))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	hk := s.HostKey()
	_ = s.Close()
	if !hk.NewlyPinned || hk.Fingerprint != fingerprint(keys().hostA) || hk.Type != gossh.KeyAlgoED25519 {
		t.Errorf("HostKey() = %+v, want hostA newly pinned", hk)
	}
	if got, want := readFile(t, c.knownHosts), pinLine(srv, keys().hostA); got != want {
		t.Errorf("known hosts = %q, want %q", got, want)
	}
	if runtime.GOOS != "windows" {
		for path, want := range map[string]os.FileMode{c.knownHosts: 0o600, filepath.Dir(c.knownHosts): 0o700} {
			fi, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != want {
				t.Errorf("%s mode = %v, want %v", path, fi.Mode().Perm(), want)
			}
		}
	}

	// Without accept-new, the pinned key is now accepted.
	strict := newTestConnector(t, Config{KnownHostsPath: c.knownHosts})
	s, err = strict.Open(context.Background(), srv.target(cred))
	if err != nil {
		t.Fatalf("Open with the pinned key: %v", err)
	}
	defer func() { _ = s.Close() }()
	if s.HostKey().NewlyPinned {
		t.Error("an already pinned key reported as newly pinned")
	}
}

// A file whose last line lacks a newline still gets a separate line.
func TestAcceptNewAppendsOnItsOwnLine(t *testing.T) {
	srv := startServer(t, serverOptions{})
	other := strings.TrimSuffix(knownhosts.Line([]string{"other.example"}, keys().hostB.PublicKey()), "\n")
	path := writeKnownHosts(t, other)
	c := newTestConnector(t, Config{KnownHostsPath: path, AcceptNewHostKey: true})
	s, err := c.Open(context.Background(), srv.target("file:"+writeKeyFile(t, keys().clientPEM, 0o600)))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	_ = s.Close()
	if got, want := readFile(t, path), other+"\n"+pinLine(srv, keys().hostA); got != want {
		t.Errorf("known hosts = %q, want %q", got, want)
	}
}

func TestChangedHostKeyRefused(t *testing.T) {
	tests := []struct {
		name       string
		serverKeys []gossh.Signer
		pinned     gossh.Signer
	}{
		{name: "same type", serverKeys: []gossh.Signer{keys().hostA}, pinned: keys().hostB},
		// The host no longer has a key of the pinned type and offers
		// another one: still a changed key, not a new one.
		{name: "other type", serverKeys: []gossh.Signer{keys().hostA}, pinned: keys().hostECDSA},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, serverOptions{hostKeys: tt.serverKeys})
			content := pinLine(srv, tt.pinned)
			path := writeKnownHosts(t, content)
			// accept-new never accepts a changed key.
			c := newTestConnector(t, Config{KnownHostsPath: path, AcceptNewHostKey: true})
			_, err := c.Open(context.Background(), srv.target("file:"+writeKeyFile(t, keys().clientPEM, 0o600)))
			var ce *connector.ChangedHostKeyError
			if !errors.As(err, &ce) {
				t.Fatalf("Open error = %v, want ChangedHostKeyError", err)
			}
			if len(ce.Pinned) != 1 || ce.Pinned[0].Fingerprint != fingerprint(tt.pinned) {
				t.Errorf("pinned = %+v, want %s", ce.Pinned, fingerprint(tt.pinned))
			}
			if ce.Presented.Fingerprint != fingerprint(keys().hostA) {
				t.Errorf("presented = %s, want %s", ce.Presented.Fingerprint, fingerprint(keys().hostA))
			}
			for _, fp := range []string{fingerprint(tt.pinned), fingerprint(keys().hostA)} {
				if !strings.Contains(err.Error(), fp) {
					t.Errorf("message %q lacks %s", err, fp)
				}
			}
			if got := readFile(t, path); got != content {
				t.Errorf("known hosts changed to %q", got)
			}
		})
	}
}

// A host with several keys presents the pinned one.
func TestPinnedKeyTypePreferred(t *testing.T) {
	srv := startServer(t, serverOptions{hostKeys: []gossh.Signer{keys().hostA, keys().hostECDSA}})
	path := writeKnownHosts(t, pinLine(srv, keys().hostECDSA))
	c := newTestConnector(t, Config{KnownHostsPath: path})
	s, err := c.Open(context.Background(), srv.target("file:"+writeKeyFile(t, keys().clientPEM, 0o600)))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close() }()
	if got := s.HostKey().Fingerprint; got != fingerprint(keys().hostECDSA) {
		t.Errorf("presented %s, want the pinned ECDSA key %s", got, fingerprint(keys().hostECDSA))
	}
}

func TestRevokedHostKeyRefused(t *testing.T) {
	srv := startServer(t, serverOptions{})
	revoked := "@revoked * " + strings.TrimSpace(string(gossh.MarshalAuthorizedKey(keys().hostA.PublicKey()))) + "\n"
	path := writeKnownHosts(t, revoked)
	c := newTestConnector(t, Config{KnownHostsPath: path, AcceptNewHostKey: true})
	_, err := c.Open(context.Background(), srv.target("file:"+writeKeyFile(t, keys().clientPEM, 0o600)))
	if err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("Open error = %v, want a revoked key error", err)
	}
	if got := readFile(t, path); got != revoked {
		t.Errorf("known hosts changed to %q", got)
	}
}

func TestRekey(t *testing.T) {
	srv := startServer(t, serverOptions{})
	cred := "file:" + writeKeyFile(t, keys().clientPEM, 0o600)
	old := pinLine(srv, keys().hostB)
	path := writeKnownHosts(t, old)
	c := newTestConnector(t, Config{KnownHostsPath: path})

	sum := sha256.Sum256([]byte("some other key"))
	unrelated := "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
	for _, fp := range []string{fingerprint(keys().hostB), unrelated} {
		_, err := c.Rekey(context.Background(), srv.target(cred), fp)
		if !errors.Is(err, ErrFingerprintMismatch) {
			t.Fatalf("Rekey(%s) = %v, want ErrFingerprintMismatch", fp, err)
		}
		if !strings.Contains(err.Error(), fingerprint(keys().hostA)) {
			t.Errorf("message %q does not show the presented key", err)
		}
		if got := readFile(t, path); got != old {
			t.Fatalf("known hosts changed by a refused rekey: %q", got)
		}
	}
	for _, fp := range []string{"", "SHA256:", "SHA256:not base64!", "MD5:aa:bb", strings.TrimPrefix(fingerprint(keys().hostA), "SHA256:")} {
		if _, err := c.Rekey(context.Background(), srv.target(cred), fp); err == nil || errors.Is(err, ErrFingerprintMismatch) {
			t.Errorf("Rekey(%q) = %v, want a format error", fp, err)
		}
	}

	hk, err := c.Rekey(context.Background(), srv.target(cred), fingerprint(keys().hostA))
	if err != nil {
		t.Fatalf("Rekey with the exact fingerprint: %v", err)
	}
	if hk.Fingerprint != fingerprint(keys().hostA) || !hk.NewlyPinned {
		t.Errorf("Rekey = %+v", hk)
	}
	if got, want := readFile(t, path), pinLine(srv, keys().hostA); got != want {
		t.Errorf("known hosts = %q, want %q", got, want)
	}
	s, err := c.Open(context.Background(), srv.target(cred))
	if err != nil {
		t.Fatalf("Open after rekey: %v", err)
	}
	_ = s.Close()
}

// Rekey can pin any of the host's keys, whichever the operator names.
func TestRekeyChoosesKeyByFingerprint(t *testing.T) {
	srv := startServer(t, serverOptions{hostKeys: []gossh.Signer{keys().hostA, keys().hostECDSA}})
	cred := "file:" + writeKeyFile(t, keys().clientPEM, 0o600)
	c := newTestConnector(t, Config{}) // no known hosts file yet
	if _, err := c.Rekey(context.Background(), srv.target(cred), fingerprint(keys().hostECDSA)); err != nil {
		t.Fatalf("Rekey: %v", err)
	}
	if got, want := readFile(t, c.knownHosts), pinLine(srv, keys().hostECDSA); got != want {
		t.Errorf("known hosts = %q, want %q", got, want)
	}
	s, err := c.Open(context.Background(), srv.target(cred))
	if err != nil {
		t.Fatalf("Open after rekey: %v", err)
	}
	defer func() { _ = s.Close() }()
	if got := s.HostKey().Fingerprint; got != fingerprint(keys().hostECDSA) {
		t.Errorf("presented %s, want %s", got, fingerprint(keys().hostECDSA))
	}
}

func TestRekeyUnreachable(t *testing.T) {
	c := newTestConnector(t, Config{})
	tgt := connector.Target{Name: "closed", Host: "127.0.0.1", Port: closedPort(t)}
	if _, err := c.Rekey(context.Background(), tgt, fingerprint(keys().hostA)); !errors.Is(err, connector.ErrUnreachable) {
		t.Fatalf("Rekey = %v, want ErrUnreachable", err)
	}
}

func hashedEntry(host string) string {
	salt := make([]byte, 20)
	if _, err := rand.Read(salt); err != nil {
		panic(err)
	}
	mac := hmac.New(sha1.New, salt)
	mac.Write([]byte(host))
	return "|1|" + base64.StdEncoding.EncodeToString(salt) + "|" + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func TestRemoveHost(t *testing.T) {
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	hashed := hashedEntry("[127.0.0.1]:2222")
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "plain line", in: "[127.0.0.1]:2222 " + key + "\nother " + key + "\n", want: "other " + key + "\n"},
		{name: "host list", in: "a,[127.0.0.1]:2222,b " + key + "\n", want: "a,b " + key + "\n"},
		{name: "hashed", in: hashed + " " + key + "\n", want: ""},
		{name: "hashed other host", in: hashedEntry("10.0.0.1") + " " + key + "\n", want: "keep"},
		{name: "default port is another host", in: "127.0.0.1 " + key + "\n", want: "keep"},
		{name: "comments, markers and wildcards kept",
			in:   "# pinned by hand\n@revoked [127.0.0.1]:2222 " + key + "\n*.lan " + key + "\n\n",
			want: "keep"},
		{name: "no trailing newline", in: "[127.0.0.1]:2222 " + key, want: ""},
		{name: "empty", in: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := tt.want
			if want == "keep" {
				want = tt.in
			}
			if got := string(removeHost([]byte(tt.in), "127.0.0.1:2222")); got != want {
				t.Errorf("removeHost = %q, want %q", got, want)
			}
		})
	}
}

func TestHostKeyAlgorithms(t *testing.T) {
	all := defaultHostKeyAlgorithms()
	tests := []struct {
		name   string
		pinned []string
		want   []string
	}{
		{name: "none pinned", want: all},
		{name: "ecdsa first", pinned: []string{gossh.KeyAlgoECDSA256},
			want: []string{gossh.KeyAlgoECDSA256, gossh.KeyAlgoED25519, gossh.KeyAlgoECDSA384, gossh.KeyAlgoECDSA521, gossh.KeyAlgoRSASHA512, gossh.KeyAlgoRSASHA256}},
		{name: "rsa uses sha-2", pinned: []string{gossh.KeyAlgoRSA},
			want: []string{gossh.KeyAlgoRSASHA512, gossh.KeyAlgoRSASHA256, gossh.KeyAlgoED25519, gossh.KeyAlgoECDSA256, gossh.KeyAlgoECDSA384, gossh.KeyAlgoECDSA521}},
		{name: "unsupported type not offered", pinned: []string{"ssh-dss"}, want: all},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var pinned []connector.HostKey
			for _, p := range tt.pinned {
				pinned = append(pinned, connector.HostKey{Type: p})
			}
			if got := hostKeyAlgorithms(pinned); !slices.Equal(got, tt.want) {
				t.Errorf("hostKeyAlgorithms = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDefaultKnownHostsPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	xdg := filepath.Join(t.TempDir(), "config")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	got, err := DefaultKnownHostsPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(xdg, "lemano", "known_hosts"); got != want {
		t.Errorf("with XDG_CONFIG_HOME: %q, want %q", got, want)
	}

	for _, v := range []string{"", "relative/config"} {
		t.Setenv("XDG_CONFIG_HOME", v)
		got, err := DefaultKnownHostsPath()
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(home, ".config", "lemano", "known_hosts"); got != want {
			t.Errorf("XDG_CONFIG_HOME=%q: %q, want %q", v, got, want)
		}
	}
}
