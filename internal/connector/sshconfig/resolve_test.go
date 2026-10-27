// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build unix

package sshconfig

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/opafra/lemano/internal/connector"
)

// fakeSSH writes a script that stands in for ssh: it appends its
// arguments to a log, then runs body with "$none" set when "-F none" is
// among them. It returns the script's path and the log's.
func fakeSSH(t *testing.T, body string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "args")
	script := "#!/bin/sh\n" +
		"echo \"$*\" >>'" + log + "'\n" +
		"none=; prev=; for a in \"$@\"; do [ \"$prev\" = -F ] && [ \"$a\" = none ] && none=1; prev=$a; done\n" +
		"for host in \"$@\"; do :; done\n" + body + "\n"
	path := filepath.Join(dir, "ssh")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil { //nolint:gosec // an executable stand-in for ssh
		t.Fatal(err)
	}
	return path, log
}

// printDefaults is a fake ssh body that prints the defaults for $host.
const printDefaults = `printf '` + "user root\\nhostname %s\\nport 22\\nidentitiesonly no\\nidentityfile ~/.ssh/id_rsa\\nconnecttimeout none\\n" + `' "$host"`

func TestResolveOff(t *testing.T) {
	r := New(Options{Off: "turned off for the test"})
	in := connector.Target{Name: "t", Host: "web", SSHConfig: true, Port: 2222}
	got, res, err := r.Resolve(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if res.SSHConfig != connector.SSHConfigOff || res.Reason != "turned off for the test" {
		t.Errorf("resolution = %+v", res)
	}
	if diff := cmp.Diff(in, got); diff != "" {
		t.Errorf("an off resolution changed the target:\n%s", diff)
	}
	if res.Sources[connector.SettingPort] != connector.SourceTarget || res.Sources[connector.SettingUser] != connector.SourceDefault {
		t.Errorf("sources = %v", res.Sources)
	}

	prog, log := fakeSSH(t, printDefaults)
	r = New(Options{Program: prog})
	_, res, err = r.Resolve(t.Context(), connector.Target{Name: "t", Host: "web"})
	if err != nil || res.SSHConfig != connector.SSHConfigOff || !strings.Contains(res.Reason, "sshConfig is false") {
		t.Errorf("a target with sshConfig false: %+v, %v", res, err)
	}
	if _, err := os.Stat(log); err == nil {
		t.Error("ssh ran for a target with sshConfig false")
	}
	if r := New(Options{ConfigFile: NoConfig}); r.opts.Off == "" {
		t.Error(`ConfigFile "none" does not turn resolution off`)
	}
}

func TestResolveUnavailable(t *testing.T) {
	r := New(Options{Program: filepath.Join(t.TempDir(), "ssh")})
	in := connector.Target{Name: "t", Host: "web", SSHConfig: true, ProxyJump: "gw"}
	got, res, err := r.Resolve(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if res.SSHConfig != connector.SSHConfigUnavailable || !strings.Contains(res.Reason, "not found") {
		t.Errorf("resolution = %+v", res)
	}
	if got.Host != "web" || got.ProxyJump != "gw" || res.Sources[connector.SettingProxyJump] != connector.SourceTarget {
		t.Errorf("the target's own settings were not kept: %+v, %v", got, res.Sources)
	}

	prog, _ := fakeSSH(t, `echo "ssh: illegal option -- G" >&2; exit 255`)
	_, res, err = New(Options{Program: prog}).Resolve(t.Context(), in)
	if err != nil || res.SSHConfig != connector.SSHConfigUnavailable || !strings.Contains(res.Reason, "illegal option") {
		t.Errorf("an ssh without -G: %+v, %v", res, err)
	}
}

func TestResolveArguments(t *testing.T) {
	prog, log := fakeSSH(t, printDefaults)
	r := New(Options{Program: prog, ConfigFile: "/etc/lemano/ssh_config"})
	in := connector.Target{Name: "t", Host: "web", SSHConfig: true, User: "ops", Port: 2222, ProxyJump: "gw"}
	// Only the arguments matter here.
	_, _, _ = r.Resolve(t.Context(), in)
	b, err := os.ReadFile(log) //nolint:gosec // a file in the test's own folder
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(string(b)), "\n")
	want := []string{
		"-G -F none -- localhost",
		"-G -F /etc/lemano/ssh_config -l ops -p 2222 -J gw -- web",
		"-G -F none -l ops -p 2222 -J gw -- web",
	}
	if diff := cmp.Diff(want, got[:3]); diff != "" {
		t.Errorf("ssh arguments (-want +got):\n%s", diff)
	}
	if _, _, err := r.Resolve(t.Context(), connector.Target{Name: "t", Host: "-oProxyCommand=x", SSHConfig: true}); err == nil {
		t.Error("a host starting with '-' was passed to ssh")
	}
}

func TestResolveConfiguredAgainstDefaults(t *testing.T) {
	// The configuration sets the host name and the identity file only;
	// the user and port it prints are OpenSSH's defaults.
	prog, _ := fakeSSH(t, `if [ -n "$none" ]; then `+printDefaults+`; else printf 'user root\nhostname real.example.com\nport 22\nidentitiesonly yes\nidentityfile ~/.ssh/id_work\nidentityfile %s/%%h-%%r.key\nidentityagent none\nconnecttimeout 3\nstricthostkeychecking no\nuserknownhostsfile /dev/null\n' "$HOME"; fi`)
	r := New(Options{Program: prog})
	got, res, err := r.Resolve(t.Context(), connector.Target{Name: "t", Host: "web", SSHConfig: true})
	if err != nil {
		t.Fatal(err)
	}
	home := homeDir(t)
	want := connector.Target{
		Name: "t", Host: "real.example.com", OriginalHost: "web", SSHConfig: true,
		IdentityFiles:  []string{filepath.Join(home, ".ssh", "id_work"), os.Getenv("HOME") + "/real.example.com-lemano.key"},
		IdentitiesOnly: true, IdentityAgent: connector.NoProxy,
		Timeouts: connector.Timeouts{Connect: 3 * time.Second},
	}
	if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
		t.Errorf("resolved target (-want +got):\n%s", diff)
	}
	wantSources := map[string]connector.Source{
		"host": "sshConfig", "port": "default", "user": "default",
		"identityFile": "sshConfig", "identityAgent": "sshConfig", "connectTimeout": "sshConfig",
	}
	if diff := cmp.Diff(wantSources, res.Sources); diff != "" {
		t.Errorf("sources (-want +got):\n%s", diff)
	}
}

func TestResolveFailures(t *testing.T) {
	t.Run("bad configuration", func(t *testing.T) {
		prog, _ := fakeSSH(t, `if [ -n "$none" ]; then `+printDefaults+`; else echo "Pseudo-terminal will not be allocated because stdin is not a terminal." >&2; printf '/home/me/.ssh/config: line 2: Bad configuration option: bogus\n\033[31m' >&2; exit 255; fi`)
		_, _, err := New(Options{Program: prog}).Resolve(t.Context(), connector.Target{Name: "t", Host: "web", SSHConfig: true})
		var ce *connector.SSHConfigError
		if !errors.As(err, &ce) || ce.ExitStatus != 255 || !errors.Is(err, connector.ErrSSHConfig) {
			t.Fatalf("error = %v, want an ssh configuration error with status 255", err)
		}
		if strings.Contains(ce.Stderr, "Pseudo-terminal") || !strings.Contains(ce.Stderr, "bogus") || strings.Contains(err.Error(), "\033") {
			t.Errorf("diagnostic = %q", ce.Stderr)
		}
	})
	t.Run("hangs", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "pid")
		prog, _ := fakeSSH(t, `if [ -n "$none" ]; then `+printDefaults+`; else sleep 30 & echo $! >'`+pidFile+`'; wait; fi`)
		start := time.Now()
		_, _, err := New(Options{Program: prog, Timeout: 300 * time.Millisecond}).Resolve(t.Context(), connector.Target{Name: "t", Host: "web", SSHConfig: true})
		if !errors.Is(err, connector.ErrSSHConfig) || !strings.Contains(err.Error(), "no answer") {
			t.Fatalf("error = %v, want a timeout", err)
		}
		if time.Since(start) > 5*time.Second {
			t.Errorf("the timeout took %s", time.Since(start))
		}
		// The whole process group is killed, the child of the stand-in
		// included (a Match exec command, in real life).
		b, _ := os.ReadFile(pidFile) //nolint:gosec // a file in the test's own folder
		if pid := strings.TrimSpace(string(b)); pid != "" {
			if err := exec.Command("kill", "-0", pid).Run(); err == nil { //nolint:gosec // a process ID the test recorded
				t.Errorf("the child %s of a timed-out ssh is still running", pid)
			}
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		prog, _ := fakeSSH(t, `sleep 30`)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, _, err := New(Options{Program: prog}).Resolve(ctx, connector.Target{Name: "t", Host: "web", SSHConfig: true})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v, want the cancellation", err)
		}
	})
}

func homeDir(t *testing.T) string {
	t.Helper()
	u, err := user.Current()
	if err != nil || u.HomeDir == "" {
		h, _ := os.UserHomeDir()
		return h
	}
	return u.HomeDir
}

func TestExpandPath(t *testing.T) {
	tk := tokens{home: "/home/me", localUser: "me", uid: 1000, localHost: "laptop.example", host: "web.example", original: "web",
		port: 2222, user: "ops", jump: "gw"}
	env := func(k string) (string, bool) {
		if k == "KEYS" {
			return "/keys", true
		}
		return "", false
	}
	for _, tc := range []struct{ in, want, err string }{
		{in: "~/.ssh/id_%h", want: "/home/me/.ssh/id_web.example"},
		{in: "~", want: "/home/me"},
		{in: "${KEYS}/%r@%n:%p", want: "/keys/ops@web:2222"},
		{in: "%d/%u/%i/%L/%l/%k/%j/%%", want: "/home/me/me/1000/laptop/laptop.example/web/gw/%"},
		{in: "/k/%C", want: "/k/" + tk.connectionHash()},
		{in: "~other/key", err: "only ~"},
		{in: "/k/%T", err: "unknown token %T"},
		{in: "/k/%", err: "lone"},
		{in: "${NOPE}/k", err: "NOPE is not set"},
		{in: "${KEYS/k", err: "unclosed"},
	} {
		got, err := expandPath(tc.in, tk, env)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("expandPath(%q) error = %v, want %q", tc.in, err, tc.err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("expandPath(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	if len(tk.connectionHash()) != 40 {
		t.Errorf("%%C = %q, want 40 hex digits", tk.connectionHash())
	}
}

func TestParse(t *testing.T) {
	s := parse([]byte("user root\r\nidentityfile a\nidentityfile b c\nNotAKey x\nbare\n"))
	if s.first("user") != "root" || !cmp.Equal(s.all("identityfile"), []string{"a", "b c"}) || s.first("NotAKey") != "" || len(s["bare"]) != 0 {
		t.Errorf("parse = %v", s)
	}
}

// TestConnectTimeoutNeverLonger checks that a ConnectTimeout from the ssh
// configuration longer than the target's limit leaves the limit as it is.
func TestConnectTimeoutNeverLonger(t *testing.T) {
	prog, _ := fakeSSH(t, `if [ -n "$none" ]; then `+printDefaults+`; else printf 'user root\nhostname %s\nport 22\nidentityfile ~/.ssh/id_rsa\nconnecttimeout 3600\n' "$host"; fi`)
	r := New(Options{Program: prog})
	for _, limit := range []time.Duration{0, 30 * time.Second} {
		got, res, err := r.Resolve(t.Context(), connector.Target{Name: "t", Host: "web", SSHConfig: true, Timeouts: connector.Timeouts{Connect: limit}})
		if err != nil {
			t.Fatal(err)
		}
		if got.Timeouts.Connect != limit {
			t.Errorf("limit %s: connect timeout became %s", limit, got.Timeouts.Connect)
		}
		if res.Sources[connector.SettingConnectTimeout] != connector.SourceSSHConfig {
			t.Errorf("sources = %v", res.Sources)
		}
	}
}

// TestStderrCapped checks that what ssh writes to standard error is kept
// only up to maxStderr bytes.
func TestStderrCapped(t *testing.T) {
	prog, _ := fakeSSH(t, `head -c 100000 /dev/zero | tr '\\0' x >&2; echo "user root"`)
	r := New(Options{Program: prog})
	_, stderr, err := r.run(t.Context(), "web", []string{"-G", "--", "web"}, maxStderr)
	if err != nil {
		t.Fatal(err)
	}
	if len(stderr) != maxStderr {
		t.Errorf("kept %d bytes of standard error, want %d", len(stderr), maxStderr)
	}
}
