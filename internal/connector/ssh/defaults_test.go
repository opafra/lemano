// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ssh

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestDefaultIdentityFiles checks OpenSSH's default files: tried in order,
// those missing skipped without a word, the others as configured ones.
func TestDefaultIdentityFiles(t *testing.T) {
	srv := startServer(t, serverOptions{})
	missing := filepath.Join(t.TempDir(), "id_rsa")
	c := newTestConnector(t, Config{AcceptNewHostKey: true})
	tgt := srv.target("")
	tgt.IdentityFiles, tgt.DefaultIdentityFiles = []string{missing, writeKeyFile(t, keys().clientPEM, 0o600)}, true
	s, err := c.Open(t.Context(), tgt)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	_ = s.Close()

	tgt.IdentityFiles = []string{missing}
	_, err = c.Open(t.Context(), tgt)
	if err == nil || strings.Contains(err.Error(), missing) {
		t.Errorf("Open error = %v; want a failure that does not list a missing default file", err)
	}
	tgt.DefaultIdentityFiles = false
	if _, err = c.Open(t.Context(), tgt); err == nil || !strings.Contains(err.Error(), missing+" (not found)") {
		t.Errorf("Open error = %v; want a configured missing file named", err)
	}
}
