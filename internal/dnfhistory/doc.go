// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package dnfhistory reads dnf's transaction history database (dnf 4,
// /var/lib/dnf/history.sqlite) from a copy of its bytes, without running
// dnf on the host and without writing the copy to disk.
//
// dnf keeps the database in SQLite's write-ahead-log mode, so recent
// transactions often sit in the -wal file beside it until the next
// checkpoint. [Open] replays the committed frames of the log onto the
// main file's pages, as SQLite's own recovery does, and opens the result
// as an in-memory database that only answers queries.
//
// Three things are read from it:
//
//   - each installed package's reason, as dnf resolves it: the reason of
//     the package's latest item in a completed transaction, leaving out
//     the items that record the version replaced (downgraded, obsoleted,
//     upgraded, reinstalled); a package whose latest item removed it, or
//     that no transaction names, has the reason unknown ([History.Reason]);
//   - the repository each installed version came from, as dnf resolves it:
//     the repository the latest item for that version names, the items
//     that record a replaced version left out ([History.Repo]);
//   - the transactions of a period, with who ran them, their command line
//     and the packages they changed ([History.Transactions]), for
//     attribution.
//
// The database comes from the host and is not trusted: its size is
// bounded by the caller, SQLite reads it in defensive mode with untrusted
// schema objects refused, and only these fixed queries run on it.
package dnfhistory
