// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package dnfhistory

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// schema is the part of dnf 4's history schema that is read, as dnf
// creates it.
const schema = `
CREATE TABLE trans (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	dt_begin INTEGER NOT NULL,
	dt_end INTEGER,
	rpmdb_version_begin TEXT,
	rpmdb_version_end TEXT,
	releasever TEXT NOT NULL,
	user_id INTEGER NOT NULL,
	cmdline TEXT,
	state INTEGER NOT NULL,
	comment TEXT DEFAULT '',
	persistence INTEGER DEFAULT 0);
CREATE TABLE repo (id INTEGER PRIMARY KEY, repoid TEXT NOT NULL);
CREATE TABLE item (id INTEGER PRIMARY KEY, item_type INTEGER NOT NULL);
CREATE TABLE trans_item (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	trans_id INTEGER REFERENCES trans(id),
	item_id INTEGER REFERENCES item(id),
	repo_id INTEGER REFERENCES repo(id),
	action INTEGER NOT NULL,
	reason INTEGER NOT NULL,
	state INTEGER NOT NULL);
CREATE TABLE rpm (
	item_id INTEGER UNIQUE NOT NULL,
	name TEXT NOT NULL,
	epoch INTEGER NOT NULL,
	version TEXT NOT NULL,
	release TEXT NOT NULL,
	arch TEXT NOT NULL,
	CONSTRAINT rpm_unique_nevra UNIQUE (name, epoch, version, release, arch));
INSERT INTO repo VALUES (1, 'baseos');
`

// item is one row of a test transaction.
type testItem struct {
	name, version, arch string
	action              Action
	reason              Reason
}

// builder writes a history database the way dnf does, in WAL mode, and
// keeps its connection open so that the log is not checkpointed away.
type builder struct {
	t    *testing.T
	dir  string
	db   *sql.DB
	item int
}

func newBuilder(t *testing.T) *builder {
	t.Helper()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(dir, "history.sqlite"))+
		"?_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	b := &builder{t: t, dir: dir, db: db}
	b.exec(schema)
	return b
}

func (b *builder) exec(q string, args ...any) {
	b.t.Helper()
	if _, err := b.db.Exec(q, args...); err != nil {
		b.t.Fatalf("%s: %v", q, err)
	}
}

// trans records one transaction.
func (b *builder) trans(id int64, begin int64, uid int64, cmdline string, state int, items ...testItem) {
	b.t.Helper()
	b.exec(`INSERT INTO trans (id, dt_begin, dt_end, releasever, user_id, cmdline, state) VALUES (?, ?, ?, '9', ?, ?, ?)`,
		id, begin, begin+3, uid, cmdline, state)
	for _, it := range items {
		var itemID int
		err := b.db.QueryRow(`SELECT item_id FROM rpm WHERE name = ? AND version = ? AND arch = ?`, it.name, it.version, it.arch).Scan(&itemID)
		if errors.Is(err, sql.ErrNoRows) {
			b.item++
			itemID = b.item
			b.exec(`INSERT INTO item VALUES (?, 1)`, itemID)
			b.exec(`INSERT INTO rpm VALUES (?, ?, 0, ?, '1.el9', ?)`, itemID, it.name, it.version, it.arch)
		} else if err != nil {
			b.t.Fatal(err)
		}
		b.exec(`INSERT INTO trans_item (trans_id, item_id, repo_id, action, reason, state) VALUES (?, ?, 1, ?, ?, 1)`,
			id, itemID, int(it.action), int(it.reason))
	}
}

// checkpoint moves the log into the main file.
func (b *builder) checkpoint() { b.exec("PRAGMA wal_checkpoint(TRUNCATE)") }

// files returns the main file and the log as they are now.
func (b *builder) files() (main, wal []byte) {
	b.t.Helper()
	main, err := os.ReadFile(filepath.Join(b.dir, "history.sqlite"))
	if err != nil {
		b.t.Fatal(err)
	}
	wal, err = os.ReadFile(filepath.Join(b.dir, "history.sqlite-wal"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		b.t.Fatal(err)
	}
	return main, wal
}

// labHistory is a history like the lab's Rocky host: the image build in
// the main file, packages installed by hand later still in the log.
func labHistory(t *testing.T) (main, wal []byte) {
	b := newBuilder(t)
	b.trans(1, 1000, -1, "install bash dnf", transStateDone,
		testItem{"bash", "5.1", "x86_64", ActionInstall, ReasonUser},
		testItem{"glibc", "2.34", "x86_64", ActionInstall, ReasonDependency},
		testItem{"dnf", "4.14", "noarch", ActionInstall, ReasonUser},
		testItem{"libfoo", "1", "x86_64", ActionInstall, ReasonDependency},
	)
	b.checkpoint()
	b.trans(2, 2000, 0, "install --assumeyes procps-ng cronie", transStateDone,
		testItem{"procps-ng", "3.3", "x86_64", ActionInstall, ReasonUser},
		testItem{"cronie", "1.5", "x86_64", ActionInstall, ReasonUser},
		testItem{"cronie-anacron", "1.5", "x86_64", ActionInstall, ReasonDependency},
		// glibc upgraded: the new version keeps the reason, the replaced
		// one is not taken.
		testItem{"glibc", "2.35", "x86_64", ActionUpgrade, ReasonDependency},
		testItem{"glibc", "2.34", "x86_64", ActionUpgraded, ReasonUser},
	)
	b.trans(3, 3000, 1000, "remove libfoo", transStateDone,
		testItem{"libfoo", "1", "x86_64", ActionRemove, ReasonDependency},
	)
	// A transaction that failed is not taken.
	b.trans(4, 4000, 1000, "mark remove bash", 2,
		testItem{"bash", "5.1", "x86_64", ActionReasonChange, ReasonDependency},
	)
	main, wal = b.files()
	if len(wal) == 0 {
		t.Fatal("the test database has no log: the transactions after the checkpoint must stay in it")
	}
	return main, wal
}

func TestReasonsWithLog(t *testing.T) {
	main, wal := labHistory(t)
	h, err := Open(t.Context(), main, wal)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		pkg    Package
		want   Reason
		manual bool
	}{
		{Package{"bash", "x86_64"}, ReasonUser, true},
		{Package{"dnf", "noarch"}, ReasonUser, true},
		{Package{"glibc", "x86_64"}, ReasonDependency, false},
		// In the log only.
		{Package{"procps-ng", "x86_64"}, ReasonUser, true},
		{Package{"cronie", "x86_64"}, ReasonUser, true},
		{Package{"cronie-anacron", "x86_64"}, ReasonDependency, false},
		// Removed last: unknown, as dnf resolves it.
		{Package{"libfoo", "x86_64"}, ReasonUnknown, true},
		// Never in a transaction (installed with rpm): unknown.
		{Package{"gpg-pubkey", "noarch"}, ReasonUnknown, true},
		// Another architecture is another package.
		{Package{"bash", "i686"}, ReasonUnknown, true},
	} {
		if got := h.Reason(c.pkg); got != c.want || got.Manual() != c.manual {
			t.Errorf("Reason(%v) = %d (manual %v), want %d (manual %v)", c.pkg, got, got.Manual(), c.want, c.manual)
		}
	}
}

// TestLogIsRead fails when the log is left out: the packages installed
// after the last checkpoint would look unknown.
func TestLogIsRead(t *testing.T) {
	main, wal := labHistory(t)
	without, err := Open(t.Context(), main, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := without.Reason(Package{"cronie-anacron", "x86_64"}); got != ReasonUnknown {
		t.Fatalf("without the log, cronie-anacron = %d, want unknown: the test database does not keep it in the log", got)
	}
	with, err := Open(t.Context(), main, wal)
	if err != nil {
		t.Fatal(err)
	}
	if got := with.Reason(Package{"cronie-anacron", "x86_64"}); got != ReasonDependency {
		t.Errorf("with the log, cronie-anacron = %d, want dependency", got)
	}
}

func TestTransactions(t *testing.T) {
	main, wal := labHistory(t)
	h, err := Open(t.Context(), main, wal)
	if err != nil {
		t.Fatal(err)
	}
	got := h.Transactions(time.Unix(1500, 0), time.Unix(3001, 0))
	if len(got) != 2 || got[0].ID != 2 || got[1].ID != 3 {
		t.Fatalf("transactions = %+v, want 2 and 3", got)
	}
	tr := got[0]
	if tr.UID != 0 || tr.Cmdline != "install --assumeyes procps-ng cronie" || len(tr.Items) != 5 ||
		!tr.Begin.Equal(time.Unix(2000, 0)) || !tr.End.Equal(time.Unix(2003, 0)) {
		t.Errorf("transaction 2 = %+v", tr)
	}
	if tr.Items[0].Name != "procps-ng" || tr.Items[0].Action.String() != "install" {
		t.Errorf("first item = %+v", tr.Items[0])
	}
	// A transaction that ended before the period is out, one that began
	// before and ended in it is in.
	if got := h.Transactions(time.Unix(2002, 0), time.Unix(2002, 0)); len(got) != 1 || got[0].ID != 2 {
		t.Errorf("transactions around 2002 = %+v, want 2", got)
	}
	if got := h.Transactions(time.Unix(4000, 0), time.Unix(9000, 0)); len(got) != 0 {
		t.Errorf("failed transaction listed: %+v", got)
	}
}

// TestBrokenFrame: a frame whose checksum does not match ends the log, as
// it does for SQLite; what came before it is kept.
func TestBrokenFrame(t *testing.T) {
	main, wal := labHistory(t)
	pageSize := int(binary.BigEndian.Uint32(wal[8:12]))
	frames := (len(wal) - walHeaderSize) / (walFrameHeaderSize + pageSize)
	if frames < 2 {
		t.Fatalf("log of %d frames", frames)
	}
	broken := append([]byte(nil), wal...)
	broken[walHeaderSize+walFrameHeaderSize+10] ^= 0xff // the first frame's page data
	h, err := Open(t.Context(), main, broken)
	if err != nil {
		t.Fatal(err)
	}
	if got := h.Reason(Package{"procps-ng", "x86_64"}); got != ReasonUnknown {
		t.Errorf("procps-ng = %d after a broken first frame, want unknown (nothing of the log applied)", got)
	}
	// A log of other salts (left over from before a checkpoint) is ignored.
	stale := append([]byte(nil), wal...)
	stale[16] ^= 0xff
	if _, err := Open(t.Context(), main, stale); err != nil {
		t.Errorf("stale log: %v", err)
	}
}

func TestNotADatabase(t *testing.T) {
	for _, main := range [][]byte{nil, []byte("hello"), make([]byte, 4096)} {
		if _, err := Open(context.Background(), main, nil); !errors.Is(err, ErrCorrupt) {
			t.Errorf("Open(%d bytes) = %v, want ErrCorrupt", len(main), err)
		}
	}
	// A valid database without dnf's tables.
	b := newBuilder(t)
	b.exec("DROP TABLE trans_item")
	b.checkpoint()
	main, _ := b.files()
	if _, err := Open(t.Context(), main, nil); !errors.Is(err, ErrCorrupt) {
		t.Errorf("Open(no trans_item) = %v, want ErrCorrupt", err)
	}
}

func FuzzOpen(f *testing.F) {
	f.Add([]byte("SQLite format 3\x00"), []byte{})
	f.Fuzz(func(t *testing.T, main, wal []byte) {
		if len(main) > 1<<16 || len(wal) > 1<<16 {
			return
		}
		_, _ = Open(t.Context(), main, wal)
	})
}
