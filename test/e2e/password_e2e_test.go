// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// passwordLab is the host lab/up.sh gives a login password and a sudo
// rule that asks for it.
type passwordLab struct {
	address  string
	password string
	// file is a private copy of the password, mode 0600.
	file string
}

// newPasswordLab returns the first password host, and newPasswordLab2 the
// second. A test uses its host exclusively (see hostPwOne): the helper
// takes the lease, unless the test took it already, together with the
// leases of other hosts, at its start.
func newPasswordLab(t *testing.T) passwordLab {
	t.Helper()
	return passwordLabOf(t, hostPwOne, "password")
}

func newPasswordLab2(t *testing.T) passwordLab {
	t.Helper()
	return passwordLabOf(t, hostPwTwo, "password-2")
}

func passwordLabOf(t *testing.T, host, folder string) passwordLab {
	t.Helper()
	if _, ok := heldBy(t, host); !ok {
		leaseExclusive(t, host)
	}
	needLease(t, host, true)
	dir := filepath.Join(stateDir(t), folder)
	addr, err := os.ReadFile(filepath.Join(dir, "address")) //nolint:gosec // the lab state the person running the tests names
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("the lab has no password host: restart it with `make lab-up`")
	}
	if err != nil {
		t.Fatal(err)
	}
	pw, err := os.ReadFile(filepath.Join(dir, "password")) //nolint:gosec // as above
	if err != nil {
		t.Fatal(err)
	}
	l := passwordLab{address: strings.TrimSpace(string(addr)), password: strings.TrimSpace(string(pw))}
	l.file = filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(l.file, []byte(l.password+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hostAddrs.Store(l.address, host)
	return l
}

// noPassword fails the test if the password appears in what the binary
// printed or wrote: the output, the store, known_hosts.
func (e *env) noPassword(password string) {
	e.t.Helper()
	if strings.Contains(e.allOutput(), password) {
		e.t.Error("the password appears in the output")
	}
	_ = filepath.WalkDir(filepath.Dir(e.home), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(path, "/password") {
			return nil
		}
		b, rerr := os.ReadFile(path) //nolint:gosec // the test's own folder
		if rerr == nil && strings.Contains(string(b), password) {
			e.t.Errorf("the password is in %s", path)
		}
		return nil
	})
}

// TestPasswordLoginAndSudo logs in with a password and runs the pass under
// sudo with the sudo password, from a file and from the environment, and
// checks what a wrong password gives.
func TestPasswordLoginAndSudo(t *testing.T) {
	t.Parallel()
	l := newPasswordLab(t)
	e := newEnv(t)
	e.initStore()
	e.setenv("LEMANO_E2E_SUDO", l.password)
	e.setenv("LEMANO_E2E_WRONG", "not-the-password")

	// The login password alone: sudo -n is refused, so the pass runs as the
	// login user and is partial.
	e.writeRawTarget("pw", l.address, "user: lemano", "password: file:"+l.file)
	res := e.discover(7, "pw", "--accept-new-host-key")
	if res.Privilege != "user" || res.Connection == nil || res.Connection.Password != "file" || res.Connection.SudoPassword != "" {
		t.Errorf("privilege %q, connection %+v; want user, logged in with the password from a file", res.Privilege, res.Connection)
	}

	// With the sudo password, the pass runs as root.
	e.writeRawTarget("pw", l.address, "user: lemano", "password: file:"+l.file, "sudoPassword: env:LEMANO_E2E_SUDO")
	res = e.discover(0, "pw")
	if res.Privilege != "root" || res.Connection == nil || res.Connection.SudoPassword != "env" {
		t.Errorf("privilege %q, connection %+v; want root, with the sudo password from the environment", res.Privilege, res.Connection)
	}
	human := e.expect(0, "get", "target", "pw")
	for _, want := range []string{"logged in with the password (file)", "sudo with the sudo password (env)"} {
		if !strings.Contains(human.Stdout, want) {
			t.Errorf("get target lacks %q:\n%s", want, human.Stdout)
		}
	}

	// A wrong sudo password is refused once and reported.
	e.writeRawTarget("pw", l.address, "user: lemano", "password: file:"+l.file, "sudoPassword: env:LEMANO_E2E_WRONG")
	wrong := e.discover(7, "pw")
	refused := false
	for _, pe := range wrong.Errors {
		refused = refused || strings.Contains(pe.Message, "sudo refused the sudo password")
	}
	if !refused {
		t.Errorf("errors = %+v, want the sudo password refused", wrong.Errors)
	}

	// A wrong login password fails the connection.
	bad := filepath.Join(t.TempDir(), "bad")
	if err := os.WriteFile(bad, []byte("not-the-password\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.writeRawTarget("pw", l.address, "user: lemano", "password: file:"+bad)
	if r := e.discover(3, "pw"); r.Error == nil || !strings.Contains(r.Error.Message, "the password (file)") {
		t.Errorf("error = %+v, want an authentication failure naming the password", r.Error)
	}
	e.noPassword(l.password)
}

// TestPasswordPromptWithoutTerminal checks that --password-prompt fails
// with a clear message when there is no terminal to ask on.
func TestPasswordPromptWithoutTerminal(t *testing.T) {
	t.Parallel()
	l := newPasswordLab(t)
	e := newEnv(t)
	e.initStore()
	e.writeRawTarget("pw", l.address, "user: lemano")
	r := e.expect(3, "--password-prompt", "discover", "pw", "-f", e.targetsDir, "--accept-new-host-key")
	if !strings.Contains(r.Stderr, "no terminal") {
		t.Errorf("stderr should say there is no terminal:\n%s", r.Stderr)
	}
}
