// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"strings"
	"testing"
)

// A pattern in includePaths and a user's path in userFiles may hold a
// space, in a folder or in the home: the files of that folder are read,
// and no part of the path is read as a path of its own.
func TestPathsWithSpaces(t *testing.T) {
	t.Parallel()
	leaseExclusive(t, hostRevertDebian)
	const user = "lemsp"
	extra := "  discovery:\n    includePaths: [\"/srv/lemano sp/*\"]\n" +
		"    userFiles:\n      users: [" + user + "]\n      paths: [\"My Notes/*\"]\n"
	r := newRevertCLI(t, hostRevertDebian, extra, nil)
	h := r.h.with(t)
	const clean = "userdel -r " + user + " 2>/dev/null || true; rm -rf '/srv/lemano sp' /srv/lemano"
	h.cleanup(clean)
	h.root(clean + "\n" +
		"install -d -m 0755 '/srv/lemano sp' /srv/lemano\n" +
		"printf 'a\\n' >'/srv/lemano sp/a.conf'\n" +
		"printf 'b\\n' >'/srv/lemano sp/b.conf'\n" +
		"printf 'c\\n' >/srv/lemano/sp\n" +
		"useradd -m -d '/home/lem sp' -s /bin/bash " + user + "\n" +
		"install -d -o " + user + " -m 0755 '/home/lem sp/My Notes'\n" +
		"printf 'n\\n' >'/home/lem sp/My Notes/n.txt'\n" +
		"chown " + user + ": '/home/lem sp/My Notes/n.txt'")
	r.e.expect(0, "discover", r.name, "-f", r.e.targetsDir)
	list := decode[objectsOutput](t, r.e.expect(0, "state", "list", r.name, "--all", "-o", "json"))
	have := map[string]bool{}
	for _, it := range list.Items {
		if it.Kind == "File" {
			have[it.ID] = true
		}
	}
	for _, f := range []string{"/srv/lemano sp/a.conf", "/srv/lemano sp/b.conf", "/home/lem sp/My Notes/n.txt"} {
		if !have[f] {
			t.Errorf("%s is not read", f)
		}
	}
	for id := range have {
		if id == "/srv/lemano" || id == "/srv/lemano/sp" || strings.HasPrefix(id, "/home/lem/") {
			t.Errorf("%s is read: a part of a path with a space was taken as a path", id)
		}
	}
}
