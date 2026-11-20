// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// secrets are values that must appear nowhere the binary writes: the key is
// the label a test gives a value, for its failure message, and the value is
// what to look for. A value is never printed by a failing test.
type secrets map[string]string

// scanOutput fails the test for each secret that the output of the runs
// holds.
func (e *env) scanOutput(s secrets) {
	e.t.Helper()
	for _, label := range e.findInOutput(s) {
		e.t.Errorf("the output of the commands contains %s", label)
	}
}

// findInOutput returns the labels of the secrets the output of the runs
// holds.
func (e *env) findInOutput(s secrets) []string {
	all := e.allOutput()
	var found []string
	for label, value := range s {
		if strings.Contains(all, value) {
			found = append(found, label)
		}
	}
	return found
}

// scanFiles fails the test for each secret that a file under dirs holds,
// stored values of a database included. The files in skip are not looked
// at: the key file holds the store's key on purpose.
func (e *env) scanFiles(s secrets, skip []string, dirs ...string) {
	e.t.Helper()
	found, err := findInFiles(s, skip, dirs...)
	if err != nil {
		e.t.Fatalf("scan for secrets: %v", err)
	}
	for _, f := range found {
		e.t.Error(f)
	}
}

// findInFiles returns a line for each secret that a file holds, naming the
// file and the secret's label.
func findInFiles(s secrets, skip []string, dirs ...string) ([]string, error) {
	var found []string
	err := scanTree(dirs, skip, func(path string, data []byte) {
		for label, value := range s {
			if bytes.Contains(data, []byte(value)) {
				found = append(found, path+" contains "+label)
			}
		}
	})
	return found, err
}

// scanTree calls fn with every regular file under dirs except those in skip,
// and with each stored value of a SQLite database, named by table and column.
func scanTree(dirs, skip []string, fn func(path string, data []byte)) error {
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.Type().IsRegular() {
				return nil
			}
			for _, s := range skip {
				if path == s {
					return nil
				}
			}
			data, err := os.ReadFile(path) //nolint:gosec // a file lemano wrote in the test's own temporary folder
			if err != nil {
				return err
			}
			fn(path, data)
			// A value split across pages is in no run of the file's bytes.
			if isSQLite(data) {
				values, err := storedValues(path)
				if err != nil {
					return fmt.Errorf("read the values of %s: %w", path, err)
				}
				for _, v := range values {
					fn(path+" ("+v.where+")", v.data)
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// idForms returns the ways a 128-bit ID is written, by the name of
// each: 32 hex digits, or a UUID with dashes, in lower and in upper
// case. The input is in either of the first two forms, in any case. A
// raw ID is a leak in any of them.
func idForms(id string) map[string]string {
	plain := strings.ToLower(strings.ReplaceAll(id, "-", ""))
	dashed := plain[:8] + "-" + plain[8:12] + "-" + plain[12:16] + "-" + plain[16:20] + "-" + plain[20:]
	return map[string]string{
		"hex":        plain,
		"hex, caps":  strings.ToUpper(plain),
		"UUID":       dashed,
		"UUID, caps": strings.ToUpper(dashed),
	}
}

// TestScannersFindWhatIsThere keeps the scans honest: a scan that finds
// nothing proves nothing unless it is known to find a secret that is there.
func TestScannersFindWhatIsThere(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	const needle = "needle-0123456789"
	s := secrets{"the needle": needle, "another value": "not-present-anywhere"}

	e.record([]string{"discover"}, result{Stdout: "all well\n", Stderr: "level=DEBUG leaked " + needle + "\n"})
	if got := e.findInOutput(s); len(got) != 1 || got[0] != "the needle" {
		t.Errorf("findInOutput = %v, want only the needle", got)
	}

	store := filepath.Join(e.dataHome, "store")
	key := filepath.Join(e.configHome, "key")
	for path, content := range map[string]string{store: "xx" + needle + "yy", key: needle} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	got, err := findInFiles(s, nil, e.configHome, e.dataHome)
	if err != nil || len(got) != 2 {
		t.Errorf("findInFiles = %v, %v; want two findings", got, err)
	}
	got, err = findInFiles(s, []string{key}, e.configHome, e.dataHome)
	if err != nil || len(got) != 1 {
		t.Errorf("findInFiles with the key file skipped = %v, %v; want one finding", got, err)
	}

	forms := idForms("0123456789ABCDEF0123456789abcdef")
	if forms["UUID"] != "01234567-89ab-cdef-0123-456789abcdef" || forms["hex, caps"] != "0123456789ABCDEF0123456789ABCDEF" {
		t.Errorf("idForms = %v", forms)
	}
}
