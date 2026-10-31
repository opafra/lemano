// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package dnfhistory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"time"

	// The SQLite driver the store uses, registered as "sqlite".
	_ "modernc.org/sqlite"
)

// Reason is why a package is installed, as dnf records it
// (TransactionItemReason).
type Reason int

// The reasons dnf records.
const (
	ReasonUnknown        Reason = 0
	ReasonDependency     Reason = 1
	ReasonUser           Reason = 2
	ReasonClean          Reason = 3
	ReasonWeakDependency Reason = 4
	ReasonGroup          Reason = 5
)

// Manual reports whether a package with this reason counts as installed
// by hand: asked for by a user, or unknown to dnf (most likely installed
// with rpm directly), as dnf's own list of user-installed packages counts
// it.
func (r Reason) Manual() bool {
	return r == ReasonUser || r == ReasonUnknown
}

// Action is what a transaction did to a package (TransactionItemAction).
type Action int

// The actions dnf records. The ones ending in -ed record the version that
// was replaced.
const (
	ActionInstall      Action = 1
	ActionDowngrade    Action = 2
	ActionDowngraded   Action = 3
	ActionObsolete     Action = 4
	ActionObsoleted    Action = 5
	ActionUpgrade      Action = 6
	ActionUpgraded     Action = 7
	ActionRemove       Action = 8
	ActionReinstall    Action = 9
	ActionReinstalled  Action = 10
	ActionReasonChange Action = 11
)

// String names an action in one lowercase word, or "" for an action this
// package does not know.
func (a Action) String() string {
	switch a {
	case ActionInstall:
		return "install"
	case ActionDowngrade:
		return "downgrade"
	case ActionDowngraded:
		return "downgraded"
	case ActionObsolete:
		return "obsolete"
	case ActionObsoleted:
		return "obsoleted"
	case ActionUpgrade:
		return "upgrade"
	case ActionUpgraded:
		return "upgraded"
	case ActionRemove:
		return "remove"
	case ActionReinstall:
		return "reinstall"
	case ActionReinstalled:
		return "reinstalled"
	case ActionReasonChange:
		return "reason-change"
	}
	return ""
}

// replaced reports whether the action records the version a transaction
// replaced rather than what it left on the system.
func (a Action) replaced() bool {
	return a == ActionDowngraded || a == ActionObsoleted || a == ActionUpgraded || a == ActionReinstalled
}

// transStateDone is a transaction that completed.
const transStateDone = 1

// Package names one package: its name and architecture.
type Package struct {
	Name string
	Arch string
}

// Item is one package a transaction changed.
type Item struct {
	Package
	Action Action
}

// Transaction is one completed dnf transaction.
type Transaction struct {
	ID int64
	// Begin and End are when it started and ended, as the host's clock
	// gave them; End is Begin when dnf recorded no end.
	Begin, End time.Time
	// UID is the login user ID dnf recorded; -1 when it had none.
	UID int64
	// Cmdline is dnf's command line, without the program name. It can
	// hold anything a user typed: the caller treats it as sensitive.
	Cmdline string
	// Items are the packages it changed, in the order dnf recorded them.
	Items []Item
}

// History is what was read from one copy of the database.
type History struct {
	reasons      map[Package]Reason
	repos        map[NEVRA]string
	transactions []Transaction
}

// NEVRA names one version of a package: its name, epoch, version,
// release and architecture, as dnf's history keeps them (the epoch is 0
// when the package has none).
type NEVRA struct {
	Package
	Epoch            int64
	Version, Release string
}

// Repo returns the repository an installed version of a package came
// from, as dnf names it: the ID of the repository named by the latest
// item of a completed transaction for this version, the items that record
// a replaced version left out. It is "@System" for a package dnf found
// installed already, and "@commandline" for a file given to it. ok is false
// when no transaction names this version (the package was installed with
// rpm directly).
func (h *History) Repo(n NEVRA) (repo string, ok bool) {
	repo, ok = h.repos[n]
	return repo, ok
}

// Reason returns a package's reason, as dnf resolves it: the reason of
// its latest item in a completed transaction, the items that record a
// replaced version left out; unknown when that item removed it or when no
// transaction names it.
func (h *History) Reason(p Package) Reason {
	return h.reasons[p]
}

// InstalledWithSystem reports whether the first completed transaction
// of the history, the one that installed the system, installed p.
func (h *History) InstalledWithSystem(p Package) bool {
	if len(h.transactions) == 0 {
		return false
	}
	for _, it := range h.transactions[0].Items {
		if it.Package == p && it.Action == ActionInstall {
			return true
		}
	}
	return false
}

// FirstInstalled returns when the oldest transaction that installed p
// began; ok is false when no transaction of the history installed it.
func (h *History) FirstInstalled(p Package) (t time.Time, ok bool) {
	for _, tr := range h.transactions {
		for _, it := range tr.Items {
			if it.Package == p && it.Action == ActionInstall {
				return tr.Begin, true
			}
		}
	}
	return time.Time{}, false
}

// Transactions returns the transactions that ended at or after from and
// began at or before to, oldest first.
func (h *History) Transactions(from, to time.Time) []Transaction {
	var out []Transaction
	for _, t := range h.transactions {
		if !t.End.Before(from) && !t.Begin.After(to) {
			out = append(out, t)
		}
	}
	return out
}

// Open reads a copy of the database: main is the content of
// history.sqlite and wal that of history.sqlite-wal, empty when there is
// none. Nothing is written to disk: the database is opened in memory and
// closed before Open returns.
func Open(ctx context.Context, main, wal []byte) (*History, error) {
	img, err := replayWAL(main, wal)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("mode", "memory")
	// Views and triggers in a database from elsewhere may not call
	// functions with side effects; statements that can corrupt a database
	// are refused.
	q.Add("_pragma", "trusted_schema(0)")
	q.Set("_defensive", "1")
	db, err := sql.Open("sqlite", "file:dnfhistory?"+q.Encode())
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	if err := conn.Raw(func(dc any) error {
		d, ok := dc.(interface{ Deserialize([]byte) error })
		if !ok {
			return errors.New("the SQLite driver cannot load a database from memory")
		}
		return d.Deserialize(img)
	}); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	if _, err := conn.ExecContext(ctx, "PRAGMA query_only = 1"); err != nil {
		return nil, err
	}
	h := &History{reasons: map[Package]Reason{}, repos: map[NEVRA]string{}}
	if err := h.readReasons(ctx, conn); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	if err := h.readTransactions(ctx, conn); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	return h, nil
}

// readReasons resolves every package's reason in one query: the items of
// completed transactions in the order dnf wrote them, the latest one per
// package winning.
func (h *History) readReasons(ctx context.Context, conn *sql.Conn) error {
	rows, err := conn.QueryContext(ctx, `
		SELECT i.name, i.arch, i.epoch, i.version, i.release, ti.action, ti.reason, coalesce(r.repoid, '')
		FROM trans_item ti
		JOIN trans t ON ti.trans_id = t.id
		JOIN rpm i ON i.item_id = ti.item_id
		LEFT JOIN repo r ON r.id = ti.repo_id
		WHERE t.state = ?
		ORDER BY ti.trans_id, ti.id`, transStateDone)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			n              NEVRA
			action, reason int64
			repo           string
		)
		if err := rows.Scan(&n.Name, &n.Arch, &n.Epoch, &n.Version, &n.Release, &action, &reason, &repo); err != nil {
			return err
		}
		a := Action(action)
		if a.replaced() {
			continue
		}
		// The repository of a version is the one the latest item names,
		// a removal included, as dnf resolves it.
		h.repos[n] = repo
		if a == ActionRemove {
			h.reasons[n.Package] = ReasonUnknown
		} else {
			h.reasons[n.Package] = Reason(reason)
		}
	}
	return rows.Err()
}

// readTransactions reads every completed transaction with its packages.
func (h *History) readTransactions(ctx context.Context, conn *sql.Conn) error {
	rows, err := conn.QueryContext(ctx, `
		SELECT t.id, t.dt_begin, coalesce(t.dt_end, t.dt_begin), t.user_id, coalesce(t.cmdline, ''),
			i.name, i.arch, ti.action
		FROM trans t
		JOIN trans_item ti ON ti.trans_id = t.id
		JOIN rpm i ON i.item_id = ti.item_id
		WHERE t.state = ?
		ORDER BY t.id, ti.id`, transStateDone)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			id, begin, end, uid int64
			cmdline             string
			it                  Item
			action              int64
		)
		if err := rows.Scan(&id, &begin, &end, &uid, &cmdline, &it.Name, &it.Arch, &action); err != nil {
			return err
		}
		it.Action = Action(action)
		n := len(h.transactions)
		if n == 0 || h.transactions[n-1].ID != id {
			if end < begin {
				end = begin
			}
			h.transactions = append(h.transactions, Transaction{
				ID: id, Begin: time.Unix(begin, 0).UTC(), End: time.Unix(end, 0).UTC(),
				UID: uid, Cmdline: cmdline,
			})
			n++
		}
		h.transactions[n-1].Items = append(h.transactions[n-1].Items, it)
	}
	return rows.Err()
}
