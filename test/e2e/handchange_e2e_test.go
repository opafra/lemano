// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"slices"
	"strings"
	"testing"

	gossh "golang.org/x/crypto/ssh"
)

// This file holds the hand-change scenarios of the kinds that have none of
// their own file: Package, File, User, Group, SshAuthorizedKey and
// SudoRule (acceptance item 3 of L1.1). Each changes a lab host behind
// lemano's back, one object at a time, and checks that a pass lists
// exactly that object of its kind as added, changed or removed, that the
// diff says the same, and that a pass with nothing changed writes nothing.
// A change to a host usually moves objects of other kinds too (a new user
// is also a line in /etc/passwd), so each scenario judges its own kind.
//
// The scenarios change hosts, so they are slow: they skip under -short.
// They change each host on its own and put it back, and a scenario has
// the host to itself while it runs (see lease_e2e_test.go): the hosts of
// one scenario run side by side, and a host runs the scenarios one after
// the other.

// eachRootHost runs fn on every host where lemano has sudo, as parallel
// subtests: a scenario changes only its own host, so the hosts do not meet.
// Each subtest has its host to itself while it runs.
func eachRootHost(t *testing.T, fn func(t *testing.T, h labHost)) {
	t.Helper()
	for _, h := range rootHosts(t) {
		t.Run(h.name, func(t *testing.T) {
			t.Parallel()
			leaseExclusive(t, h.name)
			fn(t, h)
		})
	}
}

// delta checks what a pass changed in one kind: the identities, with the
// kind's prefix, that it lists as added, changed and removed. The pass
// must have written generation gen.
func delta(t *testing.T, res discoverResult, gen int64, kind string, added, changed, removed []string) {
	t.Helper()
	if res.Generation == nil || *res.Generation != gen || res.Objects == nil {
		t.Fatalf("pass = %+v, want generation %d", res, gen)
	}
	for _, c := range []struct {
		what      string
		got, want []string
	}{
		{"added", ofKind(res.Objects.Added, kind), added},
		{"changed", ofKind(res.Objects.Changed, kind), changed},
		{"removed", ofKind(res.Objects.Removed, kind), removed},
	} {
		got, want := slices.Clone(c.got), slices.Clone(c.want)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("generation %d: %s %s = %v, want %v", gen, kind, c.what, got, want)
		}
	}
}

// settle checks the end of a scenario: a pass with nothing changed writes
// nothing, and the store verifies.
func (e *env) settle(t *testing.T, h labHost) {
	t.Helper()
	if again := e.discover(0, h.name); again.Result != "unchanged" || again.Generation != nil {
		t.Errorf("a pass with nothing changed: result = %q, objects = %+v; want unchanged", again.Result, again.Objects)
	}
	e.expect(0, "verify", h.name)
}

// debPackage is a script that builds a Debian package named lemano-e2e at
// a version, with one configuration file holding setting, and installs it.
// It needs dpkg only, no repository.
func debPackage(version, setting string) string {
	return `d=$(mktemp -d)
mkdir -p "$d/pkg/DEBIAN" "$d/pkg/etc"
printf 'Package: lemano-e2e\nVersion: ` + version + `\nArchitecture: all\nMaintainer: Lemano tests <tests@lemano.invalid>\nDescription: made by the end-to-end tests\n' > "$d/pkg/DEBIAN/control"
printf '/etc/lemano-e2e.conf\n' > "$d/pkg/DEBIAN/conffiles"
printf 'setting=` + setting + `\n' > "$d/pkg/etc/lemano-e2e.conf"
dpkg-deb --root-owner-group --build "$d/pkg" "$d/lemano-e2e.deb" >/dev/null
dpkg -i "$d/lemano-e2e.deb" >/dev/null
rm -rf "$d"`
}

// TestPackageHandChange is acceptance item 3 of L1.1 for the Package kind,
// with the File kind's view of a package's configuration file (item 7): a
// package installed by hand is one added Package, and its configuration
// file one added File, owned by the package; a new version is one changed
// Package and, as the file was untouched, a changed File; editing the file
// by hand marks it modified; purging the package removes both. The package
// is made on the host with dpkg-deb, as the lab has no repository. The
// scenario runs on the Debian family; the RHEL family has no tool to make
// a package without a build host.
func TestPackageHandChange(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	eachRootHost(t, func(t *testing.T, h labHost) {
		if platforms[h.name].family != "debian" {
			t.Skip("builds a .deb: the Debian family only")
		}
		r := newRemote(t, h)
		r.restore(t, "if dpkg -s lemano-e2e >/dev/null 2>&1; then dpkg --purge lemano-e2e >/dev/null; fi")

		e := firstPass(t, h).env(t)
		const pkg, conf = "Package/lemano-e2e", "File//etc/lemano-e2e.conf"

		r.must(t, debPackage("1.0", "one"), true)
		res := e.discover(0, h.name)
		delta(t, res, 1, "Package", []string{pkg}, nil, nil)
		delta(t, res, 1, "File", []string{conf}, nil, nil)
		if st := runReadStep(t, h, "Package", true).objects["lemano-e2e"]; st["version"] != "1.0" || st["state"] != "installed" || st["arch"] != "all" {
			t.Errorf("Package lemano-e2e = %v, want version 1.0, installed, arch all", st)
		}
		if st := runReadStep(t, h, "File", true).objects["/etc/lemano-e2e.conf"]; st["ownership"] != "package" || st["packageOwner"] != "lemano-e2e" || st["packageModified"] != false {
			t.Errorf("File /etc/lemano-e2e.conf = %v, want owned by lemano-e2e and unmodified", st)
		}

		r.must(t, debPackage("1.1", "two"), true)
		res = e.discover(0, h.name)
		delta(t, res, 2, "Package", nil, []string{pkg}, nil)
		delta(t, res, 2, "File", nil, []string{conf}, nil)

		r.must(t, "printf 'setting=edited by hand\\n' > /etc/lemano-e2e.conf", true)
		res = e.discover(0, h.name)
		delta(t, res, 3, "Package", nil, nil, nil)
		delta(t, res, 3, "File", nil, []string{conf}, nil)
		if st := runReadStep(t, h, "File", true).objects["/etc/lemano-e2e.conf"]; st["packageModified"] != true {
			t.Errorf("File /etc/lemano-e2e.conf = %v, want packageModified after a hand edit", st)
		}

		r.must(t, "dpkg --purge lemano-e2e >/dev/null", true)
		res = e.discover(0, h.name)
		delta(t, res, 4, "Package", nil, nil, []string{pkg})
		delta(t, res, 4, "File", nil, nil, []string{conf})

		d := e.diff(h.name, "0", "4")
		if len(ofKind(d.Objects.Added, "Package"))+len(ofKind(d.Objects.Changed, "Package"))+len(ofKind(d.Objects.Removed, "Package")) != 0 {
			t.Errorf("diff 0 4: objects = %+v, want no Package: the package came and went", d.Objects)
		}
		e.settle(t, h)
	})
}

// TestFileHandChange is acceptance item 3 of L1.1 for the File kind: a
// file made under /etc is one added File, owned by no package, with its
// content fetched; new content is one changed File and fetches content
// again; a new mode is one changed File and fetches none; removing it is
// one removed File.
func TestFileHandChange(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	eachRootHost(t, func(t *testing.T, h labHost) {
		const path = "/etc/lemano-e2e-file.conf"
		const key = "File/" + path
		r := newRemote(t, h)
		r.restore(t, "rm -f "+path)

		e := firstPass(t, h).env(t)

		r.must(t, "printf 'one\\n' > "+path+"\nchmod 644 "+path, true)
		res := e.discover(0, h.name)
		delta(t, res, 1, "File", []string{key}, nil, nil)
		if res.Content == nil || res.Content.Files != 1 {
			t.Errorf("after adding the file: content = %+v, want one file fetched", res.Content)
		}
		if st := runReadStep(t, h, "File", true).objects[path]; st["type"] != "file" || st["mode"] != "0644" || st["ownership"] != "none" || st["owner"] != "root" {
			t.Errorf("File %s = %v, want a regular file of root, mode 0644, owned by no package", path, st)
		}

		r.must(t, "printf 'two\\n' > "+path, true)
		res = e.discover(0, h.name)
		delta(t, res, 2, "File", nil, []string{key}, nil)
		if res.Content == nil || res.Content.Files != 1 {
			t.Errorf("after new content: content = %+v, want one file fetched", res.Content)
		}

		r.must(t, "chmod 600 "+path, true)
		res = e.discover(0, h.name)
		delta(t, res, 3, "File", nil, []string{key}, nil)
		if res.Content != nil {
			t.Errorf("after a new mode: content = %+v, want none fetched", res.Content)
		}

		r.must(t, "rm "+path, true)
		delta(t, e.discover(0, h.name), 4, "File", nil, nil, []string{key})

		d := e.diff(h.name, "0", "4")
		if len(ofKind(d.Objects.Added, "File"))+len(ofKind(d.Objects.Changed, "File"))+len(ofKind(d.Objects.Removed, "File")) != 0 {
			t.Errorf("diff 0 4: objects = %+v, want no File: the file came and went", d.Objects)
		}
		e.settle(t, h)
	})
}

// accountFiles are the files that useradd, groupadd and their kin rewrite,
// and the backups ("-") they leave of the version before. Deleting what a
// scenario made does not give them their old content back, so a scenario
// that makes accounts saves them first and puts them back last.
const accountFiles = "passwd passwd- shadow shadow- group group- gshadow gshadow- subuid subuid- subgid subgid-"

const saveAccounts = `d=/var/tmp/lemano-e2e-accounts
rm -rf "$d"
mkdir "$d"
for f in ` + accountFiles + `; do
if [ -e "/etc/$f" ]; then cp -p "/etc/$f" "$d/$f"; fi
done`

const restoreAccounts = `d=/var/tmp/lemano-e2e-accounts
if [ -d "$d" ]; then
for f in ` + accountFiles + `; do
if [ -e "$d/$f" ]; then cp -p "$d/$f" "/etc/$f"; else rm -f "/etc/$f"; fi
done
rm -rf "$d"
fi`

// TestUserAndGroupHandChange is acceptance item 3 of L1.1 for the User and
// Group kinds: two groups and a user made by hand are three added objects;
// putting the user in the second group by hand and giving it a shell is
// one changed User and one changed Group; deleting them is three removed
// objects.
func TestUserAndGroupHandChange(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	eachRootHost(t, func(t *testing.T, h labHost) {
		const user, group, other = "lemano-e2e-u", "lemano-e2e-g", "lemano-e2e-g2"
		r := newRemote(t, h)
		r.restore(t, "if id "+user+" >/dev/null 2>&1; then userdel --remove "+user+"; fi\n"+
			"for g in "+group+" "+other+"; do if getent group $g >/dev/null; then groupdel $g; fi; done\n"+restoreAccounts)

		e := firstPass(t, h).env(t)
		u, g, g2 := "User/"+user, "Group/"+group, "Group/"+other

		r.must(t, saveAccounts+"\ngroupadd "+group+"\ngroupadd "+other+"\nuseradd --no-create-home --gid "+group+" --shell /usr/sbin/nologin "+user, true)
		res := e.discover(0, h.name)
		delta(t, res, 1, "User", []string{u}, nil, nil)
		delta(t, res, 1, "Group", []string{g, g2}, nil, nil)
		st := runReadStep(t, h, "User", true).objects[user]
		if st["shell"] != "/usr/sbin/nologin" || st["system"] != false || st["locked"] != true || st["hasPassword"] != false {
			t.Errorf("User %s = %v, want a locked ordinary account with no password and its shell", user, st)
		}

		r.must(t, "usermod --append --groups "+other+" --shell /bin/sh "+user, true)
		res = e.discover(0, h.name)
		delta(t, res, 2, "User", nil, []string{u}, nil)
		delta(t, res, 2, "Group", nil, []string{g2}, nil)

		r.must(t, "userdel --remove "+user+"\ngroupdel "+group+"\ngroupdel "+other, true)
		res = e.discover(0, h.name)
		delta(t, res, 3, "User", nil, nil, []string{u})
		delta(t, res, 3, "Group", nil, nil, []string{g, g2})

		d := e.diff(h.name, "0", "3")
		for _, kind := range []string{"User", "Group"} {
			if n := len(ofKind(d.Objects.Added, kind)) + len(ofKind(d.Objects.Changed, kind)) + len(ofKind(d.Objects.Removed, kind)); n != 0 {
				t.Errorf("diff 0 3: objects = %+v, want no %s: they came and went", d.Objects, kind)
			}
		}
		e.settle(t, h)
	})
}

// authorizedKey makes a public key that no host accepts and returns its
// line and its fingerprint, in OpenSSH's form.
func authorizedKey(t *testing.T) (line, fingerprint string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := gossh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(sshPub.Marshal())
	return strings.TrimSpace(string(gossh.MarshalAuthorizedKey(sshPub))), "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// TestSshAuthorizedKeyHandChange is acceptance item 3 of L1.1 for the
// SshAuthorizedKey kind: a key added to a user's authorized_keys file is
// one added object, named by the account and the key's fingerprint;
// adding options to its line is one changed object; emptying the file
// removes it. The user is made for the scenario and removed with it.
func TestSshAuthorizedKeyHandChange(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	eachRootHost(t, func(t *testing.T, h labHost) {
		const user = "lemano-e2e-k"
		line, fingerprint := authorizedKey(t)
		id := "SshAuthorizedKey/" + user + "/" + fingerprint
		file := "/home/" + user + "/.ssh/authorized_keys"
		r := newRemote(t, h)
		r.restore(t, "if id "+user+" >/dev/null 2>&1; then userdel --remove "+user+"; fi\n"+restoreAccounts)

		// The account belongs to the baseline of the scenario, not to the
		// change it checks.
		r.must(t, saveAccounts+"\nuseradd --create-home --shell /bin/sh "+user+"\ninstall -d -m 0700 -o "+user+" -g "+user+" /home/"+user+"/.ssh", true)
		e := newEnv(t)
		e.initStore()
		e.addHost(h)
		e.discover(0, h.name, "--accept-new-host-key")

		write := func(content string) {
			r.must(t, "printf '%s\\n' '"+content+"' > "+file+"\nchown "+user+":"+user+" "+file+"\nchmod 600 "+file, true)
		}

		write(line + " lemano-e2e")
		delta(t, e.discover(0, h.name), 1, "SshAuthorizedKey", []string{id}, nil, nil)
		st := runReadStep(t, h, "SshAuthorizedKey", true).objects[user+"/"+fingerprint]
		if st["type"] != "ssh-ed25519" || st["comment"] != "lemano-e2e" || st["file"] != file {
			t.Errorf("%s = %v, want an ed25519 key with its comment, from %s", id, st, file)
		}

		write("no-pty,from=\"10.0.0.0/8\" " + line + " lemano-e2e")
		delta(t, e.discover(0, h.name), 2, "SshAuthorizedKey", nil, []string{id}, nil)

		r.must(t, ": > "+file, true)
		delta(t, e.discover(0, h.name), 3, "SshAuthorizedKey", nil, nil, []string{id})

		d := e.diff(h.name, "0", "3")
		if n := len(ofKind(d.Objects.Added, "SshAuthorizedKey")) + len(ofKind(d.Objects.Changed, "SshAuthorizedKey")) + len(ofKind(d.Objects.Removed, "SshAuthorizedKey")); n != 0 {
			t.Errorf("diff 0 3: objects = %+v, want no SshAuthorizedKey: the key came and went", d.Objects)
		}
		e.settle(t, h)
	})
}

// TestSudoRuleHandChange is acceptance item 3 of L1.1 for the SudoRule
// kind: a sudoers file added under /etc/sudoers.d is one added object,
// named by its path; a changed rule is one changed object; removing the
// file removes it.
func TestSudoRuleHandChange(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	eachRootHost(t, func(t *testing.T, h labHost) {
		const path = "/etc/sudoers.d/lemano-e2e-rule"
		const key = "SudoRule/" + path
		r := newRemote(t, h)
		r.restore(t, "rm -f "+path)

		e := firstPass(t, h).env(t)
		write := func(command string) {
			r.must(t, "umask 077\nprintf '%s\\n' 'lemano-e2e ALL=(root) NOPASSWD: "+command+"' > /tmp/lemano-e2e-rule\n"+
				"visudo --check --quiet --file /tmp/lemano-e2e-rule\nchmod 440 /tmp/lemano-e2e-rule\nmv /tmp/lemano-e2e-rule "+path, true)
		}

		write("/usr/bin/true")
		delta(t, e.discover(0, h.name), 1, "SudoRule", []string{key}, nil, nil)
		st := runReadStep(t, h, "SudoRule", true).objects[path]
		if st["entries"] != int64(1) {
			t.Errorf("SudoRule %s = %v, want one entry", path, st)
		}

		write("/usr/bin/false")
		delta(t, e.discover(0, h.name), 2, "SudoRule", nil, []string{key}, nil)

		r.must(t, "rm "+path, true)
		delta(t, e.discover(0, h.name), 3, "SudoRule", nil, nil, []string{key})

		d := e.diff(h.name, "0", "3")
		if n := len(ofKind(d.Objects.Added, "SudoRule")) + len(ofKind(d.Objects.Changed, "SudoRule")) + len(ofKind(d.Objects.Removed, "SudoRule")); n != 0 {
			t.Errorf("diff 0 3: objects = %+v, want no SudoRule: the file came and went", d.Objects)
		}
		e.settle(t, h)
	})
}
