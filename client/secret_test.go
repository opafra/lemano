// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package client_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/client"
	"github.com/opafra/lemano/internal/cli"
	"github.com/opafra/lemano/internal/testutil"
)

// TestSecretCommands stores, lists, replaces and deletes a secret through
// the command line and the real store, and checks that the value is never
// printed and is nowhere in the store's files.
func TestSecretCommands(t *testing.T) {
	w := newWorld(t)
	w.must(cli.ExitOK, "init")
	const value = "V4lue-never-shown-0f7d"
	run := func(stdin string, args ...string) (int, string) {
		var stdout, stderr bytes.Buffer
		code := cli.Run(context.Background(), args, cli.Options{
			Stdout: &stdout, Stderr: &stderr, Stdin: strings.NewReader(stdin),
			Getenv: func(k string) string { return w.env[k] },
			NewClient: func(o client.Options) (client.Interface, error) {
				return client.NewTestLocal(o, testutil.WithPassIDs(w.fake), w.rekeyer, w.locker)
			},
		})
		return code, stdout.String() + stderr.String()
	}
	if code, out := run(value+"\n", "secret", "set", "secret://lab/pw", "--from-stdin"); code != 0 || !strings.Contains(out, "stored") {
		t.Fatalf("set: exit %d: %s", code, out)
	}
	if code, out := run(value+"-2\n", "secret", "set", "lab/pw", "--from-stdin"); code != 0 || !strings.Contains(out, "replaced") {
		t.Fatalf("set again: exit %d: %s", code, out)
	}
	code, out := run("", "secret", "list", "-o", "json")
	if code != 0 || !strings.Contains(out, `"lab/pw"`) {
		t.Fatalf("list: exit %d: %s", code, out)
	}
	for _, format := range []string{"table", "json", "yaml"} {
		args := []string{"secret", "list"}
		if format != "table" {
			args = append(args, "-o", format)
		}
		if _, out := run("", args...); strings.Contains(out, value) {
			t.Errorf("secret list -o %s shows the value:\n%s", format, out)
		}
	}
	if code, out := run("", "secret", "delete", "lab/nope"); code == 0 || !strings.Contains(out, "lab/nope") {
		t.Errorf("deleting a missing secret: exit %d: %s", code, out)
	}
	if code, out := run("v\n", "secret", "set", "../x", "--from-stdin"); code == 0 || !strings.Contains(out, "segment") {
		t.Errorf("a bad name: exit %d: %s", code, out)
	}
	entries, err := os.ReadDir(filepath.Dir(w.store))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(filepath.Dir(w.store), e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte(value)) {
			t.Errorf("%s holds the value", e.Name())
		}
	}
	if code, out := run("", "secret", "delete", "lab/pw"); code != 0 || !strings.Contains(out, "deleted") {
		t.Errorf("delete: exit %d: %s", code, out)
	}
}
