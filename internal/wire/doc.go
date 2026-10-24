// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package wire reads and writes the record stream that Lemano's discovery
// scripts print on a target host.
//
// A stream is plain text with one record per line. Fields are separated by
// a single tab, and the first field is the record type, one ASCII capital
// letter. Fields that carry free text are standard base64 with padding, so
// a POSIX shell can produce any value without escaping. Wire version 1
// defines six record types:
//
//	H  wire version, script version, pass ID, start time
//	F  fact name, value (base64)
//	O  kind, identity (base64), field name, value (base64)
//	C  identity (base64), chunk number, data (base64)
//	E  kind, scope (base64), message (base64)
//	Z  record counts, end time
//
// Times are RFC 3339 in UTC. Names, kinds, versions and pass IDs are plain
// tokens of printable ASCII without spaces. A chunk carries at most
// [MaxChunkBytes] bytes of decoded data.
//
// The header is the first record and the footer the last. The footer lists
// how many records of each type the script printed before it, as
// comma-separated TYPE=N pairs ("E=0,F=11,H=1"), and the [Reader] compares
// them with what it received, so a lost or duplicated line is noticed. A
// stream that ends without a footer was cut off: the script was killed, the
// connection dropped or the pass ran out of time.
//
// Record types the reader does not know are skipped, though still counted,
// so a newer script can add records without breaking an older engine.
// Records of a known type must have exactly the fields listed above; adding
// a field means a new wire version.
//
// The reader holds one line in memory at a time. [Limits] caps the length
// of a line and the size of the whole stream, so a broken or hostile host
// cannot exhaust the engine's memory. Error messages name the line number
// and the problem but never quote the line, since a value may be sensitive.
package wire
