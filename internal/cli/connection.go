// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
)

// sourceText says where a connection setting came from, in words.
func sourceText(c *v1alpha1.Connection, setting string) string {
	switch c.Sources[setting] {
	case v1alpha1.SourceTarget:
		return "target file"
	case v1alpha1.SourceSSHConfig:
		return "ssh config"
	case v1alpha1.SourceDefault:
		return "default"
	}
	return ""
}

// printConnection says, below the table of one target, how its latest
// discover reached it and where each setting came from.
func printConnection(w io.Writer, t v1alpha1.Target) {
	if t.Status == nil || t.Status.Connection == nil {
		return
	}
	c := t.Status.Connection
	setting := func(name, value, key string) string {
		if src := sourceText(c, key); src != "" {
			return fmt.Sprintf("%s %s (%s)", name, value, src)
		}
		return name + " " + value
	}
	_, _ = fmt.Fprintf(w, "connection: %s, %s, %s\n",
		setting("user", c.User, "user"), setting("host", c.Host, "host"), setting("port", fmt.Sprint(c.Port), "port"))
	if len(c.Jumps) > 0 {
		_, _ = fmt.Fprintf(w, "  through jump hosts: %s (%s)\n", strings.Join(c.Jumps, ", "), sourceText(c, "proxyJump"))
	}
	if c.ProxyCommand {
		src := sourceText(c, "proxyCommand")
		if src == "" {
			src = "ssh config"
		}
		_, _ = fmt.Fprintf(w, "  through a proxy command (%s)\n", src)
	}
	if len(c.IdentityFiles) > 0 {
		only := ""
		if c.IdentitiesOnly {
			only = ", only these"
		}
		_, _ = fmt.Fprintf(w, "  identity files: %s (ssh config%s)\n", strings.Join(c.IdentityFiles, ", "), only)
	}
	if c.Password != "" {
		_, _ = fmt.Fprintf(w, "  logged in with the password (%s)\n", c.Password)
	}
	if c.SudoPassword != "" {
		_, _ = fmt.Fprintf(w, "  sudo with the sudo password (%s)\n", c.SudoPassword)
	}
	if c.IdentityAgent != "" {
		_, _ = fmt.Fprintf(w, "  agent: %s (ssh config)\n", c.IdentityAgent)
	}
	_, _ = fmt.Fprintf(w, "  ssh config: %s\n", sshConfigText(c))
	for _, n := range c.Notes {
		_, _ = fmt.Fprintf(w, "  ignored: %s\n", n)
	}
}

// sshConfigText says whether the ssh configuration was read, and why not.
func sshConfigText(c *v1alpha1.Connection) string {
	switch c.SSHConfig {
	case v1alpha1.SSHConfigRead:
		return "read"
	case v1alpha1.SSHConfigOff:
		return "off: " + c.SSHConfigReason
	default:
		return "not read: " + c.SSHConfigReason
	}
}

// printSSHConfigNotes says once per reason, on standard error, that the
// ssh configuration could not be read for some targets, which then used
// their own files' settings only. Turning it off on purpose is not
// repeated here.
func printSSHConfigNotes(w io.Writer, results []v1alpha1.DiscoverResult) {
	var reasons []string
	for _, r := range results {
		if c := r.Connection; c != nil && c.SSHConfig == v1alpha1.SSHConfigUnavailable && !slices.Contains(reasons, c.SSHConfigReason) {
			reasons = append(reasons, c.SSHConfigReason)
		}
	}
	for _, reason := range reasons {
		_, _ = fmt.Fprintf(w, "note: your ssh configuration was not read (%s); targets were reached with their own files' settings only\n", reason)
	}
}
