// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"strings"
	"time"
)

// Format is the version of the discovery document format.
const Format = 1

// Document is the normalised result of one discovery pass, as described by
// schemas/discovery-document.json.
type Document struct {
	Format     int        `json:"format"`
	PassID     string     `json:"passId"`
	Target     string     `json:"target"`
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	Result     Result     `json:"result"`
	Script     Script     `json:"script"`
	Privilege  Privilege  `json:"privilege"`
	Facts      Facts      `json:"facts"`
	// Objects is empty until the kinds are read; it is always present so
	// readers can rely on it.
	Objects []Object `json:"objects"`
	Errors  []Error  `json:"errors"`
}

// Result says whether a pass read everything it tried to read.
type Result string

// Pass results. A pass that never connected is recorded by the engine
// without a document.
const (
	// ResultComplete: the stream was whole and nothing failed.
	ResultComplete Result = "complete"
	// ResultPartial: the stream was cut off or something could not be
	// read; Errors says what.
	ResultPartial Result = "partial"
)

// Privilege is the privilege the script ran with.
type Privilege string

// Privileges.
const (
	PrivilegeRoot Privilege = "root"
	PrivilegeUser Privilege = "user"
)

// Script identifies the script that produced the stream.
type Script struct {
	Wire    int    `json:"wire"`
	Version string `json:"version"`
}

// Facts describe the target itself. A fact missing from a partial pass is
// left at its zero value and omitted from JSON.
type Facts struct {
	MachineAppID  string  `json:"machineAppId,omitempty"`
	HostKeySHA256 string  `json:"hostKeySha256"`
	Hostname      string  `json:"hostname,omitempty"`
	OS            *OS     `json:"os,omitempty"`
	Family        Family  `json:"family"`
	Arch          string  `json:"arch,omitempty"`
	Kernel        *Kernel `json:"kernel,omitempty"`
	BootAppID     string  `json:"bootAppId,omitempty"`
	UptimeSeconds *int64  `json:"uptimeSeconds,omitempty"`
}

// OS holds the operating system's identification from os-release.
type OS struct {
	ID         string   `json:"id"`
	IDLike     []string `json:"idLike"`
	VersionID  string   `json:"versionId,omitempty"`
	PrettyName string   `json:"prettyName"`
}

// Kernel describes the running kernel.
type Kernel struct {
	Running string `json:"running"`
}

// Object is one resource read on the target.
type Object struct {
	Kind   string         `json:"kind"`
	ID     string         `json:"id"`
	Status map[string]any `json:"status"`
}

// Error is something the pass could not read. Kind is an object kind,
// "fact" for a fact, or "wire" for a problem with the stream itself.
type Error struct {
	Kind    string `json:"kind"`
	Scope   string `json:"scope"`
	Message string `json:"message"`
}

// Family is a group of distributions that share package and service
// tools.
type Family string

// Families.
const (
	FamilyDebian  Family = "debian"
	FamilyRHEL    Family = "rhel"
	FamilyUnknown Family = "unknown"
)

// FamilyOf derives the family from os-release's ID and ID_LIKE: debian
// when either names debian (Ubuntu says ID_LIKE=debian), rhel when either
// names rhel or fedora (Rocky, AlmaLinux, CentOS Stream), else unknown.
// ID is checked before ID_LIKE, and ID_LIKE in its order, closest first.
func FamilyOf(id string, idLike []string) Family {
	for _, name := range append([]string{id}, idLike...) {
		switch strings.ToLower(name) {
		case "debian":
			return FamilyDebian
		case "rhel", "fedora":
			return FamilyRHEL
		}
	}
	return FamilyUnknown
}
