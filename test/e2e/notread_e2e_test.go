// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"io/fs"
	"os"
	"strings"
	"testing"
)

// A folder under /etc that every user can change, without the sticky bit,
// is not read inside: the pass is partial and names the reason. The
// target file can accept the folder: the pass is then complete, and the
// files stay listed with their reason. The same reason in a folder the
// file does not name makes the pass partial again. The lines to accept
// name the folder that failed, once, however many subfolders hold files,
// and accepting it covers a subfolder made later.
func TestNotReadUnsafeFolder(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	leaseExclusive(t, hostRevertDebian)
	r := newRevertCLI(t, hostRevertDebian, "", nil)
	h := r.h.with(t)
	const open = "/etc/lemano-nr-open"
	const other = "/etc/lemano-nr-other"
	h.cleanup("rm -rf " + open + " " + other)
	for _, dir := range []string{open, other} {
		h.root("install -d -m 0777 " + dir + " && printf 'a\n' >" + dir + "/one.conf && printf 'b\n' >" + dir + "/two.conf")
	}
	// Files in two subfolders of the unsafe folder: the folder that
	// failed is the open one, not each subfolder.
	for _, sub := range []string{"sub1", "sub2"} {
		h.root("install -d -m 0755 " + open + "/" + sub + " && printf 's\n' >" + open + "/" + sub + "/deep.conf")
	}

	// Partial by default, with the reason and the lines to accept it.
	res := r.e.expect(7, "discover", r.name, "-f", r.e.targetsDir)
	out := res.output()
	if !strings.Contains(out, "(unsafeFolder)") || !strings.Contains(out, open+"/one.conf") {
		t.Errorf("a pass with a folder anyone can change does not name the reason and the files:\n%s", out)
	}
	for _, want := range []string{"acceptNotRead:", "- reason: unsafeFolder", "- " + open, "- " + other} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks the line to accept the gap, %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "- "+open+"\n") != 1 || strings.Contains(out, "- "+open+"/") {
		t.Errorf("the hint does not name the unsafe folder once:\n%s", out)
	}
	json := r.e.discover(7, r.name)
	if json.Result != "partial" {
		t.Errorf("result %q, want partial", json.Result)
	}

	// Accepting the first folder alone: still partial for the other one.
	// Through the folder's root, so that a name cannot lead out of it.
	root, err := os.OpenRoot(r.e.targetsDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	file := r.name + ".yaml"
	base, err := fs.ReadFile(root.FS(), file)
	if err != nil {
		t.Fatal(err)
	}
	accept := func(paths ...string) {
		t.Helper()
		doc := string(base) + "  discovery:\n    acceptNotRead:\n      - reason: unsafeFolder\n        paths:\n"
		for _, p := range paths {
			doc += "          - " + p + "\n"
		}
		if err := root.WriteFile(file, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	accept(open)
	out = r.e.expect(7, "discover", r.name, "-f", r.e.targetsDir).output()
	if !strings.Contains(out, other+"/one.conf") || !strings.Contains(out, "not read, accepted (unsafeFolder)") {
		t.Errorf("one folder accepted, the other not:\n%s", out)
	}

	// Both accepted: complete, exit 0, and still listed.
	accept(open, other)
	res = r.e.expect(0, "discover", r.name, "-f", r.e.targetsDir)
	out = res.output()
	for _, f := range []string{open + "/one.conf", open + "/two.conf", open + "/sub1/deep.conf", open + "/sub2/deep.conf", other + "/one.conf", other + "/two.conf"} {
		if !strings.Contains(out, "not read, accepted (unsafeFolder): "+r.name+": File "+f) {
			t.Errorf("an accepted file is not listed (%s):\n%s", f, out)
		}
	}
	if note := r.e.expect(0, "target", "show", r.name).output(); !strings.Contains(note, "accepted: ") || !strings.Contains(note, "6 unsafeFolder") {
		t.Errorf("target show does not count the accepted gaps")
	}
	hist := r.e.expect(0, "history", r.name, "--passes").output()
	if !strings.Contains(hist, "accepted (unsafeFolder)") {
		t.Errorf("history does not carry the accepted gaps:\n%s", hist)
	}
	if sum := r.e.expect(0, "summary", r.name, "-o", "json").output(); !strings.Contains(sum, `"gapsNotRead"`) || !strings.Contains(sum, `"accepted": true`) {
		t.Errorf("summary -o json does not count the accepted gaps:\n%s", sum)
	}

	// A subfolder made later in an accepted folder stays accepted.
	h.root("install -d -m 0755 " + open + "/sub3 && printf 't\n' >" + open + "/sub3/deep.conf")
	out = r.e.expect(0, "discover", r.name, "-f", r.e.targetsDir).output()
	if !strings.Contains(out, "not read, accepted (unsafeFolder): "+r.name+": File "+open+"/sub3/deep.conf") {
		t.Errorf("a file in a new subfolder of an accepted folder is not accepted:\n%s", out)
	}

	// A new folder, not named: partial again.
	const fresh = "/etc/lemano-nr-fresh"
	h.cleanup("rm -rf " + fresh)
	h.root("install -d -m 0777 " + fresh + " && printf 'c\n' >" + fresh + "/three.conf")
	out = r.e.expect(7, "discover", r.name, "-f", r.e.targetsDir).output()
	if !strings.Contains(out, "partial: "+r.name+": File "+fresh+"/three.conf") {
		t.Errorf("a new folder does not make the pass partial:\n%s", out)
	}
}
