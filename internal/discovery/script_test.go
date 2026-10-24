// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestIdentityScript(t *testing.T) {
	got, err := IdentityScript(testPass)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(got, []byte("LEMANO_PASS_ID="+testPass+"\n")) {
		t.Errorf("script does not start with the pass ID assignment")
	}
	for _, bad := range []string{"", "pass 1", "pass;reboot", "pass'1", "$(id)", "pass\n1", strings.Repeat("a", 129)} {
		if _, err := IdentityScript(bad); err == nil {
			t.Errorf("IdentityScript(%q) accepted the pass ID", bad)
		}
	}
}

// TestScriptConstants keeps the script and the engine in step.
func TestScriptConstants(t *testing.T) {
	for _, want := range []string{
		"\nwire_version=1\n",
		"\nscript_version=" + ScriptVersion + "\n",
		"\napp_id=" + AppID + "\n",
		"\nset -eu\n",
		"\nLC_ALL=C\n",
	} {
		if !strings.Contains(identityScript, want) {
			t.Errorf("identity script lacks %q", strings.TrimSpace(want))
		}
	}
	if strings.Contains(identityScript, "\r") {
		t.Error("identity script has carriage returns; sh would fail on the host")
	}
	for _, name := range []string{wireMachineIDRaw, wireBootIDRaw} {
		if !strings.Contains(identityScript, " "+name+" ") {
			t.Errorf("identity script does not send %s", name)
		}
	}
}

// findShells returns the POSIX shells available for testing: sh, and dash
// when present (dash is the strictest common /bin/sh).
func findShells(t *testing.T) []string {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the identity script targets Linux")
	}
	var shells []string
	for _, name := range []string{"sh", "dash"} {
		if p, err := exec.LookPath(name); err == nil {
			shells = append(shells, p)
		}
	}
	if len(shells) == 0 {
		t.Skip("no POSIX shell found")
	}
	return shells
}

func TestScriptSyntax(t *testing.T) {
	for _, sh := range findShells(t) {
		cmd := exec.Command(sh, "-n") //nolint:gosec // sh is a shell found by LookPath; the script is the embedded one
		cmd.Stdin = strings.NewReader(identityScript)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s -n: %v\n%s", sh, err, out)
		}
	}
}

// TestScriptSmoke runs the identity script on the machine running the
// tests and builds a document from its output. Facts that need files the
// test machine may lack (a machine ID in a container) may fail, but the
// stream must be whole and well formed. Only the built document is ever
// printed, never the raw stream.
func TestScriptSmoke(t *testing.T) {
	sch := compileSchema(t)
	script, err := IdentityScript(testPass)
	if err != nil {
		t.Fatal(err)
	}
	for _, sh := range findShells(t) {
		t.Run(filepath.Base(sh), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, sh, "-s")
			cmd.Stdin = bytes.NewReader(script)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("%s -s: %v (stderr: %d bytes)", sh, err, stderr.Len())
			}
			if stderr.Len() > 0 {
				t.Errorf("script wrote %d bytes to standard error", stderr.Len())
			}
			in := testInput()
			in.EndedAt = time.Now()
			d, err := Build(ctx, bytes.NewReader(out), in)
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			for _, e := range d.Errors {
				if e.Kind != "fact" {
					t.Errorf("stream problem: %+v", e)
				}
				if e.Scope != FactMachineAppID && e.Scope != FactBootAppID {
					t.Errorf("fact error: %+v", e)
				}
			}
			if d.Facts.Hostname == "" || d.Facts.OS == nil || d.Facts.Arch == "" ||
				d.Facts.Kernel == nil || d.Facts.UptimeSeconds == nil {
				t.Errorf("facts missing: %+v", d.Facts)
			}
			if d.FinishedAt == nil || d.FinishedAt.Before(d.StartedAt) {
				t.Errorf("times: started %v, finished %v", d.StartedAt, d.FinishedAt)
			}
			if err := validateDocument(t, sch, d); err != nil {
				t.Errorf("document does not match the schema: %v", err)
			}
		})
	}
}

// osValueFunc extracts the os_value function from the script, so it can be
// tested against os-release files the test machine does not have.
func osValueFunc(t *testing.T) string {
	t.Helper()
	m := regexp.MustCompile(`(?ms)^os_value\(\) \{\n.*?^\}\n`).FindString(identityScript)
	if m == "" {
		t.Fatal("os_value not found in the identity script")
	}
	return m
}

func TestScriptOSRelease(t *testing.T) {
	shells := findShells(t)
	if _, err := exec.LookPath("awk"); err != nil {
		t.Skip("awk not found")
	}
	file := filepath.Join(t.TempDir(), "os-release")
	content := strings.Join([]string{
		`# a comment`,
		`NAME="Debian GNU/Linux"`,
		`ID=debian`,
		`ID_LIKE="rhel centos fedora"`,
		`VERSION_ID='12'`,
		`PRETTY_NAME="A \"quoted\" \$name with \\ and \` + "`" + `"   `,
		`XID=wrong`,
		`VARIANT=first`,
		`VARIANT=second`,
		`EMPTY=`,
		`HALF="unterminated`,
		``,
	}, "\n")
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		key  string
		want string
	}{
		{"ID", "debian"},
		{"ID_LIKE", "rhel centos fedora"},
		{"VERSION_ID", "12"},
		{"PRETTY_NAME", "A \"quoted\" $name with \\ and `"},
		{"NAME", "Debian GNU/Linux"},
		{"VARIANT", "second"},
		{"EMPTY", ""},
		{"HALF", `"unterminated`},
		{"MISSING", ""},
	}
	fn := osValueFunc(t)
	for _, sh := range shells {
		for _, tt := range tests {
			cmd := exec.Command(sh, "-c", fn+`os_value "$1" "$2"`, "sh", tt.key, file) //nolint:gosec // runs a function of the embedded script; inputs are passed as arguments
			out, err := cmd.Output()
			if err != nil {
				t.Errorf("%s: os_value %s: %v", sh, tt.key, err)
				continue
			}
			if string(out) != tt.want {
				t.Errorf("%s: os_value %s = %q, want %q", sh, tt.key, out, tt.want)
			}
		}
	}
}
