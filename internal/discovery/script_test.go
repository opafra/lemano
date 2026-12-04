// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/internal/kinds"
	"github.com/opafra/lemano/internal/wire"
)

func builtinKinds(t *testing.T) *kinds.Set {
	t.Helper()
	set, err := kinds.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func builtinSteps(set *kinds.Set) []Step {
	var steps []Step
	for _, k := range set.All() {
		steps = append(steps, Step{Kind: k.Name, Script: k.ReadScript})
	}
	return steps
}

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

// TestScriptConstants keeps the scripts and the engine in step.
func TestScriptConstants(t *testing.T) {
	script, err := IdentityScript(testPass)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"\nLEMANO_WIRE=1\n",
		"\nLEMANO_SCRIPT_VERSION=" + ScriptVersion + "\n",
		"\nLEMANO_COMMAND_TIMEOUT=60\n",
		"\nset -u\n",
		"\nLC_ALL=C\n",
	} {
		if !bytes.Contains(script, []byte(want)) {
			t.Errorf("script lacks %q", strings.TrimSpace(want))
		}
	}
	if !strings.Contains(factsStep, "\napp_id="+AppID+"\n") {
		t.Error("the facts step does not hold the application ID")
	}
	for _, s := range []string{factsStep, frame} {
		if strings.Contains(s, "\r") {
			t.Error("a script has carriage returns; sh would fail on the host")
		}
	}
	for _, name := range []string{wireMachineIDRaw, wireBootIDRaw} {
		if !strings.Contains(factsStep, " "+name+" ") {
			t.Errorf("the facts step does not send %s", name)
		}
	}
	for _, name := range requiredFacts() {
		if !strings.Contains(factsStep, " "+name+" ") && !strings.Contains(factsStep, " "+name+"\n") {
			t.Errorf("the facts step never names %s", name)
		}
	}
}

func TestInventoryScriptRefuses(t *testing.T) {
	ok := InventoryOptions{PassID: testPass}
	tests := []struct {
		name string
		edit func(o *InventoryOptions)
	}{
		{"bad pass ID", func(o *InventoryOptions) { o.PassID = "a b" }},
		{"bad kind name", func(o *InventoryOptions) { o.Steps = []Step{{Kind: "a;b", Script: ":"}} }},
		{"kind twice", func(o *InventoryOptions) { o.Steps = []Step{{Kind: "A", Script: ":"}, {Kind: "A", Script: ":"}} }},
		{"kind named fact", func(o *InventoryOptions) { o.Steps = []Step{{Kind: FactsKind, Script: ":"}} }},
		{"carriage return", func(o *InventoryOptions) { o.Steps = []Step{{Kind: "A", Script: ":\r\n"}} }},
		{"relative include", func(o *InventoryOptions) { o.IncludePaths = []string{"etc"} }},
		{"newline in exclude", func(o *InventoryOptions) { o.ExcludePaths = []string{"/etc/a\nb"} }},
	}
	for _, tt := range tests {
		o := ok
		tt.edit(&o)
		if _, err := InventoryScript(o); err == nil {
			t.Errorf("%s: accepted", tt.name)
		}
	}
	if _, err := ContentScript(testPass, "", 0, []string{"/etc/a\x00"}); err == nil {
		t.Error("ContentScript accepted a NUL byte in a path")
	}
}

func TestShellQuote(t *testing.T) {
	for _, s := range []string{"", "plain", "it's", "'", "a'b'c", "$(id) `id` \"x\" \\"} {
		q := shellQuote(s)
		out, err := exec.Command("sh", "-c", "printf %s "+q).Output() //nolint:gosec // the argument is quoted by the function under test
		if err != nil {
			t.Skipf("no sh: %v", err)
		}
		if string(out) != s {
			t.Errorf("shellQuote(%q) gives %q back", s, out)
		}
	}
}

// findShells returns the POSIX shells available for testing: sh, and dash
// when present (dash is the strictest common /bin/sh).
func findShells(t *testing.T) []string {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the scripts target Linux")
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
	set := builtinKinds(t)
	inv, err := InventoryScript(InventoryOptions{PassID: testPass, Helpers: set.Helpers(), Steps: builtinSteps(set)})
	if err != nil {
		t.Fatal(err)
	}
	content, err := ContentScript(testPass, set.Helpers(), 0, []string{"/etc/hosts"})
	if err != nil {
		t.Fatal(err)
	}
	for _, sh := range findShells(t) {
		for name, script := range map[string][]byte{"inventory": inv, "content": content, "facts": []byte(factsStep)} {
			cmd := exec.Command(sh, "-n") //nolint:gosec // sh is a shell found by LookPath; the script is the embedded one
			cmd.Stdin = bytes.NewReader(script)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%s -n %s: %v\n%s", sh, name, err, out)
			}
		}
	}
}

// runScript runs a script with sh -s on the machine running the tests
// and returns its standard output. Only built documents are ever printed,
// never the raw stream.
func runScript(t *testing.T, sh string, script []byte) []byte {
	t.Helper()
	// Longer than the step limit, so a slow step fails on its own.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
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
	return out
}

// TestScriptSmoke runs the inventory script with the built-in kinds on
// the machine running the tests and builds a document from its output.
// Facts and kinds that need what the test machine may lack (a machine ID,
// sshd, systemd, sysctl in a container) may fail, but the stream must be
// whole and well formed. The package check is off: it is slow on machines
// with many packages, and the end-to-end tests cover it.
func TestScriptSmoke(t *testing.T) {
	sch := compileSchema(t)
	set := builtinKinds(t)
	script, err := InventoryScript(InventoryOptions{PassID: testPass, Helpers: set.Helpers(), Steps: builtinSteps(set), PackageCheck: "off"})
	if err != nil {
		t.Fatal(err)
	}
	mayFail := map[string]bool{
		FactMachineAppID: true, FactBootAppID: true, FactSSHPermitRootLogin: true,
		FactVirtualization: true, FactKernelInstalled: true, FactSSHEffective: true,
	}
	for _, sh := range findShells(t) {
		t.Run(filepath.Base(sh), func(t *testing.T) {
			out := runScript(t, sh, script)
			in := testInput()
			in.EndedAt = time.Now()
			in.Kinds = set
			in.Ran = set.Names()
			d, err := Build(context.Background(), bytes.NewReader(out), in)
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			for _, e := range d.Errors {
				switch {
				case e.Kind == FactsKind && mayFail[e.Scope]:
				case slices.Contains(set.Names(), e.Kind):
					t.Logf("%s could not be read here: %s: %s", e.Kind, e.Scope, e.Message)
				default:
					t.Errorf("unexpected error: %+v", e)
				}
			}
			if d.Facts.Hostname == "" || d.Facts.OS == nil || d.Facts.Arch == "" ||
				d.Facts.Kernel == nil || d.Facts.UptimeSeconds == nil || d.Facts.CPUs == nil || d.Facts.MemoryBytes == nil {
				t.Errorf("facts missing: %+v", d.Facts)
			}
			if d.FinishedAt == nil || d.FinishedAt.Before(d.StartedAt) {
				t.Errorf("times: started %v, finished %v", d.StartedAt, d.FinishedAt)
			}
			if d.Coverage == nil || len(d.Coverage.KindsRead)+len(d.Coverage.KindsFailed)+len(d.Coverage.KindsSkipped)+len(d.Coverage.KindsUnsupported) != len(set.Names()) {
				t.Errorf("coverage = %+v, want every kind", d.Coverage)
			}
			if _, err := exec.LookPath("sysctl"); err == nil && !d.Coverage.Failed("Sysctl") {
				n := 0
				for _, o := range d.Objects {
					if o.Kind == "Sysctl" {
						n++
					}
				}
				if n == 0 {
					t.Error("sysctl exists here but no Sysctl object was read")
				}
			}
			if err := validateDocument(t, sch, d); err != nil {
				t.Errorf("document does not match the schema: %v", err)
			}
		})
	}
}

// TestScriptStepStoppedMidLine stops a step in the middle of a record:
// the cut record is dropped, the step's kind is reported stopped, and the
// next step's records still arrive whole.
func TestScriptStepStoppedMidLine(t *testing.T) {
	set := builtinKinds(t)
	steps := []Step{
		{Kind: "Group", Script: `lemano_emit_object Group g1 gid 1 system false
printf 'O\tGroup\tZ2'
sleep 30`},
		{Kind: "User", Script: `lemano_emit_object User u1 uid 1 gid 1 home /home/u1 shell /bin/sh system false`},
	}
	script, err := InventoryScript(InventoryOptions{PassID: testPass, Helpers: set.Helpers(), Steps: steps, StepTimeout: time.Second, PackageCheck: "off"})
	if err != nil {
		t.Fatal(err)
	}
	for _, sh := range findShells(t) {
		t.Run(filepath.Base(sh), func(t *testing.T) {
			out := runScript(t, sh, script)
			in := testInput()
			in.EndedAt = time.Now()
			in.Kinds = set
			in.Ran = []string{"Group", "User"}
			d, err := Build(context.Background(), bytes.NewReader(out), in)
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			stopped := false
			for _, e := range d.Errors {
				switch {
				case e.Kind == "Group" && e.Scope == "" && strings.Contains(e.Message, "time limit per step"):
					stopped = true
				case e.Kind == FactsKind:
				default:
					t.Errorf("unexpected error: %+v", e)
				}
			}
			if !stopped {
				t.Errorf("errors = %+v, want Group stopped", d.Errors)
			}
			if !slices.ContainsFunc(d.Objects, func(o Object) bool { return o.Kind == "User" }) {
				t.Error("the User record after the stopped step is missing")
			}
		})
	}
}

// TestContentScript reads files of the test machine with the content
// script: chunks, an empty file, a missing file, a symbolic link, and a
// path with a newline.
func TestContentScript(t *testing.T) {
	dir := t.TempDir()
	big := bytes.Repeat([]byte("0123456789abcdef"), 7000) // 112000 bytes: 3 chunks
	files := map[string][]byte{
		"big":           big,
		"empty":         {},
		"line\nbreak":   []byte("odd name\n"),
		"quote'n\"dol$": []byte("x"),
	}
	var paths []string
	want := map[string]int64{}
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, content, 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
		want[p] = 1 << 20
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "big"), link); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing")
	paths = append(paths, link, missing)
	want[link], want[missing] = 1<<20, 1<<20

	set := builtinKinds(t)
	script, err := ContentScript(testPass, set.Helpers(), 0, paths)
	if err != nil {
		t.Fatal(err)
	}
	for _, sh := range findShells(t) {
		t.Run(filepath.Base(sh), func(t *testing.T) {
			out := runScript(t, sh, script)
			got, err := ReadContent(context.Background(), bytes.NewReader(out), testPass, want, wire.Limits{})
			if err != nil {
				t.Fatal(err)
			}
			if !got.Whole {
				t.Error("stream not whole")
			}
			for name, content := range files {
				p := filepath.Join(dir, name)
				c, ok := got.Files[p]
				if len(content) == 0 {
					if ok {
						t.Errorf("%q: an empty file sent content", name)
					}
					continue
				}
				if !ok || !bytes.Equal(c, content) {
					t.Errorf("%q: content not received whole (%d bytes, want %d)", name, len(c), len(content))
				}
			}
			errs := map[string]string{}
			for _, e := range got.Errors {
				errs[e.Scope] = e.Message
			}
			if errs[link] != "not a regular file" || errs[missing] != "no longer exists" {
				t.Errorf("errors = %v, want the link and the missing file refused", errs)
			}
		})
	}
	// The script carries paths in base64 only.
	if bytes.Contains(script, []byte("line\nbreak")) || !bytes.Contains(script, []byte(base64.StdEncoding.EncodeToString([]byte(filepath.Join(dir, "big"))))) {
		t.Error("paths are not carried in base64")
	}
}

// osValueFunc extracts the os_value function from the facts step, so it
// can be tested against os-release files the test machine does not have.
func osValueFunc(t *testing.T) string {
	t.Helper()
	m := regexp.MustCompile(`(?ms)^os_value\(\) \{\n.*?^\}\n`).FindString(factsStep)
	if m == "" {
		t.Fatal("os_value not found in the facts step")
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
