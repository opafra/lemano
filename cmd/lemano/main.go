// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Command lemano discovers the state of Linux servers over SSH and keeps
// it as a verifiable history.
package main

import (
	"os"
	// Log lines on a host carry its local time, read in the host's time
	// zone by name. A controller without a zone database (Windows, a
	// minimal container) would fall back to the current offset, putting
	// lines from before a daylight saving change an hour off. The
	// embedded copy is used only when the system has none.
	_ "time/tzdata"

	"github.com/opafra/lemano/internal/buildinfo"
	"github.com/opafra/lemano/internal/cli"
)

// version is the release version, set at build time with
// -ldflags "-X main.version=v0.1.0". A build by go install leaves it as it
// is and the module's version is reported instead.
var version = "dev"

func main() {
	os.Exit(cli.Main(buildinfo.Version(version)))
}
