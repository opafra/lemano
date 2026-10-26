// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package attribution says what a host's own logs record about the
// changes a discovery pass found: for each object added, changed or
// removed since the previous pass, the evidence of that period, with a
// confidence (package, evidence or unknown). It never guesses: a record
// counts only when it names the object, and only when it falls in the
// period between the two passes.
//
// The sources, as the evidence script sends them:
//
//   - package logs: apt's history (with the command line and the user who
//     asked), dpkg's log, dnf's history database (user and command line)
//     and dnf's rpm log. A package named there is attributed with
//     confidence package, and so is a file that package owns;
//   - the journal: sudo's command lines and sshd's logins. A command whose
//     arguments name the object (its path, or its identity) is evidence;
//     the login of the user who ran it, in the period, is added to it;
//   - auditd's records, when its rules were already in place: a system
//     call on the object's path is evidence.
//
// Command lines can hold secrets (a password passed as an argument), so
// they never appear in an attribution: only the program and the keyed
// hash of the whole line, sealed by the caller's function.
package attribution
