// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
)

// runInput runs the binary with stdin as its standard input.
func (e *env) runInput(stdin string, args ...string) result {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(e.t.Context(), runTimeout)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := e.command(ctx, args)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	r := result{Code: codeOf(e.t, err), Stdout: stdout.String(), Stderr: stderr.String()}
	e.record(args, r)
	return r
}

// TestStoredSecrets stores the lab's password and key in Lemano, then
// logs in and runs sudo with secret:// references only.
func TestStoredSecrets(t *testing.T) {
	t.Parallel()
	h := pickHost(t, true, "debian-12")
	leases(t, []string{h.name}, []string{hostPwTwo})
	l := newPasswordLab2(t)
	key, err := os.ReadFile(credentialPath(t, h.conn.Credential))
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t)
	e.initStore()
	for name, value := range map[string]string{"lab/pw": l.password + "\n", "lab/key": string(key)} {
		if r := e.runInput(value, "secret", "set", name, "--from-stdin"); r.Code != 0 || !strings.Contains(r.Stdout, "stored") {
			t.Fatalf("secret set %s: exit %d\n%s", name, r.Code, r.output())
		}
	}
	list := e.expect(0, "secret", "list")
	if !strings.Contains(list.Stdout, "lab/key") || !strings.Contains(list.Stdout, "lab/pw") {
		t.Errorf("secret list:\n%s", list.Stdout)
	}

	e.writeRawTarget("pw", l.address, "user: lemano", "password: secret://lab/pw", "sudoPassword: secret://lab/pw")
	res := e.discover(0, "pw", "--accept-new-host-key")
	if res.Privilege != "root" || res.Connection == nil || res.Connection.Password != "secret" || res.Connection.SudoPassword != "secret" {
		t.Errorf("privilege %q, connection %+v; want root with both passwords from the store", res.Privilege, res.Connection)
	}

	e.writeRawTarget("keyed", h.conn.Host, "user: lemano", "credential: secret://lab/key")
	if r := e.discover(0, "keyed", "--accept-new-host-key"); r.Privilege != "root" {
		t.Errorf("with the stored key: privilege %q", r.Privilege)
	}

	e.writeRawTarget("missing", l.address, "user: lemano", "password: secret://lab/nope")
	if r := e.discover(3, "missing"); r.Error == nil || !strings.Contains(r.Error.Message, "lab/nope") {
		t.Errorf("a missing secret: %+v", r.Error)
	}

	e.noPassword(l.password)
	body := strings.Split(strings.TrimSpace(string(key)), "\n")[2]
	e.noPassword(body)
	if strings.Contains(e.allOutput(), "PRIVATE KEY") {
		t.Error("key material in the output")
	}
}
