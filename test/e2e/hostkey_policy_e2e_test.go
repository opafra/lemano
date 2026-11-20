// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestAnsibleDiscoverRefusesAnUnknownHostKey: a host whose key Lemano has
// not pinned and that is not in the user's known_hosts files is refused
// by lemano ansible discover (exit 4, its fingerprint shown, the flag
// named) and nothing is pinned; with --accept-new-host-key it is read and
// the key is pinned.
func TestAnsibleDiscoverRefusesAnUnknownHostKey(t *testing.T) {
	t.Parallel()
	lab := newRevertLab(t)
	leaseExclusive(t, hostRevertDebian)
	h := lab.host(t, hostRevertDebian, nil)
	requireNoAccountKnownHost(t, h.target.Host)
	e := newEnv(t)
	e.initStore()
	// The user's ssh must not know the host: an empty known_hosts file
	// and an empty ssh configuration, in this test's home.
	sshDir := filepath.Join(e.home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"known_hosts", "config"} {
		if err := os.WriteFile(filepath.Join(sshDir, f), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	key := credentialPath(t, h.target.Credential)
	inv := filepath.Join(filepath.Dir(e.home), "hosts.yml")
	body := fmt.Sprintf("all:\n  vars:\n    ansible_user: lemano\n    ansible_ssh_private_key_file: %s\n  hosts:\n    rec:\n      ansible_host: %s\n      ansible_ssh_timeout: 42\n", key, h.target.Host)
	if err := os.WriteFile(inv, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	refused := e.expect(4, "ansible", "discover", "-i", inv, "rec")
	for _, want := range []string{"HostKeyUnknown", "SHA256:", "--accept-new-host-key"} {
		if !strings.Contains(refused.Stdout+refused.Stderr, want) {
			t.Errorf("the refusal lacks %q:\n%s%s", want, refused.Stdout, refused.Stderr)
		}
	}
	if e.knownHostsHas(h.target.Host + ":22") {
		t.Error("a refused host key was pinned")
	}

	e.expect(0, "ansible", "discover", "--accept-new-host-key", "-i", inv, "rec")
	if !e.knownHostsHas(h.target.Host + ":22") {
		t.Errorf("the host key was not pinned with --accept-new-host-key; the file reads:\n%s", readFile(t, e.knownHostsPath()))
	}
	// The inventory's connect limit is the target's.
	if got := e.target("rec").Spec.Connector.Timeouts.Connect; got != "42s" {
		t.Errorf("connect timeout = %q, want 42s from ansible_ssh_timeout", got)
	}
}

// requireNoAccountKnownHost fails the test when the account's own
// known_hosts, which ssh reads whatever $HOME says, already holds host:
// the test needs a host nobody has pinned, and whatever wrote the key
// there (a run that let ssh remember it) must be fixed.
func requireNoAccountKnownHost(t *testing.T, host string) {
	t.Helper()
	err := exec.CommandContext(t.Context(), "ssh-keygen", "-F", host).Run() //nolint:gosec // the lab host's address, as one argument
	var exit *exec.ExitError
	switch {
	case err == nil:
		t.Fatalf("the account's known_hosts already holds %s: a test or a run wrote it there, "+
			"and this test needs a host that is not known; run Ansible with UserKnownHostsFile=/dev/null (ansibleKnownHosts)", host)
	case errors.As(err, &exit):
		// Not found, or no file: nothing is known.
	default:
		t.Logf("cannot check the account's known_hosts: %v", err)
	}
}
