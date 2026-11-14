// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build integration

package integration

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/discovery"
)

// TestLabHosts checks that the lab started the hosts it should have, and
// that its target files are what the engine accepts.
func TestLabHosts(t *testing.T) {
	// lab/up.sh always writes the list of skipped hosts, even empty; a state
	// folder without it holds other targets (the VM of lab/vm/seed.sh).
	if _, err := os.Stat(filepath.Join(stateDir(t), "skipped")); errors.Is(err, fs.ErrNotExist) {
		t.Skip("not the container lab: no list of skipped hosts from lab/up.sh")
	}
	skipped := skippedHosts(t)
	have := map[string]bool{}
	for _, h := range labHosts(t) {
		have[h.name] = true
	}
	for name := range platforms {
		if reason, ok := skipped[name]; ok {
			t.Logf("%s was not started: %s", name, reason)
			continue
		}
		if !have[name] {
			t.Errorf("no target file for lab host %s", name)
		}
	}
}

// TestIdentityPass checks that on every host a pass connects,
// pins the host key, runs the identity script and gets a complete
// discovery document with the facts of the platform.
func TestIdentityPass(t *testing.T) {
	forEachHost(t, func(t *testing.T, h labHost) {
		id := runIdentity(t, h)
		doc := id.doc

		if !id.hostKey.NewlyPinned {
			t.Errorf("first contact: host key not reported as newly pinned")
		}
		if p, ok := platforms[h.name]; ok && p.user != "root" {
			// Without root, sshd -T cannot run; every other fact is read.
			want := []discovery.Error{
				{Kind: "fact", Scope: discovery.FactSSHPermitRootLogin, Message: "permission denied", Reason: discovery.ReasonPermissionDenied},
				{Kind: "fact", Scope: discovery.FactSSHEffective, Message: "permission denied", Reason: discovery.ReasonPermissionDenied},
			}
			if !slices.Equal(doc.Errors, want) {
				t.Errorf("errors = %+v, want only %+v", doc.Errors, want)
			}
		} else if doc.Result != discovery.ResultComplete || len(doc.Errors) != 0 {
			t.Errorf("result = %q, errors = %+v; want a complete pass without errors", doc.Result, doc.Errors)
		}
		f := doc.Facts
		if f.HostKeySHA256 != id.hostKey.Fingerprint {
			t.Errorf("hostKeySha256 = %q, want the connection's %q", f.HostKeySHA256, id.hostKey.Fingerprint)
		}
		if f.Hostname != h.name {
			t.Errorf("hostname = %q, want %q", f.Hostname, h.name)
		}
		if f.MachineAppID == "" || f.BootAppID == "" {
			t.Errorf("machineAppId = %q, bootAppId = %q; want both set", f.MachineAppID, f.BootAppID)
		}
		if f.Arch == "" || f.Kernel == nil || f.Kernel.Running == "" || f.UptimeSeconds == nil {
			t.Errorf("arch = %q, kernel = %+v, uptime = %v; want all set", f.Arch, f.Kernel, f.UptimeSeconds)
		}
		if f.OS == nil {
			t.Fatalf("no os facts")
		}

		want, known := platforms[h.name]
		if !known {
			return
		}
		if f.OS.ID != want.osID {
			t.Errorf("os.id = %q, want %q", f.OS.ID, want.osID)
		}
		if !strings.HasPrefix(f.OS.VersionID, want.versionPrefix) {
			t.Errorf("os.versionId = %q, want it to start with %q", f.OS.VersionID, want.versionPrefix)
		}
		if f.Family != want.family {
			t.Errorf("family = %q, want %q", f.Family, want.family)
		}
		if want.idLike != "" && !slices.Contains(f.OS.IDLike, want.idLike) {
			t.Errorf("os.idLike = %v, want it to hold %q", f.OS.IDLike, want.idLike)
		}
		if f.OS.PrettyName == "" {
			t.Errorf("os.prettyName is empty")
		}
		wantPrivilege := discovery.PrivilegeRoot
		if want.user != "root" {
			wantPrivilege = discovery.PrivilegeUser
		}
		if doc.Privilege != wantPrivilege {
			t.Errorf("privilege = %q, want %q", doc.Privilege, wantPrivilege)
		}
		t.Logf("%s: %s, family %s, kernel %s, privilege %s", h.name, f.OS.PrettyName, f.Family, f.Kernel.Running, doc.Privilege)
	})
}

// TestMachineIDsDiffer shows that every lab host has its own identity: the
// images ship an empty /etc/machine-id, so systemd makes one at the first
// boot of each container, and the SSH host keys are made at first boot too.
// The two Debian 12 hosts run the same image content and must still differ.
func TestMachineIDsDiffer(t *testing.T) {
	hosts := labHosts(t)
	if len(hosts) < 2 {
		t.Skip("needs at least two lab hosts")
	}
	machines := map[string]string{}
	hostKeys := map[string]string{}
	for _, h := range hosts {
		id := runIdentity(t, h)
		if other, dup := machines[id.doc.Facts.MachineAppID]; dup {
			t.Errorf("%s and %s have the same machineAppId", h.name, other)
		}
		machines[id.doc.Facts.MachineAppID] = h.name
		if other, dup := hostKeys[id.hostKey.Fingerprint]; dup {
			t.Errorf("%s and %s have the same SSH host key", h.name, other)
		}
		hostKeys[id.hostKey.Fingerprint] = h.name
	}
}

// TestAppSpecificIDMatchesSystemd checks the engine's own derivation of the
// application-specific machine ID against systemd-id128 on every host: the
// fallback for hosts without systemd-id128 must give the same value.
func TestAppSpecificIDMatchesSystemd(t *testing.T) {
	forEachHost(t, func(t *testing.T, h labHost) {
		s := openSession(t, newConnector(t, knownHostsPath(t), true), h)
		// /etc/machine-id is world-readable, so no sudo is needed. The raw
		// ID is used in this test only to compute the value, and is never
		// printed.
		out, res := runScript(t, s,
			"systemd-id128 machine-id --uuid --app-specific="+discovery.AppID+"\ncat /etc/machine-id\n",
			connector.SudoNever)
		if res.ExitStatus != 0 {
			t.Fatalf("exit status %d; stderr: %q", res.ExitStatus, res.Stderr)
		}
		lines := strings.Fields(out)
		if len(lines) != 2 {
			t.Fatalf("got %d output fields, want 2", len(lines))
		}
		raw, err := discovery.ParseID128(lines[1])
		if err != nil {
			t.Fatalf("the host's machine ID: %v", err)
		}
		app, err := discovery.ParseID128(discovery.AppID)
		if err != nil {
			t.Fatalf("application ID: %v", err)
		}
		derived, err := discovery.AppSpecificID(raw, app)
		if err != nil {
			t.Fatalf("derive: %v", err)
		}
		if got, want := derived.String(), lines[0]; got != want {
			t.Errorf("AppSpecificID = %s, systemd-id128 says %s", got, want)
		}
	})
}

// TestPrivilege checks that the pass runs as root through sudo -n
// where lemano may, and falls back to the login user where it may not,
// without failing, unless root is required.
func TestPrivilege(t *testing.T) {
	forEachHost(t, func(t *testing.T, h labHost) {
		want, known := platforms[h.name]
		if !known {
			t.Skip("no expectation for this host")
		}
		s := openSession(t, newConnector(t, knownHostsPath(t), true), h)

		out, res := runScript(t, s, "id -un\n", connector.SudoIfPermitted)
		if got := strings.TrimSpace(out); got != want.user {
			t.Errorf("a script run with sudo if permitted ran as %q, want %q", got, want.user)
		}
		wantPrivilege := connector.PrivilegeRoot
		if want.user != "root" {
			wantPrivilege = connector.PrivilegeUser
		}
		if res.Privilege != wantPrivilege {
			t.Errorf("privilege = %q, want %q", res.Privilege, wantPrivilege)
		}

		_, err := s.Run(t.Context(), connector.Request{Script: []byte("id -un\n"), Sudo: connector.SudoRequired})
		if want.user == "root" && err != nil {
			t.Errorf("sudo required: %v, want success", err)
		}
		if want.user != "root" && !errors.Is(err, connector.ErrSudoNotPermitted) {
			t.Errorf("sudo required without a sudo rule: %v, want %v", err, connector.ErrSudoNotPermitted)
		}
	})
}
