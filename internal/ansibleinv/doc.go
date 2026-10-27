// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package ansibleinv turns an Ansible inventory into target files.
//
// The inventory is never parsed here. Ansible's own ansible-inventory
// command evaluates it (INI and YAML files, dynamic inventories, group and
// host variables, plugins) and prints it as JSON; [Run] runs that command,
// and [Parse] reads its output or a file saved from it. [Convert] maps each
// host's connection variables to a target and each group to a label, and
// [Merge] writes the targets into one generated file that a later import
// rewrites.
//
// # Secrets
//
// The JSON carries every host variable, passwords included. It is read in
// memory, used for the few variables that map to a target setting and then
// dropped: no value is written, logged or put in an error or a report. The
// password variables are never read for their value; a warning names the
// variable and the host. Errors from reading the JSON carry a position at
// most, and the command's own error output, which can quote inventory
// lines, is not shown.
package ansibleinv
