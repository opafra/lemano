// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/connector/ssh"
)

// vmHostName is the name lab/vm/seed.sh gives the virtual machine's target.
const vmHostName = "lab-vm"

// vmHost returns the lab's virtual machine, or skips the test: the tests
// of the second tier need a kernel of their own (a reboot) or a policy
// the containers do not run (SELinux enforcing), and they reboot the
// machine or change its security settings, so they run only when asked to,
// as TestReboot does.
func vmHost(t *testing.T) labHost {
	t.Helper()
	if os.Getenv(rebootEnv) != "1" {
		t.Skipf("set %s=1 and LEMANO_LAB_STATE=lab/.state/vm to run on the virtual machine", rebootEnv)
	}
	for _, h := range labHosts(t) {
		if h.name == vmHostName {
			return h
		}
	}
	t.Skipf("the lab has no %s: run against lab/.state/vm", vmHostName)
	return labHost{}
}

// latestGeneration is the newest generation of the target's history.
func (e *env) latestGeneration(name string) int64 {
	e.t.Helper()
	g := e.history(name, false).Generations
	if len(g) == 0 {
		e.t.Fatalf("%s has no generation", name)
	}
	return g[len(g)-1].Seq
}

// trialFolders lists the trial folders that are on the host.
func (r remote) trialFolders(t *testing.T) []string {
	t.Helper()
	return strings.Fields(r.must(t, "ls -A /var/lib/lemano/trial 2>/dev/null || true", true))
}

// trialUnits lists the host's trial units: the transient timer and service,
// and the unit files that undo a trial at boot, with their links.
func (r remote) trialUnits(t *testing.T) string {
	t.Helper()
	return strings.TrimSpace(r.must(t, "systemctl list-units --all --plain --no-legend 'lemano-trial-*' | cat\n"+
		"ls /etc/systemd/system/lemano-trial-* /etc/systemd/system/*.wants/lemano-trial-* 2>/dev/null | cat", true))
}

// trialUnitsLeft lists what of a trial's units is still in the way after a
// boot undo: unit files and links that remain, and units that are active,
// starting or failed. A unit that is loaded and dead, with no file, is
// not listed: systemd keeps it in memory until the next daemon-reload,
// which a unit that runs at boot does not ask for.
func (r remote) trialUnitsLeft(t *testing.T) string {
	t.Helper()
	return strings.TrimSpace(r.must(t, "systemctl list-units --plain --no-legend --state=active,activating,deactivating,reloading,failed 'lemano-trial-*' | cat\n"+
		"ls /etc/systemd/system/lemano-trial-* /etc/systemd/system/*.wants/lemano-trial-* 2>/dev/null | cat", true))
}

// loginKey makes a key pair no host knows: the reference to the private
// key and the line for an authorized_keys file.
func loginKey(t *testing.T) (credential, authorized string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := gossh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "login-key")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	sshPub, err := gossh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return connector.Credential{Kind: connector.CredentialFile, Value: path}.String(),
		strings.TrimSpace(string(gossh.MarshalAuthorizedKey(sshPub)))
}

// loginAs tries a login to the host as another account with a key and
// returns why it failed, nil when it worked.
func loginAs(ctx context.Context, h labHost, user, credential, knownHosts string) error {
	c, err := ssh.New(ssh.Config{KnownHostsPath: knownHosts, AcceptNewHostKey: true})
	if err != nil {
		return err
	}
	target := h.conn
	target.User, target.Credential = user, credential
	s, err := c.Open(ctx, target)
	if err != nil {
		return err
	}
	defer func() { _ = s.Close() }()
	_, err = s.Run(ctx, connector.Request{Script: []byte("true\n"), Sudo: connector.SudoNever})
	return err
}

// termRun is a command that runs on a pseudo-terminal while the test does
// other things.
type termRun struct {
	t    *testing.T
	in   io.WriteCloser
	cmd  *exec.Cmd
	out  lockedBuffer
	done chan struct{}
}

// startOnTerminal starts the binary under util-linux script, as
// terminalAsking does, and returns at once. The process is killed when the
// test ends if it is still running.
func (e *env) startOnTerminal(args ...string) *termRun {
	e.t.Helper()
	script, err := exec.LookPath("script")
	if err != nil {
		e.t.Skip("util-linux script is not installed: the tests of typed answers need a pseudo-terminal")
	}
	quoted := make([]string, 0, len(args)+1)
	for _, a := range append([]string{binaryPath}, args...) {
		quoted = append(quoted, "'"+strings.ReplaceAll(a, "'", `'\''`)+"'")
	}
	cmd := e.command(e.t.Context(), []string{"-q", "-e", "-c", strings.Join(quoted, " "), "/dev/null"})
	cmd.Path, cmd.Args = script, append([]string{"script"}, cmd.Args[1:]...)
	p := &termRun{t: e.t, cmd: cmd, done: make(chan struct{})}
	cmd.Stdout, cmd.Stderr = &p.out, &p.out
	if p.in, err = cmd.StdinPipe(); err != nil {
		e.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		e.t.Fatalf("start script: %v", err)
	}
	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()
	e.t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-p.done
		e.record(args, result{Stdout: strings.ReplaceAll(p.out.String(), "\r", "")})
	})
	return p
}

// waitQuestions waits until the command has asked n questions.
func (p *termRun) waitQuestions(n int) {
	p.t.Helper()
	deadline := time.Now().Add(runTimeout)
	for strings.Count(p.out.String(), revertQuestionPrompt) < n {
		select {
		case <-p.done:
			p.t.Fatalf("the command ended before question %d; it printed:\n%s", n, p.out.String())
		default:
		}
		if time.Now().After(deadline) {
			p.t.Fatalf("question %d did not come in %s; the command printed:\n%s", n, runTimeout, p.out.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// answer types a line.
func (p *termRun) answer(line string) {
	p.t.Helper()
	if _, err := io.WriteString(p.in, line+"\n"); err != nil {
		p.t.Fatalf("type %q: %v", line, err)
	}
}

// abandon ends the command at once, as a lost terminal would, and waits
// until it is gone.
func (p *termRun) abandon() {
	p.t.Helper()
	_ = p.cmd.Process.Kill()
	<-p.done
	p.t.Logf("the command, abandoned:\n%s", strings.ReplaceAll(p.out.String(), "\r", ""))
}
