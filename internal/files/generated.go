// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"path"
	"strings"
)

// GeneratedVersion is the version of the shipped list of generated paths.
// It changes whenever the list changes.
const GeneratedVersion = 1

// GeneratedPath is a place that package scripts and system tools fill
// with links and files nobody wrote by hand. A path that belongs to no
// package but lies in such a place is counted, not listed, in the state
// of a target.
type GeneratedPath struct {
	// Pattern is an absolute path; "*", "?" and "[...]" match within one
	// path element, and a match covers everything below it.
	Pattern string
	// LinksOnly limits the place to symbolic links: a regular file put
	// there is not generated.
	LinksOnly bool
}

// Generated is the shipped list. That a path belongs to no package
// proves neither that it was made by hand nor that it was not: the list
// names the places where package scripts, update-alternatives,
// systemctl enable, the account tools and the certificate tools write.
var Generated = []GeneratedPath{
	// update-alternatives.
	{Pattern: "/etc/alternatives", LinksOnly: true},
	// Links systemctl enable and package scripts make.
	{Pattern: "/etc/systemd/system/*.wants", LinksOnly: true},
	{Pattern: "/etc/systemd/system/*.requires", LinksOnly: true},
	{Pattern: "/etc/systemd/system/*.upholds", LinksOnly: true},
	{Pattern: "/etc/systemd/user/*.wants", LinksOnly: true},
	{Pattern: "/etc/systemd/user/*.requires", LinksOnly: true},
	// Start and stop links of System V init scripts.
	{Pattern: "/etc/rc?.d", LinksOnly: true},
	{Pattern: "/etc/rc.d/rc?.d", LinksOnly: true},
	// Hash links to the certificates, the bundle built from them, and the
	// trust store the same tools extract.
	{Pattern: "/etc/ssl/certs", LinksOnly: true},
	{Pattern: "/etc/ssl/certs/ca-certificates.crt"},
	{Pattern: "/etc/pki/ca-trust/extracted"},
	// The link to the origin of the distribution.
	{Pattern: "/etc/dpkg/origins", LinksOnly: true},
	// Copies the account tools keep of the account files.
	{Pattern: "/etc/passwd-"}, {Pattern: "/etc/shadow-"},
	{Pattern: "/etc/group-"}, {Pattern: "/etc/gshadow-"},
	{Pattern: "/etc/subuid-"}, {Pattern: "/etc/subgid-"},
	// Host keys generated when the SSH server is installed, and the
	// marker systemd keeps of the last update.
	{Pattern: "/etc/ssh/ssh_host_*"},
	{Pattern: "/etc/.updated"},
}

// IsGenerated reports whether p, of file type fileType ("file", "dir" or
// "symlink"), lies in a generated place.
func IsGenerated(p, fileType string) bool {
	elems := strings.Split(strings.Trim(path.Clean(p), "/"), "/")
	for _, g := range Generated {
		if g.LinksOnly && fileType != "symlink" {
			continue
		}
		if matchPrefix(strings.Split(strings.Trim(g.Pattern, "/"), "/"), elems) {
			return true
		}
	}
	return false
}
