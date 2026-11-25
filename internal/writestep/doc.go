// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package writestep builds and reads the write step of a revert: the one
// script of Lemano that changes a host.
//
// Discovery only reads. A revert sends this script instead, over the same
// session and with the same sudo paths, as one POSIX sh script on standard
// input. The script holds the requests (write a file, delete a file, set a
// sysctl key, reload a unit, arm a trial) and prints one answer for each.
//
// # Requests
//
//   - [Write]: replaces or creates a regular file with the content, owner,
//     group and mode given, only if the file still has the SHA-256 the
//     engine expects (or is still absent). The content is written to a
//     temporary file beside the target, validated when a validator is
//     named, and moved into place atomically. The check of the expected
//     SHA-256 is repeated right before the rename.
//   - [Delete]: removes a regular file that still has the expected SHA-256.
//   - [Sysctl]: sets a live kernel value with sysctl -w.
//   - [Reload]: reloads a service unit once something was changed; sshd
//     only after sshd -t passes on the configuration as it is then; ufw,
//     whose unit has no reload action, with ufw reload.
//   - [Trial]: before anything is written, leaves in a root-only folder the
//     current version of every file the requests touch, an undo script and
//     a timer that runs it after the window, so that a change that cuts
//     the engine's access is undone by the host itself. [Confirm] keeps the
//     changes and removes all of it; [Undo] undoes now.
//
// Requests travel inside the script, as the standard input of the step
// (never on a command line). File content and values are base64, and a
// write carries the SHA-256 of its content, which the file written on the
// host must have before it replaces the live one. The shell code that
// writes files (writefile.sh) is part of this script and of a trial's
// undo script only: discovery scripts never carry it.
//
// # Answers
//
// The script prints a header, one A record per request in the order of
// [Request.Ordered] (the trial first), and a footer with the count. Each
// answer says applied, skipped (nothing was touched: the file changed since
// the preview, is not a regular file, or a trial could not be armed) or
// failed, with a fixed reason; a file written also carries the SHA-256 of
// its new content. The answer to a trial timed with at carries one more
// field, the seconds from the answer until the job runs: at works in whole
// minutes, so the undo comes after the window, and the engine shows the
// time the host gave. Reasons are fixed texts: file content never reaches
// an answer. [ParseResult] reads the stream and checks it is whole.
//
// # What the step writes
//
// Only the paths named, the sysctl keys named and, for a trial, the
// folder /var/lib/lemano/trial/<id> and the boot unit described below. A
// temporary file named .lemano-<pid>-<n>.tmp exists beside a target while
// it is written and is removed on every path out, including a dropped
// connection.
//
// A trial's timer is transient (systemd-run, or at when systemd is not the
// init system). Under systemd the trial also leaves
// /etc/systemd/system/lemano-trial-boot-<id>.service, enabled into
// sysinit.target and ordered before the SSH units, which runs the undo
// script at boot when the trial was not confirmed; every way of ending a
// trial removes it.
package writestep
