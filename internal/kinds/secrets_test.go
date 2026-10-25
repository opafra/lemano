// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package kinds

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"
	"time"
)

// cryptPrefix matches the start of a password hash in crypt(3)'s modular
// form: MD5, bcrypt, SHA-256, SHA-512, yescrypt, gost-yescrypt, scrypt.
var cryptPrefix = regexp.MustCompile(`\$(1|2[abxy]?|5|6|7|y|gy)\$`)

// TestNoPasswordHashLeaves runs the User step on a shadow file full of
// password hashes and checks that none of them, nor any part that starts
// like one, reaches the step's output. The fixture must hold such hashes,
// or the test proves nothing.
func TestNoPasswordHashLeaves(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the steps target Linux")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	set, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	k, ok := set.Get("User")
	if !ok {
		t.Fatal("no User kind")
	}
	src := filepath.Join("..", "..", "kinds", "user", "tests", "accounts", "root")
	shadow, err := os.ReadFile(filepath.Join(src, "etc", "shadow")) //nolint:gosec // a fixture of the repository
	if err != nil {
		t.Fatal(err)
	}
	if len(cryptPrefix.FindAll(shadow, -1)) < 3 {
		t.Fatal("the fixture's shadow file should hold several password hashes")
	}

	bin := t.TempDir()
	for _, name := range basicTools {
		if p, err := exec.LookPath(name); err == nil {
			if err := os.Symlink(p, filepath.Join(bin, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, sh, "-c", "set -eu\n"+set.Helpers()+"\n"+k.ReadScript) //nolint:gosec // the embedded step under test
	cmd.Env = []string{"PATH=" + bin, "LC_ALL=C", "LEMANO_KIND=User", "LEMANO_OP=discover", "LEMANO_ROOT=" + src}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("step failed: %v\n%s", err, stderr.String())
	}
	got := parseStepOutput(t, k, out)
	if len(got.Objects) == 0 {
		t.Fatal("the step printed no account")
	}
	// Every field of every record, decoded, whether or not it makes a
	// valid object, and the objects and errors the engine would keep.
	var decoded bytes.Buffer
	for _, line := range bytes.Split(out, []byte("\n")) {
		for _, field := range bytes.Split(line, []byte("\t")) {
			if v, err := base64.StdEncoding.DecodeString(string(field)); err == nil {
				decoded.Write(v)
				decoded.WriteByte('\n')
			}
		}
	}
	for _, text := range [][]byte{out, decoded.Bytes(), stderr.Bytes(), mustJSON(t, got)} {
		if m := cryptPrefix.Find(text); m != nil {
			t.Errorf("the step's output holds %q, the start of a password hash", m)
		}
	}
	for _, line := range bytes.Split(shadow, []byte("\n")) {
		f := bytes.Split(line, []byte(":"))
		if len(f) < 2 || len(f[1]) < 8 {
			continue
		}
		if bytes.Contains(decoded.Bytes(), f[1]) || bytes.Contains(mustJSON(t, got), f[1]) {
			t.Errorf("the step's output holds the password field of %s", f[0])
		}
	}
}

// TestFixturesHoldNoPasswordHash checks the recorded outputs of every
// kind's step tests: no password hash may appear in them.
func TestFixturesHoldNoPasswordHash(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "kinds", "*", "tests", "*", "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no recorded outputs found")
	}
	for _, f := range files {
		b, err := os.ReadFile(f) //nolint:gosec // a fixture of the repository
		if err != nil {
			t.Fatal(err)
		}
		if m := cryptPrefix.Find(b); m != nil {
			t.Errorf("%s holds %q, the start of a password hash", f, m)
		}
	}
}

func mustJSON(t *testing.T, v stepOutput) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
