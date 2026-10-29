// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/opafra/lemano/internal/connector/fake"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/testutil"
)

// commandSecret stands for a password typed on a command line (sudo's,
// dnf's).
const commandSecret = "pa55-IN-A-COMMAND-LINE" //nolint:gosec // a marker the tests look for, not a credential

// dnfHistory writes a dnf history database in WAL mode, the way dnf
// leaves it: the image's packages in the main file, and a package
// installed by hand afterwards still in the log. It returns both files.
func dnfHistory(t *testing.T) (main, wal []byte) {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "history.sqlite")
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(file)+"?_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer func() { _ = db.Close() }()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`CREATE TABLE trans (id INTEGER PRIMARY KEY, dt_begin INTEGER NOT NULL, dt_end INTEGER, releasever TEXT NOT NULL, user_id INTEGER NOT NULL, cmdline TEXT, state INTEGER NOT NULL);
		CREATE TABLE trans_item (id INTEGER PRIMARY KEY AUTOINCREMENT, trans_id INTEGER, item_id INTEGER, repo_id INTEGER, action INTEGER NOT NULL, reason INTEGER NOT NULL, state INTEGER NOT NULL);
		CREATE TABLE rpm (item_id INTEGER UNIQUE NOT NULL, name TEXT NOT NULL, epoch INTEGER NOT NULL, version TEXT NOT NULL, release TEXT NOT NULL, arch TEXT NOT NULL);
		CREATE TABLE repo (id INTEGER PRIMARY KEY, repoid TEXT NOT NULL);
		INSERT INTO repo VALUES (1, 'baseos')`)
	item := 0
	trans := func(id, at int64, uid int64, cmdline string, items ...[3]any) {
		exec(`INSERT INTO trans VALUES (?, ?, ?, '9', ?, ?, 1)`, id, at, at+2, uid, cmdline)
		for _, it := range items {
			item++
			exec(`INSERT INTO rpm VALUES (?, ?, 0, '1', '1.el9', ?)`, item, it[0], it[1])
			exec(`INSERT INTO trans_item (trans_id, item_id, repo_id, action, reason, state) VALUES (?, ?, 1, 1, ?, 1)`, id, item, it[2])
		}
	}
	trans(1, 1000, -1, "install bash", [3]any{"bash", "x86_64", 2}, [3]any{"glibc", "x86_64", 1}, [3]any{"glibc", "i686", 1})
	exec("PRAGMA wal_checkpoint(TRUNCATE)")
	trans(2, 2000, 0, "install --assumeyes cronie "+commandSecret, [3]any{"cronie", "x86_64", 2}, [3]any{"cronie-anacron", "x86_64", 1})
	main, err = os.ReadFile(filepath.Join(dir, "history.sqlite")) //nolint:gosec // a file the test just wrote
	if err != nil {
		t.Fatal(err)
	}
	wal, err = os.ReadFile(filepath.Join(dir, "history.sqlite-wal")) //nolint:gosec // a file the test just wrote
	if err != nil || len(wal) == 0 {
		t.Fatalf("no log: %v", err)
	}
	return main, wal
}

func rpmPackage(name, arch string) testutil.Object {
	return testutil.Object{Kind: "Package", ID: name, Fields: [][2]string{
		{"version", "1-1.el9"}, {"arch", arch}, {"state", "installed"}, {"held", "false"},
		{"unavailable.manual", "NeedsDnf"}, {"unavailable.origin", "NeedsDnf"}, {"unavailable.candidate", "NeedsDnf"},
		{"unavailable.installedWithSystem", "NeedsDnf"},
	}}
}

func rockyInventory(objs ...testutil.Object) fake.Response {
	facts := testutil.SetFact(testutil.DebianFacts("web-07"), discovery.FactOSID, "rocky")
	facts = testutil.SetFact(facts, discovery.FactOSIDLike, "rhel centos fedora")
	facts = testutil.SetFact(facts, discovery.FactOSVersionID, "9.8")
	return fake.Response{Stdout: testutil.Stream{Facts: facts, Objects: objs}.Bytes()}
}

// TestDnfManual: on the RHEL family, manual comes from dnf's history, the
// write-ahead log included; nothing of the database is stored.
func TestDnfManual(t *testing.T) {
	main, wal := dnfHistory(t)
	h := newBuiltinHarness(t)
	h.host("web-07",
		rockyInventory(rpmPackage("bash", "x86_64"), rpmPackage("glibc", "x86_64"), rpmPackage("glibc.i686", "i686"),
			rpmPackage("cronie", "x86_64"), rpmPackage("cronie-anacron", "x86_64"), rpmPackage("hand-made", "noarch")),
		fake.Response{Stdout: testutil.Stream{Contents: []testutil.Content{
			{Path: "data:" + discovery.DnfHistoryPath, Data: main},
			{Path: "data:" + discovery.DnfHistoryWAL, Data: wal},
		}}.Bytes()},
	)
	r := h.discoverFull(t, target("web-07", nil))
	if r.Generation == nil || len(r.Errors) != 0 {
		t.Fatalf("pass = %+v", r)
	}
	for id, want := range map[string]bool{
		"bash": true, "glibc": false, "glibc.i686": false,
		// In the log only.
		"cronie": true, "cronie-anacron": false,
		// In no transaction: installed with rpm, by hand.
		"hand-made": true,
	} {
		st := h.record(t, 0, "Package/"+id)["status"].(map[string]any)
		if st["manual"] != want {
			t.Errorf("%s: manual = %v, want %v", id, st["manual"], want)
		}
		// The first transaction installed the system.
		if sys := id == "bash" || id == "glibc" || id == "glibc.i686"; st["installedWithSystem"] != sys {
			t.Errorf("%s: installedWithSystem = %v, want %v", id, st["installedWithSystem"], sys)
		}
		if u, _ := st["unavailable"].(map[string]any); u["manual"] != nil || u["origin"] != nil || u["candidate"] != "NeedsDnf" {
			t.Errorf("%s: unavailable = %v, want candidate only", id, u)
		}
		// The repository dnf recorded; nothing names a package installed
		// with rpm.
		wantOrigin := "baseos"
		if id == "hand-made" {
			wantOrigin = "local"
		}
		if st["origin"] != wantOrigin {
			t.Errorf("%s: origin = %v, want %s", id, st["origin"], wantOrigin)
		}
	}
	if call := h.fake.Calls()[1].Script; !bytes.Contains(call, []byte(b64(discovery.DnfHistoryWAL))) {
		t.Error("the data script did not ask for the log")
	}
	if bytes.Contains(h.storeBytes(t), []byte(commandSecret)) || bytes.Contains(h.storeBytes(t), []byte("install bash")) {
		t.Error("the store holds the history database")
	}
}

// TestDnfManualUnavailable: without a history database, or with one that
// cannot be read, manual and origin stay unavailable with the reason.
func TestDnfManualUnavailable(t *testing.T) {
	for _, c := range []struct {
		name   string
		resp   testutil.Stream
		reason string
		errs   int
	}{
		{"absent", testutil.Stream{KindErrors: []testutil.KindError{{Kind: discovery.DataKind, Scope: "data:" + discovery.DnfHistoryPath, Message: discovery.DataNotFound}}}, discovery.ReasonNoDnfHistory, 0},
		{"unreadable", testutil.Stream{KindErrors: []testutil.KindError{{Kind: discovery.DataKind, Scope: "data:" + discovery.DnfHistoryPath, Message: "permission denied"}}}, discovery.ReasonDnfHistoryNotRead, 1},
		{"corrupt", testutil.Stream{Contents: []testutil.Content{{Path: "data:" + discovery.DnfHistoryPath, Data: []byte("not a database")}}}, discovery.ReasonDnfHistoryNotRead, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newBuiltinHarness(t)
			h.host("web-07", rockyInventory(rpmPackage("bash", "x86_64")), fake.Response{Stdout: c.resp.Bytes()})
			r := h.discoverFull(t, target("web-07", nil))
			if r.Generation == nil || len(r.Errors) != c.errs {
				t.Fatalf("pass = %+v, want %d errors", r, c.errs)
			}
			if c.errs > 0 && r.Result != "partial" {
				t.Errorf("result = %s, want partial: the history could not be read", r.Result)
			}
			st := h.record(t, 0, "Package/bash")["status"].(map[string]any)
			if u, _ := st["unavailable"].(map[string]any); st["manual"] != nil || st["origin"] != nil || u["manual"] != c.reason || u["origin"] != c.reason || u["installedWithSystem"] != c.reason {
				t.Errorf("status = %v, want manual and origin unavailable: %s", st, c.reason)
			}
		})
	}
}
