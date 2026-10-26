// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

// TestDataScript reads files of the test machine with the data script,
// with gzip and without it: a file larger than one chunk, an empty file,
// a missing one, a link, and one over the limit.
func TestDataScript(t *testing.T) {
	dir := t.TempDir()
	big := bytes.Repeat([]byte("history "), 40000) // 320000 bytes
	files := map[string][]byte{"big": big, "empty": {}, "small": []byte("x\n")}
	var paths []string
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, content, 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "big"), link); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing")
	paths = append(paths, link, missing)

	set := builtinKinds(t)
	script, err := DataScript(testPass, set.Helpers(), 0, paths)
	if err != nil {
		t.Fatal(err)
	}
	// A PATH without gzip: the folder of a shell, base64, awk and the
	// other tools the script uses, linked one by one.
	noGzip := t.TempDir()
	for _, tool := range []string{"sh", "base64", "awk", "printf", "date", "timeout", "tr", "cat"} {
		if p, err := exec.LookPath(tool); err == nil {
			if err := os.Symlink(p, filepath.Join(noGzip, tool)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, sh := range findShells(t) {
		for _, gz := range []bool{true, false} {
			t.Run(filepath.Base(sh)+"/gzip="+strconv.FormatBool(gz), func(t *testing.T) {
				run := script
				if !gz {
					run = append([]byte("PATH="+noGzip+"\n"), script...)
				}
				out := runScript(t, sh, run)
				if gz != bytes.Contains(out, []byte("C\tZGF0YStnemlwOi")) { // a chunk of "data+gzip:"
					t.Errorf("gzip = %v, but the stream used the other form", gz)
				}
				got, err := ReadData(context.Background(), bytes.NewReader(out), testPass, paths, 1<<20)
				if err != nil {
					t.Fatal(err)
				}
				if !got.Whole {
					t.Error("stream not whole")
				}
				if !bytes.Equal(got.Files[filepath.Join(dir, "big")], big) || !bytes.Equal(got.Files[filepath.Join(dir, "small")], files["small"]) {
					t.Error("content not received whole")
				}
				if c, ok := got.Files[filepath.Join(dir, "empty")]; ok && len(c) != 0 {
					t.Errorf("empty file = %q", c)
				}
				errs := map[string]string{}
				for _, e := range got.Errors {
					if e.Kind != DataKind {
						t.Errorf("error of kind %q: %+v", e.Kind, e)
					}
					errs[e.Scope] = e.Message
				}
				if errs[link] != "not a regular file" || errs[missing] != DataNotFound {
					t.Errorf("errors = %v", errs)
				}
				// Over the limit, compressed or not, the file is refused.
				small, err := ReadData(context.Background(), bytes.NewReader(out), testPass, paths, 1000)
				if err != nil {
					t.Fatal(err)
				}
				if _, ok := small.Files[filepath.Join(dir, "big")]; ok {
					t.Error("a file over the limit was accepted")
				}
			})
		}
	}
}
