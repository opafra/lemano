// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/wire"
)

// failingBase64 returns a folder to put first in PATH, whose base64
// prints the first line of what the real one prints and then fails, as
// a read error or a stop by the time limit would.
func failingBase64(t *testing.T) string {
	t.Helper()
	bin, err := exec.LookPath("base64")
	if err != nil {
		t.Skip("no base64")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\ncase \"$*\" in *-w*) " + bin + " \"$@\" | head -n 1; exit 1 ;; esac\nexec " + bin + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "base64"), []byte(script), 0o700); err != nil { //nolint:gosec // a test tool
		t.Fatal(err)
	}
	return dir
}

// TestReadFailedPartWay checks that a file whose read fails after some
// chunks gets an error, and that what arrived is never taken as its
// content, by the content script and by the data script.
func TestReadFailedPartWay(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "big.conf")
	if err := os.WriteFile(big, bytes.Repeat([]byte("line of text\n"), 20000), 0o600); err != nil {
		t.Fatal(err)
	}
	set := builtinKinds(t)
	fake := failingBase64(t)
	prefix := []byte("PATH=" + fake + ":$PATH\n")

	content, err := ContentScript(testPass, set.Helpers(), 0, []string{big})
	if err != nil {
		t.Fatal(err)
	}
	data, err := DataScript(testPass, set.Helpers(), 0, []string{big})
	if err != nil {
		t.Fatal(err)
	}
	for _, sh := range findShells(t) {
		t.Run(filepath.Base(sh)+"/content", func(t *testing.T) {
			out := runScript(t, sh, append(append([]byte{}, prefix...), content...))
			got, err := ReadContent(context.Background(), bytes.NewReader(out), testPass, map[string]int64{big: 1 << 20}, wire.Limits{})
			if err != nil {
				t.Fatal(err)
			}
			if !failedWith(got.Errors, big, "read failed") {
				t.Errorf("errors = %+v, want a failed read of %s", got.Errors, big)
			}
		})
		t.Run(filepath.Base(sh)+"/data", func(t *testing.T) {
			// Without gzip, base64 reads the file itself.
			run := append(append([]byte{}, prefix...), data...)
			run = bytes.Replace(run, []byte("command -v gzip"), []byte("command -v no-gzip-here"), 1)
			out := runScript(t, sh, run)
			got, err := ReadData(context.Background(), bytes.NewReader(out), testPass, []string{big}, 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := got.Files[big]; ok {
				t.Error("a content cut short was taken as the file's")
			}
			if !failedWith(got.Errors, big, "read failed") {
				t.Errorf("errors = %+v, want a failed read of %s", got.Errors, big)
			}
		})
	}
}

func failedWith(errs []Error, scope, message string) bool {
	for _, e := range errs {
		if e.Scope == scope && strings.Contains(e.Message, message) {
			return true
		}
	}
	return false
}
