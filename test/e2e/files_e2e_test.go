// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestPackageAndFileKinds reads every lab host and checks the Package and
// File kinds: both are read, with objects, and nothing failed (acceptance
// item 1 of L1.1); the first pass fetches file content and the store holds
// none of it in plain text (item 5); on the host without sudo, what only
// root may read is skipped, never failed (item 9).
func TestPackageAndFileKinds(t *testing.T) {
	t.Parallel()
	forEachHost(t, func(t *testing.T, h labHost) {
		e := newEnv(t)
		e.initStore()
		e.addHost(h)
		code := 0
		if h.partialWithoutSudo() {
			code = 7
		}
		res := e.discover(code, h.name, "--accept-new-host-key")
		c := res.Coverage
		if c == nil || slices.Contains(c.KindsFailed, "Package") || slices.Contains(c.KindsFailed, "File") {
			t.Fatalf("coverage = %+v, want Package and File not failed", c)
		}
		for _, kind := range []string{"Package", "File"} {
			if !slices.Contains(c.KindsRead, kind) || c.Objects[kind] == 0 {
				t.Errorf("coverage = %+v, want %s read with objects", c, kind)
			}
		}
		if res.Content == nil || res.Content.Files == 0 {
			t.Errorf("first discover fetched no content: %+v", res.Content)
		}
		for _, pe := range res.Errors {
			switch {
			case pe.Kind == "Package":
				t.Errorf("Package error %+v: the package database is readable by everyone", pe)
			case pe.Kind == "File" && h.hasSudo():
				t.Errorf("File error %+v on a host read as root", pe)
			case pe.Kind == "File" && !strings.Contains(pe.Message, "permission denied"):
				t.Errorf("File error %+v without sudo, want only privilege gaps", pe)
			}
		}
		if !h.hasSudo() && !h.partialWithoutSudo() {
			var shadow bool
			for _, pe := range res.Errors {
				if pe.Kind == "File" && pe.Scope == "/etc/shadow" && pe.Expected {
					shadow = true
				}
			}
			if !shadow {
				t.Errorf("errors = %+v, want /etc/shadow skipped (needs root)", res.Errors)
			}
		}

		// The content is stored, encrypted: no line of a file read on the
		// host appears in the store.
		store, err := os.ReadFile(e.storePath())
		if err != nil {
			t.Fatal(err)
		}
		r := newRemote(t, h)
		for _, line := range []string{
			strings.SplitN(r.read(t, "/etc/passwd"), "\n", 2)[0],
			"PRETTY_NAME=",
		} {
			if line != "" && bytes.Contains(store, []byte(line)) {
				t.Errorf("the store holds %q in plain text", line)
			}
		}
		e.expect(0, "verify", h.name)
	})
}

// TestContentExcludePaths reads a host whose target keeps the content of
// every configuration location out of the store: the files are still
// recorded, and no content is fetched.
func TestContentExcludePaths(t *testing.T) {
	t.Parallel()
	h := pickHost(t, true, "debian-13")
	e := newEnv(t)
	e.initStore()
	e.addHost(h)
	path := filepath.Join(e.targetsDir, h.name+".yaml")
	extra := "  discovery:\n    contentExcludePaths: [/etc, /usr/local/etc, /var/spool, /home, /root]\n"
	b, err := os.ReadFile(path) //nolint:gosec // the target file this test just wrote
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, extra...), 0o600); err != nil { //nolint:gosec // the same file, in the test's own folder
		t.Fatal(err)
	}
	res := e.discover(0, h.name, "--accept-new-host-key")
	if res.Generation == nil || res.Coverage == nil || res.Coverage.Objects["File"] == 0 {
		t.Fatalf("discover = %+v, want generation 0 with File objects", res)
	}
	if res.Content != nil {
		t.Errorf("content was fetched: %+v; the target excludes it", res.Content)
	}
	if again := e.discover(0, h.name); again.Result != "unchanged" {
		t.Errorf("second discover: result = %q, objects = %+v; want unchanged", again.Result, again.Objects)
	}
}
