// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Command lemano-ansible is the Ansible integration of lemano. It is
// installed beside lemano and run as "lemano ansible": it imports the
// hosts of an Ansible inventory as targets and gives lemano the passwords
// that ansible:// references of target files name.
package main

import (
	"os"

	"github.com/opafra/lemano/internal/integrations/ansible/command"
)

// version is the release version, set at build time with
// -ldflags "-X main.version=v0.1.0".
var version = "dev"

func main() {
	os.Exit(command.Main(version))
}
