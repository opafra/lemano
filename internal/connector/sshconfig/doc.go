// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package sshconfig resolves a target's connection settings from the
// user's ssh configuration with the local OpenSSH client's "ssh -G",
// which prints the configuration after every Host, Match and Include
// block has been applied, exactly as ssh itself would apply it. Nothing
// here parses the configuration files.
//
// A setting the target file states wins: it is passed to ssh -G as a
// command-line option, as "ssh -o" would pass it. ssh -G also prints
// OpenSSH's own defaults (the local user name, port 22, the default
// identity files), which are not configured values; they are told apart
// by a second run with "-F none", which reads no configuration file and
// so prints the defaults only. A value that differs between the two runs
// comes from the configuration; otherwise Lemano's own default applies.
// A User equal to the local user name, which looks like the default in
// both runs, is told apart by a third run through a temporary file that
// includes the same files and sets a marker user last (see
// userConfigured). When no identity file is configured, OpenSSH's default
// files are used, as ssh lists them.
//
// Settings that would weaken host key checking (StrictHostKeyChecking,
// UserKnownHostsFile, GlobalKnownHostsFile, HostKeyAlias, UpdateHostKeys,
// VerifyHostKeyDNS) are never read: Lemano pins host keys in its own
// known_hosts file whatever the configuration says.
package sshconfig
