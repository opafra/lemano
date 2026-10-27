// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build unix

package sshconfig

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/opafra/lemano/internal/connector"
)

// fixture is an ssh configuration exercising what a parser of its own
// would get wrong: an Include, a Match host block placed before the Host
// block whose HostName it matches, a Match final block, jump host chains
// whose hops have their own settings, proxy commands and a loop. @DIR@ is
// replaced with the test's folder.
const fixture = `Include @DIR@/conf.d/*.conf

Host alias
  HostName real.example.com
  User alice
  Port 2222
  IdentityFile ~/.ssh/id_work
  IdentityFile @DIR@/%h-%r.key
  IdentitiesOnly yes
  ConnectTimeout 5
  StrictHostKeyChecking no
  UserKnownHostsFile /dev/null
  GlobalKnownHostsFile /dev/null
  UpdateHostKeys yes
  VerifyHostKeyDNS yes
  HostKeyAlias somewhere-else

Match host real2.example.com
  User matched

Host alias2
  HostName real2.example.com

Match final host real3.example.com
  Port 3333

Host alias3
  HostName real3.example.com

Host jumped
  HostName 10.1.0.9
  ProxyJump ops@bastion:2200,gw

Host viagw
  HostName 10.3.0.3
  ProxyJump gw

Host bastion
  HostName 10.0.0.5
  IdentityFile @DIR@/bastion.key

Host gw
  HostName 10.0.0.1
  ProxyCommand nc %h %p

Host proxied
  HostName 10.2.0.2
  ProxyCommand ssh -W %h:%p gw

Host loop1
  ProxyJump loop2

Host loop2
  ProxyJump loop1
`

// openSSH writes the fixture and returns a resolver that reads it with
// the real ssh client, or skips the test when there is none.
func openSSH(t *testing.T) (*Resolver, string) {
	t.Helper()
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no OpenSSH client on PATH")
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "conf.d"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("config", strings.ReplaceAll(fixture, "@DIR@", dir))
	write("conf.d/inc.conf", "Host inc\n  User included\n")
	config := filepath.Join(dir, "config")
	return New(Options{ConfigFile: config}), config
}

func TestResolveWithOpenSSH(t *testing.T) {
	r, config := openSSH(t)
	dir := filepath.Dir(config)
	home := homeDir(t)
	tgt := func(host string) connector.Target { return connector.Target{Name: host, Host: host, SSHConfig: true} }
	tests := []struct {
		name string
		in   connector.Target
		want connector.Target
	}{
		{"host block", tgt("alias"), connector.Target{
			Name: "alias", Host: "real.example.com", OriginalHost: "alias", Port: 2222, User: "alice", SSHConfig: true,
			IdentityFiles:  []string{filepath.Join(home, ".ssh", "id_work"), dir + "/real.example.com-alice.key"},
			IdentitiesOnly: true, Timeouts: connector.Timeouts{Connect: 5 * time.Second},
		}},
		{"the target file wins", connector.Target{Name: "alias", Host: "alias", User: "bob", Port: 22, SSHConfig: true}, connector.Target{
			Name: "alias", Host: "real.example.com", OriginalHost: "alias", Port: 22, User: "bob", SSHConfig: true,
			IdentityFiles:  []string{filepath.Join(home, ".ssh", "id_work"), dir + "/real.example.com-bob.key"},
			IdentitiesOnly: true, Timeouts: connector.Timeouts{Connect: 5 * time.Second},
		}},
		{"match host after HostName", tgt("alias2"), connector.Target{
			Name: "alias2", Host: "real2.example.com", OriginalHost: "alias2", User: "matched", SSHConfig: true,
		}},
		{"match final", tgt("alias3"), connector.Target{
			Name: "alias3", Host: "real3.example.com", OriginalHost: "alias3", Port: 3333, SSHConfig: true,
		}},
		{"include", tgt("inc"), connector.Target{Name: "inc", Host: "inc", User: "included", SSHConfig: true}},
		{"nothing configured", tgt("plain.example.com"), connector.Target{Name: "plain.example.com", Host: "plain.example.com", SSHConfig: true}},
		{"jump host chain", tgt("jumped"), connector.Target{
			Name: "jumped", Host: "10.1.0.9", OriginalHost: "jumped", SSHConfig: true,
			Jumps: []connector.Hop{
				{Name: "ops@bastion:2200", Host: "10.0.0.5", Port: 2200, User: "ops", IdentityFiles: []string{dir + "/bastion.key"}},
				// gw is reached through bastion, given to it as -J, which
				// wins over its own ProxyCommand.
				{Name: "gw", Host: "10.0.0.1"},
			},
		}},
		{"first hop with its own proxy command", tgt("viagw"), connector.Target{
			Name: "viagw", Host: "10.3.0.3", OriginalHost: "viagw", SSHConfig: true,
			Jumps: []connector.Hop{{Name: "gw", Host: "10.0.0.1", ProxyCommand: "nc %h %p"}},
		}},
		{"proxy command", tgt("proxied"), connector.Target{
			Name: "proxied", Host: "10.2.0.2", OriginalHost: "proxied", SSHConfig: true, ProxyCommand: "ssh -W %h:%p gw",
		}},
		{"the target's proxy command wins over ProxyJump", connector.Target{Name: "jumped", Host: "jumped", SSHConfig: true, ProxyCommand: "my-proxy %h"}, connector.Target{
			Name: "jumped", Host: "10.1.0.9", OriginalHost: "jumped", SSHConfig: true, ProxyCommand: "my-proxy %h",
		}},
		{"the target's jump hosts win", connector.Target{Name: "proxied", Host: "proxied", SSHConfig: true, ProxyJump: "bastion"}, connector.Target{
			Name: "proxied", Host: "10.2.0.2", OriginalHost: "proxied", SSHConfig: true, ProxyJump: "bastion",
			Jumps: []connector.Hop{{Name: "bastion", Host: "10.0.0.5", IdentityFiles: []string{dir + "/bastion.key"}}},
		}},
		{"the target turns jump hosts off", connector.Target{Name: "jumped", Host: "jumped", SSHConfig: true, ProxyJump: "none"}, connector.Target{
			Name: "jumped", Host: "10.1.0.9", OriginalHost: "jumped", SSHConfig: true, ProxyJump: "none",
		}},
	}
	defaults := defaultIdentityFiles(t, home)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Where the configuration names no identity file, OpenSSH's
			// default files apply, as this ssh lists them.
			want := tt.want
			if want.IdentityFiles == nil {
				want.IdentityFiles, want.DefaultIdentityFiles = defaults, true
			}
			want.Jumps = slices.Clone(want.Jumps)
			for i := range want.Jumps {
				if want.Jumps[i].IdentityFiles == nil {
					want.Jumps[i].IdentityFiles, want.Jumps[i].DefaultIdentityFiles = defaults, true
				}
			}
			got, res, err := r.Resolve(t.Context(), tt.in)
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if res.SSHConfig != connector.SSHConfigRead {
				t.Errorf("resolution = %+v", res)
			}
			if diff := cmp.Diff(want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("resolved target (-want +got):\n%s", diff)
			}
			// What was taken from the configuration is what ssh itself
			// prints for the host.
			printed := sshG(t, config, tt.in.Host)
			if res.Sources[connector.SettingHost] == connector.SourceSSHConfig && printed.first("hostname") != got.Host {
				t.Errorf("host %q, ssh -G says %q", got.Host, printed.first("hostname"))
			}
			if res.Sources[connector.SettingUser] == connector.SourceSSHConfig && printed.first("user") != got.User {
				t.Errorf("user %q, ssh -G says %q", got.User, printed.first("user"))
			}
		})
	}
}

// defaultIdentityFiles lists OpenSSH's default identity files, as the
// ssh client here prints them, with ~ expanded.
func defaultIdentityFiles(t *testing.T, home string) []string {
	t.Helper()
	var out []string
	for _, f := range sshG(t, "none", "x").all("identityfile") {
		out = append(out, filepath.Join(home, strings.TrimPrefix(f, "~/")))
	}
	return out
}

// systemFilesEnv allows TestUserInSystemFiles to write the user's
// ~/.ssh/config and the system-wide ssh_config.d: only in a throwaway
// container.
const systemFilesEnv = "LEMANO_TEST_WRITE_SSH_FILES"

// TestUserInSystemFiles is TestUserLikeTheDefault with ssh's own files:
// the user's ~/.ssh/config and the system-wide file, whose path is
// compiled into ssh.
func TestUserInSystemFiles(t *testing.T) {
	if os.Getenv(systemFilesEnv) != "1" {
		t.Skip("writes ~/.ssh/config and /etc/ssh/ssh_config.d: set " + systemFilesEnv + "=1 in a throwaway container")
	}
	local := sshG(t, "none", "x").first("user")
	home := homeDir(t)
	if err := os.MkdirAll(filepath.Join(home, ".ssh", "conf.d"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(path, content string) {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, ".ssh", "config"), "Include conf.d/*.conf\nHost same\n  User "+local+"\n")
	write(filepath.Join(home, ".ssh", "conf.d", "inc.conf"), "Host inc-same\n  User "+local+"\n")
	if err := os.MkdirAll("/etc/ssh/ssh_config.d", 0o755); err != nil { //nolint:gosec // a throwaway container only
		t.Fatal(err)
	}
	write("/etc/ssh/ssh_config.d/zz-lemano-test.conf", "Host sys-same\n  User "+local+"\n")
	r := New(Options{})
	for _, tc := range []struct {
		host string
		set  bool
	}{{"same", true}, {"inc-same", true}, {"sys-same", true}, {"unset", false}} {
		got, res, err := r.Resolve(t.Context(), connector.Target{Name: tc.host, Host: tc.host, SSHConfig: true})
		if err != nil {
			t.Fatalf("%s: %v", tc.host, err)
		}
		if set := res.Sources[connector.SettingUser] == connector.SourceSSHConfig; set != tc.set || len(res.Notes) > 0 {
			t.Errorf("%s: user %q from %s, notes %v; want set %v", tc.host, got.User, res.Sources[connector.SettingUser], res.Notes, tc.set)
		}
	}
}

// sshG runs ssh -G on the fixture.
func sshG(t *testing.T, config, host string) settings {
	t.Helper()
	var out bytes.Buffer
	cmd := exec.Command("ssh", "-G", "-F", config, "--", host) //nolint:gosec // the test's own fixture and hosts
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("ssh -G %s: %v", host, err)
	}
	return parse(out.Bytes())
}

func TestResolveLoopWithOpenSSH(t *testing.T) {
	r, _ := openSSH(t)
	_, _, err := r.Resolve(t.Context(), connector.Target{Name: "loop1", Host: "loop1", SSHConfig: true})
	if !errors.Is(err, connector.ErrSSHConfig) || !strings.Contains(err.Error(), "loop") {
		t.Errorf("error = %v, want a loop of ProxyJump settings", err)
	}
}

// TestUserLikeTheDefault checks the case the comparison with -F none
// cannot see: a User equal to the local user name, which is also
// OpenSSH's default. It is told apart from an unset User, set directly,
// in a Match final block, through an Include, or not at all.
func TestUserLikeTheDefault(t *testing.T) {
	r, config := openSSH(t)
	local := sshG(t, "none", "x").first("user")
	dir := filepath.Dir(config)
	if err := os.WriteFile(filepath.Join(dir, "conf.d", "user.conf"), []byte("Host inc-same\n  User "+local+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := "Include " + dir + "/conf.d/*.conf\n" +
		"Host same\n  User " + local + "\n" +
		"Host fin\n  HostName fin.example\n" +
		"Match final host fin.example\n  User " + local + "\n" +
		"Match canonical host canon\n  User " + local + "\n"
	if err := os.WriteFile(config, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		host string
		set  bool
	}{
		{"same", true}, {"inc-same", true}, {"fin", true}, {"unset", false},
		// A Match canonical block applies only in a final pass, which
		// this configuration makes for every host (it has a Match final
		// block), as ssh itself does.
		{"canon", true},
	} {
		got, res, err := r.Resolve(t.Context(), connector.Target{Name: tc.host, Host: tc.host, SSHConfig: true})
		if err != nil {
			t.Fatalf("%s: %v", tc.host, err)
		}
		if tc.set && (got.User != local || res.Sources[connector.SettingUser] != connector.SourceSSHConfig) {
			t.Errorf("%s: user = %q from %s; want %q from the ssh configuration", tc.host, got.User, res.Sources[connector.SettingUser], local)
		}
		if !tc.set && (got.User != "" || res.Sources[connector.SettingUser] != connector.SourceDefault) {
			t.Errorf("%s: user = %q from %s; want Lemano's default", tc.host, got.User, res.Sources[connector.SettingUser])
		}
		if len(res.Notes) > 0 {
			t.Errorf("%s: notes %v", tc.host, res.Notes)
		}
	}
	// Without a final pass, a Match canonical block never applies, and the
	// comparison must not make one.
	if err := os.WriteFile(config, []byte("Match canonical host canon\n  User "+local+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, res, err := r.Resolve(t.Context(), connector.Target{Name: "canon", Host: "canon", SSHConfig: true})
	if err != nil || got.User != "" || res.Sources[connector.SettingUser] != connector.SourceDefault || len(res.Notes) > 0 {
		t.Errorf("canon without a final pass: user %q from %s, %v; want Lemano's default", got.User, res.Sources[connector.SettingUser], err)
	}
	// The comparison file is removed.
	if left, _ := filepath.Glob(filepath.Join(os.TempDir(), "lemano-ssh-config-*")); len(left) > 0 {
		t.Errorf("comparison files left behind: %v", left)
	}
}
