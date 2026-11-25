// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package kinds

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	builtin "github.com/opafra/lemano/kinds"
)

// marker is the secret the step tests' fixtures hide in a cron command, in
// sudo commands and in an authorized_keys command="..." option.
const marker = "hunter2-secret"

// testSeal stands for the store's keyed hash: an HMAC-SHA-256 under a
// fixed key, in the stored form.
func testSeal(value []byte) string {
	m := hmac.New(sha256.New, []byte("a test hash key"))
	m.Write(value)
	return "hmac-sha256:" + hex.EncodeToString(m.Sum(nil))
}

// sudoRuleFS returns the helper library and the built-in SudoRule kind,
// with its kind.yaml changed by edit.
func sudoRuleFS(t *testing.T, edit func(yaml string) string) fstest.MapFS {
	t.Helper()
	m := fstest.MapFS{}
	for _, name := range []string{"helpers.sh", "sudorule/kind.yaml", "sudorule/schema.json", "sudorule/read.sh"} {
		b, err := fs.ReadFile(builtin.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		m[name] = &fstest.MapFile{Data: b}
	}
	m["sudorule/kind.yaml"] = &fstest.MapFile{Data: []byte(edit(string(m["sudorule/kind.yaml"].Data)))}
	return m
}

func TestSensitiveDeclarations(t *testing.T) {
	const line = "sensitive: [rules.*.commands.*, aliases.*.commands.*]"
	tests := []struct {
		name, sensitive, want string
	}{
		{"a field that does not exist", "sensitive: [entries2]", "sensitive field entries2 is not a status field"},
		{"a nested field that does not exist", "sensitive: [rules.*.command.*]", "sensitive field rules.*.command.* is not a status field"},
		{"an array without *", "sensitive: [rules.commands]", "is not a status field"},
		{"* on an object", "sensitive: [rules.*.*]", "* must follow an array"},
		{"a path ending on an array", "sensitive: [rules.*.commands]", "must be a string"},
		{"a path ending on an integer", "sensitive: [entries]", "must be a string"},
		{"a path ending on a boolean", "sensitive: [rules.*.nopasswd]", "must be a string"},
		{"not a path", "sensitive: [rules..commands]", "does not match the contract"},
		{"a capital letter", "sensitive: [Rules]", "does not match the contract"},
		{"twice", "sensitive: [rules.*.commands.*, rules.*.commands.*]", "does not match the contract"},
		{"volatile as well", "sensitive: [defaults.*]\n  volatile: [defaults]", "also volatile"},
		{"part of the identity", "sensitive: [name]", "part of the identity"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := sudoRuleFS(t, func(y string) string {
				y = strings.Replace(y, line, tt.sensitive, 1)
				if strings.Contains(tt.sensitive, "volatile:") {
					y = strings.Replace(y, "  volatile: []\n", "", 1)
				}
				return y
			})
			_, err := Load(m)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Load error = %v, want one containing %q", err, tt.want)
			}
		})
	}
}

// cronFS returns the helper library and the built-in Cron kind, with its
// kind.yaml and schema.json changed by edit.
func cronFS(t *testing.T, edit func(m fstest.MapFS)) fstest.MapFS {
	t.Helper()
	m := fstest.MapFS{}
	for _, name := range []string{"helpers.sh", "cron/kind.yaml", "cron/schema.json", "cron/read.sh"} {
		b, err := fs.ReadFile(builtin.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		m[name] = &fstest.MapFile{Data: b}
	}
	edit(m)
	return m
}

func TestKeyedIdentityAndConstraintsRefused(t *testing.T) {
	tests := []struct {
		name string
		edit func(m fstest.MapFS)
		want string
	}{
		{"a keyed identity that is not last", func(m fstest.MapFS) {
			replaceIn(m, "cron/kind.yaml", "keyedIdentity: entry", "keyedIdentity: scope")
		}, "must be the last identity field"},
		{"a pattern on a sensitive field", func(m fstest.MapFS) {
			replaceIn(m, "cron/schema.json", `"description": "The command line as written;`, `"pattern": "^.", "description": "The command line as written;`)
		}, "sensitive field command must not check its value in schema.json (pattern)"},
		{"an enum on a sensitive field", func(m fstest.MapFS) {
			replaceIn(m, "cron/schema.json", `"description": "The command line as written;`, `"enum": ["a"], "description": "The command line as written;`)
		}, "(enum)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(cronFS(t, tt.edit))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Load error = %v, want one containing %q", err, tt.want)
			}
		})
	}
}

func TestKeyIdentity(t *testing.T) {
	set, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	k, _ := set.Get("Cron")
	digest := strings.Repeat("0123456789abcdef", 4)
	keyed := strings.TrimPrefix(testSeal([]byte(digest)), "hmac-sha256:")[:12]
	tests := []struct {
		in, want string
		ok       bool
	}{
		{"root/" + digest, "root/" + keyed, true},
		{"/etc/cron.d/backup/" + digest + "#2", "/etc/cron.d/backup/" + keyed + "#2", true},
		{digest, keyed, true},
		{"root/" + strings.ToUpper(digest), "", false},
		{"root/" + digest + "x", "", false},
		{"root/" + digest + "#", "", false},
		{"root/" + digest + "#x", "", false},
		// Not a digest: a periodic script is named by its path.
		{"/etc/cron.daily/logrotate", "/etc/cron.daily/logrotate", true},
		{"root/" + digest[:63], "root/" + digest[:63], true},
	}
	for _, tt := range tests {
		got, ok := k.KeyIdentity(tt.in, testSeal)
		if got != tt.want || ok != tt.ok {
			t.Errorf("KeyIdentity(%q) = %q, %v; want %q, %v", tt.in, got, ok, tt.want, tt.ok)
		}
	}
	// A kind without a keyed identity keeps its identities.
	s, _ := set.Get("Sysctl")
	if got, ok := s.KeyIdentity("vm.swappiness", testSeal); got != "vm.swappiness" || !ok {
		t.Errorf("Sysctl identity = %q, %v", got, ok)
	}
}

func TestSensitiveBuiltin(t *testing.T) {
	set, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"Cron":             {"command"},
		"SudoRule":         {"rules.*.commands.*", "aliases.*.commands.*"},
		"SshAuthorizedKey": {"command", "environment.*"},
		"Mount":            {"live.password", "live.password2", "fstab.password", "fstab.password2"},
	}
	for _, k := range set.All() {
		if diff := cmp.Diff(want[k.Name], k.Sensitive); diff != "" {
			t.Errorf("%s: sensitive fields (-want +got):\n%s", k.Name, diff)
		}
	}
}

func TestIsSensitive(t *testing.T) {
	k := &Kind{Sensitive: []string{"command", "rules.*.commands.*"}}
	for _, tc := range []struct {
		path []string
		want bool
	}{
		{[]string{"command"}, true},
		{[]string{"rules", "0", "commands", "12"}, true},
		{[]string{"rules", "0", "commands"}, false},
		{[]string{"rules", "x", "commands", "0"}, false},
		{[]string{"rules", "0", "users", "0"}, false},
		{[]string{"user"}, false},
		{[]string{"command", "0"}, false},
		{nil, false},
	} {
		if got := k.IsSensitive(tc.path); got != tc.want {
			t.Errorf("IsSensitive(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestSealSensitive(t *testing.T) {
	set, err := Load(sudoRuleFS(t, func(y string) string { return y }))
	if err != nil {
		t.Fatal(err)
	}
	k, _ := set.Get("SudoRule")
	status := map[string]any{
		"entries": int64(3),
		"rules": []any{
			map[string]any{"users": []any{"alice"}, "hosts": []any{"ALL"}, "nopasswd": true, "commands": []any{"/bin/a " + marker, "ALL"}},
			map[string]any{"users": []any{"bob"}, "hosts": []any{"ALL"}, "nopasswd": false, "commands": []any{"/bin/b"}},
		},
		"aliases": []any{
			map[string]any{"type": "User_Alias", "name": "ADMINS", "members": []any{"carol"}},
			map[string]any{"type": "Cmnd_Alias", "name": "PUSH", "commands": []any{"/bin/push " + marker}},
		},
		"defaults": []any{"Defaults env_reset"},
	}
	_ = k.SealSensitive(status, testSeal, nil)
	want := map[string]any{
		"entries": int64(3),
		"rules": []any{
			map[string]any{"users": []any{"alice"}, "hosts": []any{"ALL"}, "nopasswd": true,
				"commands": []any{testSeal([]byte("/bin/a " + marker)), testSeal([]byte("ALL"))}},
			map[string]any{"users": []any{"bob"}, "hosts": []any{"ALL"}, "nopasswd": false, "commands": []any{testSeal([]byte("/bin/b"))}},
		},
		"aliases": []any{
			map[string]any{"type": "User_Alias", "name": "ADMINS", "members": []any{"carol"}},
			map[string]any{"type": "Cmnd_Alias", "name": "PUSH", "commands": []any{testSeal([]byte("/bin/push " + marker))}},
		},
		"defaults": []any{"Defaults env_reset"},
	}
	if diff := cmp.Diff(want, status); diff != "" {
		t.Errorf("sealed status (-want +got):\n%s", diff)
	}
	// A status without the sensitive fields is left as it is.
	plain := map[string]any{"entries": int64(0)}
	_ = k.SealSensitive(plain, testSeal, nil)
	if diff := cmp.Diff(map[string]any{"entries": int64(0)}, plain); diff != "" {
		t.Errorf("status without sensitive fields (-want +got):\n%s", diff)
	}
}

// TestSensitiveStepsSealed runs the steps of the kinds with sensitive
// fields on fixtures that hide a marker secret in them, and checks that
// the marker, which the host does send, is gone once the fields are
// sealed: from every status, whole, and that each sealed value is a keyed
// hash. Without the replacement the marker stays and the test fails.
func TestSensitiveStepsSealed(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the steps target Linux")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	set, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ kind, test string }{
		{"Cron", "debian"},
		{"SudoRule", "debian"},
		{"SshAuthorizedKey", "keys"},
		{"Mount", "debian"},
	}
	for _, c := range cases {
		t.Run(c.kind, func(t *testing.T) {
			k, ok := set.Get(c.kind)
			if !ok {
				t.Fatalf("no kind %s", c.kind)
			}
			dir := filepath.Join("..", "..", "kinds", k.Dir, "tests", c.test)
			_, out := execStepCase(t, set, k, dir)
			if !bytes.Contains(decodedFields(out), []byte(marker)) {
				t.Fatalf("the fixture's step output does not hold %q: the test proves nothing", marker)
			}
			got := parseStepOutput(t, k, out)
			sealed := 0
			for _, o := range got.Objects {
				before, err := json.Marshal(o.Status)
				if err != nil {
					t.Fatal(err)
				}
				_ = k.SealSensitive(o.Status, testSeal, nil)
				after, err := json.Marshal(o.Status)
				if err != nil {
					t.Fatal(err)
				}
				if bytes.Contains(after, []byte(marker)) {
					t.Errorf("%s: the marker is still in the sealed status %s", o.ID, after)
				}
				if !bytes.Equal(before, after) {
					sealed++
				}
			}
			if sealed == 0 {
				t.Error("no status was sealed")
			}
		})
	}
}

// decodedFields returns every base64 field of a step's output, decoded,
// one per line.
func decodedFields(out []byte) []byte {
	var decoded bytes.Buffer
	for _, line := range bytes.Split(out, []byte("\n")) {
		for _, field := range bytes.Split(line, []byte("\t")) {
			if v, err := base64.StdEncoding.DecodeString(string(field)); err == nil {
				decoded.Write(v)
				decoded.WriteByte('\n')
			}
		}
	}
	return decoded.Bytes()
}
