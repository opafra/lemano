// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package files holds the engine's rules for the File kind's objects:
// which paths are left out of discovery, how a package manager's parked
// copy of a configuration file is attached to the file it belongs to, and
// how large a file's content may be to be stored.
//
// The shipped exclusion list ([Exclusions]) names files under /etc that
// are generated or rewritten by programs rather than configured: caches,
// lock files, runtime state, editor backups, version-control folders. It
// is versioned with the engine ([ExclusionsVersion]); a change to it is a
// change of what Lemano records, made in this one place.
//
// Parked copies (*.dpkg-dist, *.ucf-new, *.rpmnew and the like) are what
// a package manager leaves when an upgrade brings a new default for a
// configuration file the administrator changed. They are not recorded as
// files of their own but listed on the file they belong to
// ([FoldParked]), where they show that the new default was not merged.
package files
