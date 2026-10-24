// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package discovery holds the scripts that read a target host and turns
// their output into a discovery document.
//
// A script travels to the host on the SSH session's standard input and
// prints a record stream (package wire). [Build] reads that stream and
// returns a [Document], the normalised description of the host that the
// rest of the engine works with; schemas/discovery-document.json is its
// JSON Schema.
//
// The identity script ([IdentityScript]) reads the facts that identify a
// host: its machine and boot IDs, host name, operating system,
// architecture, kernel and uptime. A host's raw machine ID and boot ID are
// never used directly, as systemd's manual asks: the host is known by an
// application-specific ID derived from them with Lemano's fixed
// application ID ([AppID]), computed on the host by systemd-id128 or, when
// that tool is missing, by [AppSpecificID] as soon as the raw value
// arrives. The raw value is then discarded and never stored.
//
// Some facts change without meaning anything ([VolatileFacts]): the
// uptime always grows and the boot ID changes at each reboot. They are
// reported with each pass but are no reason to record a new generation.
package discovery
