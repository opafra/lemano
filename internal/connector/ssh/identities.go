// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ssh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"runtime"

	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/opafra/lemano/internal/connector"
)

// agentName is how the agent is named among what was offered.
const agentName = "the SSH agent"

// authPlan is what one endpoint is offered, in order, and what was left
// out and why, for the error when every key is refused.
type authPlan struct {
	signers  []gossh.Signer
	cred     connector.Credential
	user     string
	password *passwordAuth
	offered  []string
	skipped  []string
	release  func()
}

// identity is a key file from the ssh configuration: its public key, and
// its signer when the file holds a private key without a passphrase.
type identity struct {
	path   string
	pub    gossh.PublicKey
	signer gossh.Signer
	// why it cannot be used on its own, when signer is nil.
	why string
	// missing reports that the file does not exist.
	missing bool
}

// authFor builds what an endpoint is offered, in the order OpenSSH tries
// keys: the target file's own credential first, then the agent's keys
// that match an identity file (in file order), then the agent's other
// keys unless IdentitiesOnly is set (when the agent is the credential),
// then the identity files the agent does not hold. A jump host is offered
// the target's own key last, when the target file states one. A
// passphrase-protected file is used only through the agent: Lemano never
// prompts.
func (c *Connector) authFor(ctx context.Context, ep endpoint) (*authPlan, error) {
	p := &authPlan{release: func() {}, cred: ep.cred, user: ep.hop.Login(), password: ep.password}
	useAgent := ep.cred.Kind == connector.CredentialAgent
	if !useAgent {
		signers, err := c.credentialSigners(ctx, ep.cred)
		if err != nil {
			return nil, err
		}
		p.signers = append(p.signers, signers...)
		p.offered = append(p.offered, ep.cred.String())
	}

	ids := make([]identity, 0, len(ep.hop.IdentityFiles))
	for _, path := range ep.hop.IdentityFiles {
		id := loadIdentity(path)
		if id.pub == nil {
			// OpenSSH's default files are tried quietly: most of them do
			// not exist on any one machine.
			if !ep.hop.DefaultIdentityFiles || !id.missing {
				p.skipped = append(p.skipped, fmt.Sprintf("%s (%s)", path, id.why))
			}
			continue
		}
		ids = append(ids, id)
	}

	var (
		agentSigners []gossh.Signer
		agentOK      bool
		agentErr     error
	)
	if useAgent || len(ids) > 0 {
		signers, release, err := c.agentSigners(ctx, ep.hop.IdentityAgent)
		if err != nil {
			agentErr = err
		} else {
			p.release, agentSigners, agentOK = release, signers, true
		}
	}

	offeredByAgent := map[string]bool{}
	for _, id := range ids {
		if s := findSigner(agentSigners, id.pub); s != nil {
			p.signers = append(p.signers, s)
			offeredByAgent[string(id.pub.Marshal())] = true
		}
	}
	if useAgent && agentOK {
		if !ep.hop.IdentitiesOnly {
			for _, s := range agentSigners {
				if !offeredByAgent[string(s.PublicKey().Marshal())] {
					p.signers = append(p.signers, s)
				}
			}
		}
		p.offered = append(p.offered, agentName)
	}
	for _, id := range ids {
		switch {
		case offeredByAgent[string(id.pub.Marshal())]:
			if !useAgent {
				p.offered = append(p.offered, id.path+" (through "+agentName+")")
			}
		case id.signer != nil:
			p.signers = append(p.signers, id.signer)
			p.offered = append(p.offered, id.path)
		default:
			p.skipped = append(p.skipped, fmt.Sprintf("%s (%s)", id.path, id.why))
		}
	}
	if ep.fallback.Kind != "" && ep.fallback.Kind != connector.CredentialAgent {
		if signers, err := c.credentialSigners(ctx, ep.fallback); err == nil {
			p.signers = append(p.signers, signers...)
			p.offered = append(p.offered, ep.fallback.String()+" (the target's)")
		} else {
			p.skipped = append(p.skipped, ep.fallback.String()+" (the target's: unusable)")
		}
	}

	if len(p.signers) == 0 && ep.password != nil {
		// The password alone can do.
		return p, nil
	}
	if len(p.signers) == 0 {
		p.release()
		if agentErr != nil {
			var ce *connector.CredentialError
			if errors.As(agentErr, &ce) {
				ce.Credential = ep.cred
				if len(p.skipped) > 0 {
					ce.Reason += "; not offered: " + joinSemi(p.skipped)
				}
			}
			return nil, agentErr
		}
		reason := "no key to offer"
		if len(p.skipped) > 0 {
			reason += "; not offered: " + joinSemi(p.skipped)
		}
		if useAgent && agentOK {
			// An agent without keys: the server refuses, as before.
			return p, nil
		}
		return nil, &connector.CredentialError{Credential: ep.cred, Reason: reason}
	}
	return p, nil
}

// authError reports that the endpoint refused everything offered.
func (p *authPlan) authError(address string, err error) error {
	ae := &connector.AuthError{Address: address, User: p.user, Credential: p.cred, Skipped: p.skipped, Err: err}
	offered := p.offered
	if p.password != nil && p.password.wasUsed() {
		offered = append(offered, "the password ("+string(p.password.req.Ref.Kind)+")")
	}
	if len(offered) > 1 || (len(offered) == 1 && offered[0] != p.cred.String()) {
		ae.Offered = offered
	}
	return ae
}

func joinSemi(s []string) string {
	var b bytes.Buffer
	for i, x := range s {
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(x)
	}
	return b.String()
}

// agentSigners connects to the agent at socket (empty: SSH_AUTH_SOCK;
// "none": no agent) and returns its keys as signers. release closes the
// connection once the handshake is over.
func (c *Connector) agentSigners(ctx context.Context, socket string) ([]gossh.Signer, func(), error) {
	cred := connector.Credential{Kind: connector.CredentialAgent}
	switch socket {
	case connector.NoProxy:
		return nil, nil, &connector.CredentialError{Credential: cred, Reason: "the ssh configuration turns the agent off (IdentityAgent none)"}
	case "":
		sock, ok := c.lookupEnv("SSH_AUTH_SOCK")
		if !ok || sock == "" {
			return nil, nil, &connector.CredentialError{Credential: cred, Reason: "SSH_AUTH_SOCK is not set"}
		}
		socket = sock
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, nil, &connector.CredentialError{Credential: cred, Reason: "connect to the SSH agent", Err: err}
	}
	// The agent is local; its deadline only guards against a hung agent
	// holding the handshake past the connect timeout.
	if d, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(d)
	}
	signers, err := agent.NewClient(conn).Signers()
	if err != nil {
		_ = conn.Close()
		return nil, nil, &connector.CredentialError{Credential: cred, Reason: "list the SSH agent's keys", Err: err}
	}
	return signers, func() { _ = conn.Close() }, nil
}

func findSigner(signers []gossh.Signer, pub gossh.PublicKey) gossh.Signer {
	want := pub.Marshal()
	for _, s := range signers {
		if bytes.Equal(s.PublicKey().Marshal(), want) {
			return s
		}
	}
	return nil
}

// loadIdentity reads an identity file of the ssh configuration. A file
// that holds a public key selects the agent's matching key. A private key
// with a passphrase gives only its public key (from the file itself or
// from the .pub file beside it), to find it in the agent. Problems are
// reasons, never errors: ssh itself goes on with the next file.
func loadIdentity(path string) identity {
	id := identity{path: path}
	b, mode, err := readKeyFile(path)
	if err != nil {
		id.why, id.missing = err.Error(), errors.Is(err, errKeyMissing)
		return id
	}
	defer clear(b)
	if pub, _, _, _, err := gossh.ParseAuthorizedKey(b); err == nil {
		id.pub, id.why = pub, "its private key is not in "+agentName
		return id
	}
	signer, err := gossh.ParsePrivateKey(b)
	var missing *gossh.PassphraseMissingError
	switch {
	case err == nil:
		if runtime.GOOS != "windows" && mode.Perm()&0o077 != 0 {
			id.pub, id.why = signer.PublicKey(), fmt.Sprintf("permissions %04o are too open", mode.Perm())
			return id
		}
		id.pub, id.signer = signer.PublicKey(), signer
	case errors.As(err, &missing):
		id.pub, id.why = missing.PublicKey, "passphrase-protected and not in "+agentName
		if id.pub == nil {
			id.pub = publicKeyBeside(path)
		}
		if id.pub == nil {
			id.why = "passphrase-protected; load it into " + agentName
		}
	default:
		id.why = "not a usable key"
	}
	return id
}

// errKeyMissing is readKeyFile's error for a file that does not exist.
var errKeyMissing = errors.New("not found")

// readKeyFile reads a key file of at most maxKeyFileSize bytes.
func readKeyFile(path string) ([]byte, fs.FileMode, error) {
	// The path comes from the operator's own ssh configuration.
	f, err := os.Open(path) //nolint:gosec // reading the operator's chosen key file is the point
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, errKeyMissing
	}
	if err != nil {
		return nil, 0, errors.New("cannot be opened")
	}
	defer func() { _ = f.Close() }() // read only
	fi, err := f.Stat()
	if err != nil {
		return nil, 0, errors.New("cannot be read")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxKeyFileSize+1))
	if err != nil {
		return nil, 0, errors.New("cannot be read")
	}
	if len(b) > maxKeyFileSize {
		clear(b)
		return nil, 0, errors.New("too large to be a key")
	}
	return b, fi.Mode(), nil
}

// publicKeyBeside reads path.pub, as OpenSSH does for a private key whose
// public half it cannot read.
func publicKeyBeside(path string) gossh.PublicKey {
	b, _, err := readKeyFile(path + ".pub")
	if err != nil {
		return nil
	}
	pub, _, _, _, err := gossh.ParseAuthorizedKey(b)
	if err != nil {
		return nil
	}
	return pub
}
