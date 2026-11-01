// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// stepEnv is a host for the facts step: fake tools, files under a root,
// and a PATH that holds only basic tools and those fakes.
type stepEnv struct {
	// Tools maps a command to the body of a sh script that stands for it.
	Tools map[string]string
	// Files maps a path under the root to its content.
	Files map[string]string
	// Old lists paths under the root (files or folders) whose modification
	// time is set to 2001 after the files are written.
	Old []string
	// Env holds extra environment variables, as NAME=value.
	Env []string
}

var factsBasicTools = []string{
	"sh", "awk", "sed", "grep", "base64", "tr", "sort", "cut", "uniq", "cat", "wc",
	"head", "tail", "date", "id", "timeout", "env", "readlink", "basename", "dirname", "touch", "find",
}

type stepFacts struct {
	// Values holds the facts printed, by name.
	Values map[string]string
	// Errors holds the fact errors, as scope and message.
	Errors map[string]string
}

// runFactsStep runs the facts step under the built-in helper library.
func runFactsStep(t *testing.T, env stepEnv) stepFacts {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the facts step targets Linux")
	}
	set := builtinKinds(t)
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "bin")
	root := filepath.Join(tmp, "root")
	for _, d := range []string{bin, root} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range env.Tools {
		script := "#!/bin/sh\n" + body + "\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil { //nolint:gosec // a test's fake tool must be executable
			t.Fatal(err)
		}
	}
	for _, name := range factsBasicTools {
		if _, faked := env.Tools[name]; faked {
			continue
		}
		if p, err := exec.LookPath(name); err == nil {
			if err := os.Symlink(p, filepath.Join(bin, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for path, content := range env.Files {
		p := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, path := range env.Old {
		if err := os.Chtimes(filepath.Join(root, filepath.FromSlash(path)), old, old); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	cmd := exec.CommandContext(ctx, sh, "-c", "set -eu\n"+set.Helpers()+"\n"+factsStep) //nolint:gosec // the embedded step under test
	cmd.Env = append([]string{"PATH=" + bin, "LC_ALL=C", "LEMANO_ROOT=" + root, "LEMANO_COMMAND_TIMEOUT=30"}, env.Env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("facts step failed: %v\nstderr:\n%s", err, stderr.String())
	}
	got := stepFacts{Values: map[string]string{}, Errors: map[string]string{}}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(line, "\t")
		dec := func(s string) string {
			b, err := base64.StdEncoding.DecodeString(s)
			if err != nil {
				t.Fatalf("not base64: %q", s)
			}
			return string(b)
		}
		switch {
		case f[0] == "F" && len(f) == 3:
			got.Values[f[1]] = dec(f[2])
		case f[0] == "E" && len(f) == 4 && f[1] == FactsKind:
			got.Errors[dec(f[2])] = dec(f[3])
		}
	}
	return got
}

func uname(release, machine string) string {
	return `case $1 in -r) echo ` + release + `;; -m) echo ` + machine + `;; -n) echo host;; esac`
}

func debianEnv(running string, installed ...string) stepEnv {
	var list strings.Builder
	for _, k := range installed {
		list.WriteString("ii  linux-image-" + k + "\n")
	}
	return stepEnv{
		Tools: map[string]string{
			"uname":      uname(running, "x86_64"),
			"dpkg-query": "cat <<'EOF'\n" + list.String() + "EOF",
			"id":         "echo 0",
		},
	}
}

func TestFactsRebootRequiredDebian(t *testing.T) {
	tests := []struct {
		name    string
		running string
		kernels []string
		files   map[string]string
		want    string
	}{
		{"a newer kernel is installed", "6.1.0-27-amd64", []string{"6.1.0-27-amd64", "6.1.0-28-amd64"}, nil, "true"},
		{"the running kernel is the newest", "6.1.0-28-amd64", []string{"6.1.0-27-amd64", "6.1.0-28-amd64"}, nil, "false"},
		{"versions are compared as numbers", "6.1.0-9-amd64", []string{"6.1.0-9-amd64", "6.1.0-28-amd64"}, nil, "true"},
		{"another flavour does not compete", "6.1.0-28-amd64", []string{"6.1.0-28-amd64", "6.1.0-30-cloud-amd64"}, nil, "false"},
		{"the running kernel is not installed", "6.6.87-microsoft-standard-WSL2", []string{"6.1.0-28-amd64"}, nil, "unknown"},
		{"no kernel package at all", "6.1.0-28-amd64", nil, nil, "unknown"},
		{"the marker file says yes", "6.1.0-28-amd64", []string{"6.1.0-28-amd64"}, map[string]string{"var/run/reboot-required": ""}, "true"},
		{"the marker file says yes without kernels", "6.1.0-28-amd64", nil, map[string]string{"var/run/reboot-required": ""}, "true"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := debianEnv(tt.running, tt.kernels...)
			env.Files = tt.files
			got := runFactsStep(t, env)
			if got.Values[FactRebootRequired] != tt.want {
				t.Errorf("rebootRequired = %q, want %q", got.Values[FactRebootRequired], tt.want)
			}
		})
	}
}

// dpkg-query exits with 1 when one of its patterns matches no package,
// and still prints the others: that is not a failure.
func TestFactsKernelsWhenAPatternMatchesNothing(t *testing.T) {
	env := debianEnv("6.1.0-27-amd64", "6.1.0-27-amd64", "6.1.0-28-amd64")
	env.Tools["dpkg-query"] += "\nexit 1"
	got := runFactsStep(t, env)
	if got.Values[FactKernelInstalled] != "6.1.0-27-amd64\n6.1.0-28-amd64" || got.Errors[FactKernelInstalled] != "" {
		t.Errorf("kernel.installed = %q, error %q", got.Values[FactKernelInstalled], got.Errors[FactKernelInstalled])
	}
	if got.Values[FactRebootRequired] != "true" {
		t.Errorf("rebootRequired = %q, want true", got.Values[FactRebootRequired])
	}

	env.Tools["dpkg-query"] = "exit 2"
	got = runFactsStep(t, env)
	if got.Errors[FactKernelInstalled] == "" || got.Values[FactRebootRequired] != unknownValue {
		t.Errorf("a failing dpkg-query: errors %v, rebootRequired %q; want an error and unknown", got.Errors, got.Values[FactRebootRequired])
	}
}

func TestFactsRebootRequiredRHEL(t *testing.T) {
	// A fake dnf that records that it ran: the step must never call it.
	ran := filepath.Join(t.TempDir(), "dnf-ran")
	rpm := func(kernels ...string) string {
		var b strings.Builder
		b.WriteString("cat <<'EOF'\n")
		for _, k := range kernels {
			b.WriteString("kernel " + k + "\nkernel-core " + k + "\nbash 5.1.8-9.el9.x86_64\n")
		}
		b.WriteString("EOF")
		return b.String()
	}
	tests := []struct {
		name    string
		running string
		kernels []string
		want    string
	}{
		{"a newer kernel is installed", "5.14.0-503.el9.x86_64", []string{"5.14.0-503.el9.x86_64", "5.14.0-570.12.1.el9_6.x86_64"}, "true"},
		{"the running kernel is the newest", "5.14.0-570.12.1.el9_6.x86_64", []string{"5.14.0-503.el9.x86_64", "5.14.0-570.12.1.el9_6.x86_64"}, "false"},
		{"the running kernel is not installed", "6.6.87-microsoft-standard-WSL2", []string{"5.14.0-503.el9.x86_64"}, "unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := runFactsStep(t, stepEnv{Tools: map[string]string{
				"uname":         uname(tt.running, "x86_64"),
				"rpm":           rpm(tt.kernels...),
				"id":            "echo 0",
				"dnf":           "touch " + ran,
				"needs-restart": "touch " + ran,
			}})
			if got.Values[FactRebootRequired] != tt.want {
				t.Errorf("rebootRequired = %q, want %q", got.Values[FactRebootRequired], tt.want)
			}
			if got.Values[FactUpdatesPending] != ReasonNeedsDnf || got.Values[FactUpdatesSecurity] != ReasonNeedsDnf {
				t.Errorf("updates = %q and %q, want both %s", got.Values[FactUpdatesPending], got.Values[FactUpdatesSecurity], ReasonNeedsDnf)
			}
			if _, err := os.Stat(ran); err == nil {
				t.Error("the step ran dnf, which writes on the host")
			}
		})
	}
}

// dnfListing is what dnf check-update prints: a blank line, a line per
// package, then the obsoleting packages, which are not counted.
const dnfListing = `
bash.x86_64                  5.1.8-9.el9_8        baseos
kernel.x86_64                5.14.0-570.el9_8     baseos
openssl.x86_64               1:3.5.8-2.el9_8      baseos

Obsoleting Packages
newname.x86_64               1.0-1.el9            baseos
    oldname.x86_64           0.9-1.el9            @System
`

// updatesEnvRHEL is a RHEL-family host for the update counts: fake id,
// setpriv and dnf, the last two writing their arguments to log. idTable
// maps "id" arguments to answers; dnfBody is the body of the fake dnf.
func updatesEnvRHEL(log, dnfBody string, idTable map[string]string, withSetpriv bool) stepEnv {
	var ids strings.Builder
	ids.WriteString("case \"$*\" in\n")
	for args, answer := range idTable {
		ids.WriteString("'" + args + "') echo " + answer + " ;;\n")
	}
	ids.WriteString("*) exit 1 ;;\nesac")
	env := stepEnv{Tools: map[string]string{
		"uname": uname("5.14.0-570.el9_8.x86_64", "x86_64"),
		"rpm":   "echo kernel 5.14.0-570.el9_8.x86_64",
		"id":    ids.String(),
		"dnf":   `echo "dnf $*" >> ` + log + "\n" + dnfBody,
	}}
	if withSetpriv {
		env.Tools["setpriv"] = `echo "setpriv $*" >> ` + log + `
while [ "$1" != "--" ]; do shift; done
shift
exec "$@"`
	}
	return env
}

func TestFactsUpdatesRHEL(t *testing.T) {
	listing := "cat <<'EOF'" + dnfListing + "EOF\n"
	dnfCounts := `case "$*" in
*--security*) printf '\nopenssl.x86_64 1:3.5.8-2.el9_8 baseos\n'; exit 100 ;;
esac
` + listing + "exit 100"
	root := map[string]string{"-u": "0", "-u -- alice": "1000", "-g -- alice": "1000", "-u -- nobody": "65534", "-g -- nobody": "65534", "-u -- root": "0", "-g -- root": "0"}
	user := map[string]string{"-u": "1000"}
	tests := []struct {
		name         string
		ids          map[string]string
		sudoUser     string
		noSetpriv    bool
		dnf          string
		wantPending  string
		wantSecurity string
		wantRan      []string
	}{
		{"root through sudo runs as the login user", root, "alice", false, dnfCounts, "3", "1", []string{
			"setpriv --reuid=1000 --regid=1000 --init-groups -- dnf -C -q --setopt=logfilelevel=0 check-update", "dnf -C -q --setopt=logfilelevel=0 check-update",
			"setpriv --reuid=1000 --regid=1000 --init-groups -- dnf -C -q --setopt=logfilelevel=0 check-update --security", "dnf -C -q --setopt=logfilelevel=0 check-update --security"}},
		{"a root login runs as nobody", root, "", false, dnfCounts, "3", "1", []string{
			"setpriv --reuid=65534 --regid=65534 --init-groups -- dnf -C -q --setopt=logfilelevel=0 check-update", "dnf -C -q --setopt=logfilelevel=0 check-update",
			"setpriv --reuid=65534 --regid=65534 --init-groups -- dnf -C -q --setopt=logfilelevel=0 check-update --security", "dnf -C -q --setopt=logfilelevel=0 check-update --security"}},
		{"sudo from root runs as nobody", root, "root", false, dnfCounts, "3", "1", []string{
			"setpriv --reuid=65534 --regid=65534 --init-groups -- dnf -C -q --setopt=logfilelevel=0 check-update", "dnf -C -q --setopt=logfilelevel=0 check-update",
			"setpriv --reuid=65534 --regid=65534 --init-groups -- dnf -C -q --setopt=logfilelevel=0 check-update --security", "dnf -C -q --setopt=logfilelevel=0 check-update --security"}},
		{"an ordinary login runs dnf itself", user, "", true, dnfCounts, "3", "1",
			[]string{"dnf -C -q --setopt=logfilelevel=0 check-update", "dnf -C -q --setopt=logfilelevel=0 check-update --security"}},
		{"no update", user, "", true, "exit 0", "0", "0", nil},
		{"no cache", user, "", true, "echo \"Error: Cache-only enabled but no cache for 'baseos'\" >&2; exit 1", ReasonNoDnfCache, ReasonNoDnfCache, nil},
		{"another failure", user, "", true, "echo boom >&2; exit 1", unknownValue, unknownValue, nil},
		{"root without setpriv", root, "alice", true, dnfCounts, ReasonNeedsDnf, ReasonNeedsDnf, nil},
		{"root without an account", map[string]string{"-u": "0"}, "alice", false, dnfCounts, ReasonNeedsDnf, ReasonNeedsDnf, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log := filepath.Join(t.TempDir(), "log")
			env := updatesEnvRHEL(log, tt.dnf, tt.ids, !tt.noSetpriv)
			if tt.sudoUser != "" {
				env.Env = []string{"SUDO_USER=" + tt.sudoUser}
			}
			got := runFactsStep(t, env)
			if got.Values[FactUpdatesPending] != tt.wantPending || got.Values[FactUpdatesSecurity] != tt.wantSecurity {
				t.Errorf("updates = %q pending, %q security; want %q and %q", got.Values[FactUpdatesPending], got.Values[FactUpdatesSecurity], tt.wantPending, tt.wantSecurity)
			}
			ran, _ := os.ReadFile(log) //nolint:gosec // written by the fake tools of this test
			var calls []string
			setprivs, dnfs := 0, 0
			for _, l := range strings.Split(strings.TrimSpace(string(ran)), "\n") {
				if l == "" {
					continue
				}
				calls = append(calls, l)
				if strings.HasPrefix(l, "setpriv ") {
					setprivs++
				} else {
					dnfs++
				}
			}
			if tt.wantRan != nil && !cmp.Equal(calls, tt.wantRan) {
				t.Errorf("ran (-want +got):\n%s", cmp.Diff(tt.wantRan, calls))
			}
			// Whatever the account, a step that is root never runs dnf
			// itself: each dnf comes from a setpriv.
			if tt.ids["-u"] == "0" && dnfs != setprivs {
				t.Errorf("%d dnf runs and %d setpriv runs as root; every dnf must be run by setpriv:\n%s", dnfs, setprivs, ran)
			}
		})
	}
}

func TestFactsUpdatesDebian(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "args")
	env := debianEnv("6.1.0-28-amd64", "6.1.0-28-amd64")
	env.Tools["apt-get"] = `echo "$*" > ` + argsFile + `
cat <<'EOF'
Reading package lists...
Inst perl-base [5.36.0-7+deb12u3] (5.36.0-7+deb12u4 Debian-Security:12/oldstable-security [amd64])
Inst tzdata [2026c-0+deb12u1] (2026e-0+deb12u1 Debian:12.13/oldstable-updates [all])
Inst libssl3t64 [3.0.13-0ubuntu3.4] (3.0.13-0ubuntu3.5 Ubuntu:24.04/noble-updates, Ubuntu:24.04/noble-security [amd64])
Inst libfoo-security [1.0] (1.1 Debian:12.13/stable [amd64])
Inst esm-pkg [1] (2 UbuntuESMApps:24.04/noble-apps-security [amd64])
Conf perl-base (5.36.0-7+deb12u4 Debian-Security:12/oldstable-security [amd64])
EOF`
	got := runFactsStep(t, env)
	if got.Values[FactUpdatesPending] != "5" || got.Values[FactUpdatesSecurity] != "3" {
		t.Errorf("updates = %q pending, %q security; want 5 and 3", got.Values[FactUpdatesPending], got.Values[FactUpdatesSecurity])
	}
	args, err := os.ReadFile(argsFile) //nolint:gosec // written by the fake tool of this test
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"-s", "Dir::Log::Planner=", "upgrade"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("apt-get ran with %q, want %q among its arguments (the simulation must not write its planner log)", args, want)
		}
	}
}

func TestFactsUpdatesUnknownWithoutPackageManager(t *testing.T) {
	got := runFactsStep(t, stepEnv{Tools: map[string]string{"uname": uname("6.1.0", "x86_64"), "id": "echo 0"}})
	if got.Values[FactUpdatesPending] != unknownValue || got.Values[FactUpdatesSecurity] != unknownValue || got.Values[FactRebootRequired] != unknownValue {
		t.Errorf("facts = %v, want updates and rebootRequired unknown", got.Values)
	}
}

// A host outside the Debian and RHEL families has no package manager the
// step reads: no installed kernel is known, which is no failure, so the
// pass can stay complete (the Package kind says "not supported on this
// host" the same way).
func TestFactsKernelsWithoutPackageManager(t *testing.T) {
	got := runFactsStep(t, stepEnv{Tools: map[string]string{"uname": uname("6.1.0", "x86_64"), "id": "echo 0"}})
	if v, ok := got.Values[FactKernelInstalled]; !ok || v != "" {
		t.Errorf("kernel.installed = %q (reported %v), want an empty value", v, ok)
	}
	if e := got.Errors[FactKernelInstalled]; e != "" {
		t.Errorf("kernel.installed has the error %q, want none", e)
	}
}

func TestFactsSSHEffective(t *testing.T) {
	sshd := `cat <<'EOF'
port 22
permitrootlogin without-password
passwordauthentication no
acceptenv LANG
acceptenv LC_*
authorizedkeyscommand /usr/local/bin/keys --token hunter2-secret
authorizedkeyscommanduser nobody
authorizedprincipalscommand /usr/local/bin/principals --token hunter2-secret
subsystem sftp /usr/lib/openssh/sftp-server -l INFO
forcecommand /usr/local/bin/backup --password hunter2-secret
versionaddendum hunter2-secret
setenv API_KEY=hunter2-secret
EOF`
	got := runFactsStep(t, stepEnv{Tools: map[string]string{"sshd": sshd, "id": "echo 0"}})
	if got.Values[FactSSHPermitRootLogin] != "without-password" {
		t.Errorf("ssh.permitRootLogin = %q", got.Values[FactSSHPermitRootLogin])
	}
	// The step sends every setting as sshd prints it, over the session.
	sent := got.Values[FactSSHEffective]
	if !strings.Contains(sent, "forcecommand /usr/local/bin/backup --password hunter2-secret") ||
		!strings.Contains(sent, "subsystem sftp /usr/lib/openssh/sftp-server -l INFO") {
		t.Errorf("ssh.effective = %q, want each setting as sshd printed it", sent)
	}

	// The document keeps those that hold a command or free text as keyed
	// hashes: no secret token is left in it.
	b := newBuilder(testInput())
	b.fact(FactSSHEffective, []byte(sent))
	want := map[string][]string{
		"port": {"22"}, "permitrootlogin": {"without-password"}, "passwordauthentication": {"no"},
		"acceptenv":                   {"LANG", "LC_*"},
		"authorizedkeyscommand":       {testSeal([]byte("/usr/local/bin/keys --token hunter2-secret"))},
		"authorizedkeyscommanduser":   {"nobody"},
		"authorizedprincipalscommand": {testSeal([]byte("/usr/local/bin/principals --token hunter2-secret"))},
		"subsystem":                   {"sftp " + testSeal([]byte("/usr/lib/openssh/sftp-server -l INFO"))},
		"forcecommand":                {testSeal([]byte("/usr/local/bin/backup --password hunter2-secret"))},
		"versionaddendum":             {testSeal([]byte("hunter2-secret"))},
		"setenv":                      {testSeal([]byte("API_KEY=hunter2-secret"))},
	}
	if b.doc.Facts.SSH == nil {
		t.Fatalf("no ssh facts; errors %+v", b.doc.Errors)
	}
	if diff := cmp.Diff(want, b.doc.Facts.SSH.Effective); diff != "" {
		t.Errorf("ssh.effective (-want +got):\n%s", diff)
	}
	doc, err := json.Marshal(b.finish())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(doc), "hunter2") {
		t.Error("a command line or a value that may hold a secret is in the document")
	}
}

func TestFactsSSHNeedsRoot(t *testing.T) {
	got := runFactsStep(t, stepEnv{Tools: map[string]string{"sshd": "echo permitrootlogin no", "id": "echo 1000"}})
	for _, scope := range []string{FactSSHPermitRootLogin, FactSSHEffective} {
		if got.Errors[scope] != "permission denied" {
			t.Errorf("%s: error %q, want permission denied", scope, got.Errors[scope])
		}
		if _, ok := got.Values[scope]; ok {
			t.Errorf("%s was reported without root", scope)
		}
	}
}
