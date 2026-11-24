// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package connector

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// MaxHostKeys is the most host keys a target may name. A host has a few
// key types; more is a mistake.
const MaxHostKeys = 16

// ParseHostKeys checks the host keys a target expects, each an OpenSSH
// public key line ("ssh-ed25519 AAAA...", a trailing comment allowed) or a
// SHA-256 fingerprint ("SHA256:..."), and returns their fingerprints in
// the order given, without repeats. A host certificate or a certificate
// authority is not a host key and is refused.
func ParseHostKeys(list []string) ([]string, error) {
	if len(list) > MaxHostKeys {
		return nil, fmt.Errorf("hostKey names %d keys; at most %d are allowed", len(list), MaxHostKeys)
	}
	var out []string
	for i, s := range list {
		fp, err := parseHostKey(strings.TrimSpace(s))
		if err != nil {
			return nil, fmt.Errorf("hostKey entry %d: %w", i+1, err)
		}
		if !slices.Contains(out, fp) {
			out = append(out, fp)
		}
	}
	return out, nil
}

// parseHostKey returns the fingerprint of one entry.
func parseHostKey(s string) (string, error) {
	if s == "" {
		return "", errors.New("is empty")
	}
	if b64, ok := strings.CutPrefix(s, "SHA256:"); ok {
		sum, err := base64.RawStdEncoding.DecodeString(b64)
		if err != nil || len(sum) != sha256.Size {
			return "", errors.New("is not a SHA-256 fingerprint (SHA256: and 43 base64 characters)")
		}
		return s, nil
	}
	fields := strings.Fields(s)
	const form = "is neither an OpenSSH public key line nor a SHA256: fingerprint"
	if len(fields) < 2 {
		return "", errors.New(form)
	}
	if strings.Contains(fields[0], "-cert-") || strings.HasPrefix(s, "@") {
		return "", errors.New("is a certificate or a certificate authority, which hostKey does not take yet")
	}
	blob, err := base64.StdEncoding.DecodeString(fields[1])
	if err != nil || len(blob) < 4 {
		return "", errors.New(form)
	}
	rest := blob[4:]
	n := int64(binary.BigEndian.Uint32(blob))
	if n > int64(len(rest)) || string(rest[:n]) != fields[0] {
		return "", errors.New("is a public key line whose type does not match its key")
	}
	sum := sha256.Sum256(blob)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:]), nil
}
