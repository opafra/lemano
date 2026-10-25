// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	// The driver the store uses, registered as "sqlite": the test opens the
	// store file the way a person with a database tool could.
	_ "modernc.org/sqlite"
)

// TestVerify is acceptance item 4: the hash chain of an untouched history
// verifies, and one byte changed in the stored generation breaks it at that
// generation, with exit code 6.
func TestVerify(t *testing.T) {
	t.Parallel()
	h := pickHost(t, false, "debian-13")
	e := newEnv(t)
	e.initStore()
	e.addHost(h)
	e.discover(0, h.name, "--accept-new-host-key")
	e.discover(0, h.name)

	ok := decode[verifyOutput](t, e.expect(0, "verify", h.name, "-o", "json"))
	if !ok.OK || ok.Generations != 1 || ok.Break != nil {
		t.Errorf("untouched history: verify = %+v, want ok with 1 generation and no break", ok)
	}
	if human := e.expect(0, "verify", h.name); !strings.Contains(human.Stdout, "verifies") {
		t.Errorf("verify should say the chain verifies:\n%s", human.Stdout)
	}

	changed := changeOneByte(t, e.storePath(), h.name)
	t.Logf("changed one byte of generation 0: %s", changed)

	broken := decode[verifyOutput](t, e.expect(6, "verify", h.name, "-o", "json"))
	if broken.OK || broken.Break == nil || broken.Break.Seq != 0 || broken.Break.Kind != "hash-mismatch" {
		t.Errorf("tampered history: verify = %+v, want not ok, a break at generation 0 of kind hash-mismatch", broken)
	}
	human := e.expect(6, "verify", h.name)
	if !strings.Contains(human.Stdout, "broken at generation 0") {
		t.Errorf("verify should report the break at generation 0:\n%s", human.Stdout)
	}
	if !strings.Contains(human.Stderr, "does not verify") {
		t.Errorf("verify should say on standard error that the history does not verify:\n%s", human.Stderr)
	}
}

// changeOneByte changes one byte in the stored record of generation 0 of a
// target, in the store file, behind lemano's back: the first letter of the
// host name it recorded, which keeps the record valid JSON. It returns what
// it did, for the log.
func changeOneByte(t *testing.T, storePath, target string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	db, err := sql.Open("sqlite", "file:"+storePath+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatalf("open the store file: %v", err)
	}
	defer func() { _ = db.Close() }()

	var doc string
	if err := db.QueryRowContext(ctx, `SELECT document FROM generations WHERE target = ? AND seq = 0`, target).Scan(&doc); err != nil {
		t.Fatalf("read generation 0: %v", err)
	}
	const marker = `"hostname":"`
	at := strings.Index(doc, marker)
	if at < 0 {
		t.Fatalf("generation 0 has no hostname fact to change:\n%s", doc)
	}
	at += len(marker)
	letter := byte('z')
	if doc[at] == letter {
		letter = 'y'
	}
	changed := doc[:at] + string(letter) + doc[at+1:]
	res, err := db.ExecContext(ctx, `UPDATE generations SET document = ? WHERE target = ? AND seq = 0`, changed, target)
	if err != nil {
		t.Fatalf("write generation 0: %v", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("changed %d rows (%v), want 1", n, err)
	}
	return string(doc[at]) + " -> " + string(letter) + " at offset " + itoa(at)
}
