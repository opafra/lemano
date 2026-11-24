// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ssh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // OpenSSH's hashed known_hosts entries are defined as HMAC-SHA1; used only to recognise them
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"

	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/opafra/lemano/internal/connector"
)

// ErrFingerprintMismatch is returned by [Connector.Rekey] when no key the
// target presents has the given fingerprint. Nothing is changed.
var ErrFingerprintMismatch = errors.New("no presented host key matches the given fingerprint")

// errKeyCaptured stops a handshake once the host key is known; Rekey
// needs the key, not a session.
var errKeyCaptured = errors.New("host key captured")

// DefaultKnownHostsPath returns $XDG_CONFIG_HOME/lemano/known_hosts, or
// ~/.config/lemano/known_hosts when XDG_CONFIG_HOME is unset or not an
// absolute path, as the XDG Base Directory specification asks.
func DefaultKnownHostsPath() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" && filepath.IsAbs(dir) {
		return filepath.Join(dir, "lemano", "known_hosts"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate known hosts file: %w", err)
	}
	return filepath.Join(home, ".config", "lemano", "known_hosts"), nil
}

// defaultHostKeyAlgorithms lists the plain host key algorithms Lemano
// negotiates, in preference order. Host certificates are left out: no
// certificate authority is configured, so a certificate could not be
// checked and would only make the handshake fail.
func defaultHostKeyAlgorithms() []string {
	return []string{
		gossh.KeyAlgoED25519,
		gossh.KeyAlgoECDSA256, gossh.KeyAlgoECDSA384, gossh.KeyAlgoECDSA521,
		gossh.KeyAlgoRSASHA512, gossh.KeyAlgoRSASHA256,
	}
}

// algorithmsForKeyType maps a key type to the host key algorithms that use
// it. RSA keys sign with SHA-2 algorithms; the SHA-1 "ssh-rsa" algorithm
// is not offered.
func algorithmsForKeyType(keyType string) []string {
	if keyType == gossh.KeyAlgoRSA {
		return []string{gossh.KeyAlgoRSASHA512, gossh.KeyAlgoRSASHA256}
	}
	return []string{keyType}
}

// hostKeyAlgorithms puts the algorithms of the pinned keys first, as
// OpenSSH does, so a host with several keys presents the pinned one. The
// rest stay in the list: a host that no longer has the pinned key type
// then presents another key and is refused as changed, instead of failing
// with an obscure negotiation error.
//
// A pinned key of a type outside the supported list (an old DSA key, say)
// is not offered; the host then presents a supported key, which is
// refused as changed.
func hostKeyAlgorithms(pinned []connector.HostKey) []string {
	defaults := defaultHostKeyAlgorithms()
	supported := map[string]bool{}
	for _, a := range defaults {
		supported[a] = true
	}
	var algos []string
	seen := map[string]bool{}
	add := func(a string) {
		if supported[a] && !seen[a] {
			seen[a] = true
			algos = append(algos, a)
		}
	}
	for _, k := range pinned {
		for _, a := range algorithmsForKeyType(k.Type) {
			add(a)
		}
	}
	for _, a := range defaults {
		add(a)
	}
	return algos
}

// placeholderAddr stands in for the remote address when the known hosts
// database is queried before or outside a connection. The database
// prefers the host name it is given, so the value only has to parse.
var placeholderAddr net.Addr = &net.TCPAddr{IP: net.IPv4zero}

// loadKnownHosts reads the known hosts file; a missing file is an empty
// database. The caller holds c.mu.
func (c *Connector) loadKnownHosts() (gossh.HostKeyCallback, []byte, error) {
	raw, err := os.ReadFile(c.knownHosts)
	if errors.Is(err, fs.ErrNotExist) {
		cb, err := knownhosts.New()
		return cb, nil, err
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read known hosts %s: %w", c.knownHosts, err)
	}
	cb, err := knownhosts.New(c.knownHosts)
	if err != nil {
		return nil, nil, fmt.Errorf("parse known hosts %s: %w", c.knownHosts, err)
	}
	return cb, raw, nil
}

// pinnedKeys returns the keys pinned for address. It asks the database
// about a key that cannot be pinned (all zeros); the mismatch it reports
// lists the pinned keys.
func (c *Connector) pinnedKeys(address string) ([]connector.HostKey, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cb, _, err := c.loadKnownHosts()
	if err != nil {
		return nil, err
	}
	probe, err := gossh.NewPublicKey(ed25519.PublicKey(make([]byte, ed25519.PublicKeySize)))
	if err != nil {
		return nil, err
	}
	var keyErr *knownhosts.KeyError
	if err := cb(address, placeholderAddr, probe); !errors.As(err, &keyErr) {
		return nil, nil
	}
	pinned := make([]connector.HostKey, 0, len(keyErr.Want))
	for _, k := range keyErr.Want {
		pinned = append(pinned, describeKey(k.Key))
	}
	return pinned, nil
}

// refuseUnexpectedPins refuses an endpoint whose settings name host keys
// when a key pinned for it is not one of them: the settings and the pin
// disagree, and neither is to be trusted over the other silently.
func refuseUnexpectedPins(ep endpoint, address string, pinned []connector.HostKey, knownHosts string) error {
	if len(ep.expected) == 0 {
		return nil
	}
	var odd []connector.HostKey
	for _, k := range pinned {
		if !slices.Contains(ep.expected, k.Fingerprint) {
			odd = append(odd, k)
		}
	}
	if len(odd) == 0 {
		return nil
	}
	return &connector.UnexpectedHostKeyError{Address: address, Expected: ep.expected, Pinned: odd, KnownHosts: knownHosts}
}

func describeKey(key gossh.PublicKey) connector.HostKey {
	return connector.HostKey{Type: key.Type(), Fingerprint: gossh.FingerprintSHA256(key)}
}

// hostKeyCheck verifies the key presented during one handshake and keeps
// the outcome, which x/crypto would otherwise only return as text.
type hostKeyCheck struct {
	c       *Connector
	address string
	// expected are the fingerprints the target's settings name; empty for
	// a jump host and for a target that names none.
	expected  []string
	presented connector.HostKey
	pinned    bool // the key was newly pinned
	err       error
}

func (h *hostKeyCheck) callback(_ string, remote net.Addr, key gossh.PublicKey) error {
	h.presented = describeKey(key)
	if len(h.expected) > 0 && !slices.Contains(h.expected, h.presented.Fingerprint) {
		h.err = &connector.UnexpectedHostKeyError{Address: h.address, Expected: h.expected,
			Presented: h.presented, KnownHosts: h.c.knownHosts}
		return h.err
	}
	h.pinned, h.err = h.c.checkHostKey(h.address, remote, key, len(h.expected) > 0)
	return h.err
}

// checkHostKey accepts a pinned key, pins an unknown key when accept-new
// is set or the key is one the target's settings name (named), and
// refuses everything else. It reports whether it pinned the key.
func (c *Connector) checkHostKey(address string, remote net.Addr, key gossh.PublicKey, named bool) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cb, raw, err := c.loadKnownHosts()
	if err != nil {
		return false, err
	}
	err = cb(address, remote, key)
	if err == nil {
		return false, nil
	}
	presented := describeKey(key)
	var keyErr *knownhosts.KeyError
	var revoked *knownhosts.RevokedError
	switch {
	case errors.As(err, &revoked):
		return false, fmt.Errorf("host key for %s is marked as revoked in %s: presented %s", address, c.knownHosts, presented)
	case errors.As(err, &keyErr) && len(keyErr.Want) > 0:
		pinned := make([]connector.HostKey, 0, len(keyErr.Want))
		for _, k := range keyErr.Want {
			pinned = append(pinned, describeKey(k.Key))
		}
		return false, &connector.ChangedHostKeyError{Address: address, Pinned: pinned, Presented: presented, KnownHosts: c.knownHosts}
	case errors.As(err, &keyErr):
		if !c.acceptNew && !named {
			return false, &connector.UnknownHostKeyError{Address: address, Presented: presented, KnownHosts: c.knownHosts}
		}
		if err := c.appendKnownHost(raw, address, key); err != nil {
			return false, err
		}
		return true, nil
	default:
		return false, fmt.Errorf("check host key for %s against %s: %w", address, c.knownHosts, err)
	}
}

// appendKnownHost adds one line to the known hosts file. A single
// O_APPEND write keeps concurrent appends from other processes whole. The
// caller holds c.mu.
func (c *Connector) appendKnownHost(raw []byte, address string, key gossh.PublicKey) error {
	line := knownhosts.Line([]string{address}, key) + "\n"
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		line = "\n" + line
	}
	if err := os.MkdirAll(filepath.Dir(c.knownHosts), 0o700); err != nil {
		return fmt.Errorf("pin host key for %s: %w", address, err)
	}
	f, err := os.OpenFile(c.knownHosts, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("pin host key for %s: %w", address, err)
	}
	if _, err := f.WriteString(line); err != nil {
		_ = f.Close()
		return fmt.Errorf("pin host key for %s: %w", address, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("pin host key for %s: %w", address, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("pin host key for %s: %w", address, err)
	}
	return nil
}

// Rekey replaces the key pinned for the target with the key it now
// presents, but only if that key's SHA-256 fingerprint is exactly
// fingerprint ("SHA256:..."), obtained by the operator from a trusted
// channel. It is stricter than OpenSSH, where the user deletes the old
// line and accepts whatever key comes next. A target with no pinned key is
// pinned the same way.
//
// A target behind jump hosts is reached through them, authenticated, and
// their own pinned keys must match: a jump host is re-pinned by passing it
// as the target, with the hosts before it as its jump hosts.
//
// Rekey does not authenticate to the target: it stops each handshake once
// the host key is known. It asks for each host key algorithm in turn, so
// the fingerprint of any of the target's keys can be pinned.
func (c *Connector) Rekey(ctx context.Context, t connector.Target, fingerprint string) (connector.HostKey, error) {
	if err := t.Validate(); err != nil {
		return connector.HostKey{}, err
	}
	if err := validFingerprint(fingerprint); err != nil {
		return connector.HostKey{}, err
	}
	cred, err := connector.ParseCredential(t.Credential)
	if err != nil {
		return connector.HostKey{}, err
	}
	timeouts := t.Timeouts.WithDefaults()
	eps, err := endpoints(t, cred, timeouts)
	if err != nil {
		return connector.HostKey{}, err
	}
	r := &route{}
	if len(eps) > 1 {
		if r, _, err = c.connect(ctx, eps[:len(eps)-1]); err != nil {
			return connector.HostKey{}, err
		}
	}
	defer func() { _ = r.Close() }()
	last := len(eps) - 1
	address := eps[last].hop.Address()
	var presented []string
	var lastErr error
	for _, algo := range []string{gossh.KeyAlgoED25519, gossh.KeyAlgoECDSA256, gossh.KeyAlgoECDSA384, gossh.KeyAlgoECDSA521, gossh.KeyAlgoRSASHA512} {
		key, err := c.fetchHostKey(ctx, r, eps, last, algo)
		if err != nil {
			if errors.Is(err, connector.ErrUnreachable) || errors.Is(err, connector.ErrTimeout) || ctx.Err() != nil {
				return connector.HostKey{}, err
			}
			// The target does not offer this algorithm.
			lastErr = err
			continue
		}
		hk := describeKey(key)
		if hk.Fingerprint != fingerprint {
			presented = append(presented, hk.String())
			continue
		}
		if err := c.repin(address, key); err != nil {
			return connector.HostKey{}, err
		}
		hk.NewlyPinned = true
		return hk, nil
	}
	if len(presented) == 0 && lastErr != nil {
		return connector.HostKey{}, fmt.Errorf("rekey %s: %w", address, lastErr)
	}
	return connector.HostKey{}, fmt.Errorf("rekey %s: %w: want %s, presented %s; known hosts unchanged",
		address, ErrFingerprintMismatch, fingerprint, strings.Join(presented, ", "))
}

func validFingerprint(fp string) error {
	b64, ok := strings.CutPrefix(fp, "SHA256:")
	if !ok {
		return fmt.Errorf("fingerprint %q is not of the form SHA256:<base64>", fp)
	}
	sum, err := base64.RawStdEncoding.DecodeString(b64)
	if err != nil || len(sum) != 32 {
		return fmt.Errorf("fingerprint %q is not a SHA-256 fingerprint", fp)
	}
	return nil
}

// fetchHostKey runs a key exchange with endpoint i of eps, offering one
// host key algorithm, and returns the key it presents. The endpoints
// before i are already connected in r.
func (c *Connector) fetchHostKey(ctx context.Context, r *route, eps []endpoint, i int, algo string) (gossh.PublicKey, error) {
	ep := eps[i]
	address := ep.hop.Address()
	ctx, cancel := connector.WithTimeout(ctx, connector.PhaseConnect, ep.connect)
	defer cancel()
	conn, err := c.rawConn(ctx, r, eps, i)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	var key gossh.PublicKey
	cfg := &gossh.ClientConfig{
		User:              ep.hop.Login(),
		HostKeyAlgorithms: []string{algo},
		HostKeyCallback: func(_ string, _ net.Addr, k gossh.PublicKey) error {
			key = k
			return errKeyCaptured
		},
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	hsConn := conn
	if p, ok := conn.(*proxyConn); ok {
		hsConn = &handshakeConn{proxyConn: p}
	}
	_, _, _, err = gossh.NewClientConn(hsConn, address, cfg)
	if key != nil {
		return key, nil
	}
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	if p, ok := conn.(*proxyConn); ok && connectionLost(err) {
		if perr := p.exitError(proxyExitGrace); perr != nil {
			return nil, perr
		}
	}
	return nil, fmt.Errorf("key exchange with %s offering %s: %w", address, algo, err)
}

// repin replaces every pinned entry for address with key, through a
// temporary file renamed into place, so a crash leaves either the old or
// the new file. The new file is checked before the rename: a revoked key,
// or a wildcard entry that still pins another key, is refused.
func (c *Connector) repin(address string, key gossh.PublicKey) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	raw, err := os.ReadFile(c.knownHosts)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read known hosts %s: %w", c.knownHosts, err)
	}
	out := removeHost(raw, address)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	out = append(out, knownhosts.Line([]string{address}, key)+"\n"...)

	dir := filepath.Dir(c.knownHosts)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("rekey %s: %w", address, err)
	}
	tmp, err := os.CreateTemp(dir, ".known_hosts-*")
	if err != nil {
		return fmt.Errorf("rekey %s: %w", address, err)
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(out); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("rekey %s: %w", address, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("rekey %s: %w", address, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("rekey %s: %w", address, err)
	}
	cb, err := knownhosts.New(tmpName)
	if err != nil {
		return fmt.Errorf("rekey %s: %w", address, err)
	}
	if err := cb(address, placeholderAddr, key); err != nil {
		return fmt.Errorf("rekey %s: the new key would still be refused (revoked, or another entry pins this host); edit %s by hand: %w",
			address, c.knownHosts, err)
	}
	if err := os.Rename(tmpName, c.knownHosts); err != nil {
		return fmt.Errorf("rekey %s: %w", address, err)
	}
	committed = true
	return nil
}

// removeHost drops address from every plain or hashed host list in a
// known hosts file, and drops lines left with no host. Comments, marker
// lines (@cert-authority, @revoked), wildcard patterns and other hosts are
// kept as they are.
func removeHost(raw []byte, address string) []byte {
	pattern := knownhosts.Normalize(address)
	var out bytes.Buffer
	for _, line := range strings.SplitAfter(string(raw), "\n") {
		if line == "" {
			continue
		}
		body := strings.TrimRight(line, "\r\n")
		trimmed := strings.TrimLeft(body, " \t")
		i := strings.IndexAny(trimmed, " \t")
		if trimmed == "" || trimmed[0] == '#' || trimmed[0] == '@' || i < 0 {
			out.WriteString(line)
			continue
		}
		hosts, rest := trimmed[:i], trimmed[i:]
		var kept []string
		removed := false
		for _, h := range strings.Split(hosts, ",") {
			if hostEntryMatches(h, pattern) {
				removed = true
				continue
			}
			kept = append(kept, h)
		}
		switch {
		case !removed:
			out.WriteString(line)
		case len(kept) > 0:
			out.WriteString(strings.Join(kept, ",") + rest + "\n")
		}
	}
	return out.Bytes()
}

// hostEntryMatches reports whether one entry of a host list names pattern
// exactly, either in plain text (host names compare case-insensitively)
// or hashed as "|1|salt|hash", HMAC-SHA1 of the name keyed by the salt.
func hostEntryMatches(entry, pattern string) bool {
	if !strings.HasPrefix(entry, "|1|") {
		return strings.EqualFold(entry, pattern)
	}
	parts := strings.Split(entry, "|")
	if len(parts) != 4 {
		return false
	}
	salt, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	want, err := base64.StdEncoding.DecodeString(parts[3])
	if err != nil {
		return false
	}
	mac := hmac.New(sha1.New, salt)
	mac.Write([]byte(pattern))
	return hmac.Equal(mac.Sum(nil), want)
}
