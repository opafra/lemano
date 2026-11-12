// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package ssh is the SSH connector: it reaches a target over one SSH
// connection, runs scripts sent on standard input as "sudo -n sh -s" or
// "sh -s", and streams their output back. The connector writes nothing on
// the host itself; what changes a host is the script a caller sends.
//
// Host keys are pinned in an OpenSSH-format known_hosts file of Lemano's
// own. An unknown key is refused unless [Config.AcceptNewHostKey] is set,
// which has the semantics of OpenSSH's "StrictHostKeyChecking accept-new":
// new keys are added, changed keys are never accepted. A changed key is
// replaced only by [Connector.Rekey], given the exact new fingerprint.
//
// Credentials are references (see connector.ParseCredential), resolved
// when a session opens: the SSH agent, an unencrypted key file, a key in
// an environment variable, or a secret provider through [SecretResolver].
package ssh
