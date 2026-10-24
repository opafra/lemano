// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Command lemano discovers the state of Linux servers over SSH and keeps
// it as a verifiable history.
package main

import (
	"os"

	"github.com/opafra/lemano/internal/cli"
)

// version is the release version, set at build time with
// -ldflags "-X main.version=v0.1.0".
var version = "dev"

func main() {
	os.Exit(cli.Main(version))
}
