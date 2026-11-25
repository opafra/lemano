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
	// Objects holds one entry per resource read, in the order the kinds
	// ran; it is always present so readers can rely on it.
	Objects []Object `json:"objects"`
	Errors  []Error  `json:"errors"`
	// Coverage says which kinds were read, which failed, which were
	// skipped because they need root and which are not supported on the
	// host; nil when the script ran no kind.
	Coverage *Coverage `json:"coverage,omitempty"`
	// Data is what steps printed for the next pass, by name
	// (Input.KeepData). It is never part of a generation.
	Data map[string][]byte `json:"-"`
}

// Coverage lists the kinds a pass ran, split into those read, those that
// failed, those skipped because they need root and those not supported on
// the host, each in reading order.
type Coverage struct {
	KindsRead   []string `json:"kindsRead"`
	KindsFailed []string `json:"kindsFailed"`
	// KindsSkipped are the kinds that read nothing because every problem
	// they reported is an expected privilege gap: the target runs without
	// root on purpose (see Input.GapsExpected). Never set otherwise.
	KindsSkipped []string `json:"kindsSkipped,omitempty"`
	// KindsUnsupported are the kinds that said they cannot apply on the
	// host at all (see Unsupported): Package on a host with neither dpkg
	// nor rpm. They read nothing, and are no failure.
	KindsUnsupported []string `json:"kindsUnsupported,omitempty"`
}

// Failed reports whether kind failed in the pass.
func (c *Coverage) Failed(kind string) bool {
	if c == nil {
		return false
	}
	for _, k := range c.KindsFailed {
		if k == kind {
			return true
		}
	}
	return false
}

// Result says whether a pass read everything it tried to read.
type Result string

// Pass results. A pass that never connected is recorded by the engine
// without a document.
const (
	// ResultComplete: the stream was whole and nothing failed. Errors may
	// still list expected privilege gaps, each marked Expected, and
	// accepted gaps, each marked Accepted.
	ResultComplete Result = "complete"
	// ResultPartial: the stream was cut off or something could not be
	// read that should have been; Errors says what.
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
	// LoadAverage is the load average over 1, 5 and 15 minutes.
	// Volatile.
	LoadAverage []float64 `json:"loadAverage,omitempty"`
	// CPULimit is the processors a cgroup's CPU quota allows, rounded up;
	// nil when no quota is lower than the processors the host has.
	// Volatile.
	CPULimit *int64 `json:"cpuLimit,omitempty"`
	// RebootRequired is nil when it cannot be known on the host.
	RebootRequired *bool    `json:"rebootRequired,omitempty"`
	Updates        *Updates `json:"updates,omitempty"`
	Virtualization string   `json:"virtualization,omitempty"`
	CPUs           *int64   `json:"cpus,omitempty"`
	MemoryBytes    *int64   `json:"memoryBytes,omitempty"`
	SSH            *SSH     `json:"ssh,omitempty"`
	// FirstBoot is when the host first booted, as what marks it says;
	// nil when nothing does.
	FirstBoot *FirstBoot `json:"firstBoot,omitempty"`
	// Containers is what a container engine's command line lists as
	// running: volatile (images and members change without the host's
	// configuration changing), shown with the pass, never a reason for a
	// generation. nil when there is no engine or it cannot be asked.
	Containers *Containers `json:"containers,omitempty"`
	// UnfinishedTrials lists the IDs of the trials of a revert whose
	// folder is still on the host with nothing left to finish them: no
	// timer, no confirmation (a reboot during the window). Volatile: it
	// is reported with the pass and turned into a condition of the target.
	UnfinishedTrials []string `json:"unfinishedTrials,omitempty"`
	// FailedUndos lists those of them whose undo began and did not end.
	// Volatile, like UnfinishedTrials.
	FailedUndos []string `json:"failedUndos,omitempty"`
}

// Containers summarises the running containers of a host: no names, IDs,
// states, times, environment or command lines.
type Containers struct {
	Engine  string `json:"engine"`
	Running int    `json:"running"`
	// Images are the distinct images, capped; MoreImages counts the rest.
	Images     []string `json:"images,omitempty"`
	MoreImages int      `json:"moreImages,omitempty"`
	// Groups are the compose projects the containers belong to.
	Groups []string `json:"groups,omitempty"`
	// Cluster is set when the engine is a member of a swarm.
	Cluster  bool `json:"cluster,omitempty"`
	Volumes  int  `json:"volumes"`
	Networks int  `json:"networks"`
}

// FirstBoot is the time of a host's first boot, in seconds since the
// epoch, and what marks it.
type FirstBoot struct {
	Time   int64  `json:"time"`
	Source string `json:"source"`
}

// The sources of the first boot's time.
const (
	// FirstBootMachineID: the modification time of /etc/machine-id: an
	// image ships it empty and systemd writes the ID into it at the first
	// boot, so its birth is the image's build.
	FirstBootMachineID = "machine-id"
	// FirstBootCloudInit: the creation of cloud-init's folder of the
	// instance, or the time of its boot-finished file.
	FirstBootCloudInit = "cloud-init"
	// FirstBootInstaller: the creation of the Debian installer's log
	// folder.
	FirstBootInstaller = "installer"
)

// Updates counts the package updates the host's package cache knows of;
// a count is nil when it cannot be known.
type Updates struct {
	Pending  *int64 `json:"pending,omitempty"`
	Security *int64 `json:"security,omitempty"`
	// Unavailable maps each count that cannot be read on this family at
	// all ("pending", "security") to its fixed reason (ReasonNeedsDnf or
	// ReasonNoDnfCache); nil when they can.
	Unavailable map[string]string `json:"unavailable,omitempty"`
}

// SSH holds facts from sshd's effective configuration.
type SSH struct {
	// PermitRootLogin is sshd's PermitRootLogin setting, as sshd -T
	// prints it.
	PermitRootLogin string `json:"permitRootLogin,omitempty"`
	// Effective holds every setting sshd -T reports, by lower-case
	// keyword, with its values in the order sshd printed them. A setting
	// that holds a command or free text (SensitiveSSHSettings) is kept as
	// the keyed hash of its value, or "none"; a subsystem keeps its name
	// before the keyed hash of its command.
	Effective map[string][]string `json:"effective,omitempty"`
}

// VolatileState holds the volatile facts of a pass: shown with the pass,
// never stored in a generation.
type VolatileState struct {
	BootAppID      string    `json:"bootAppId,omitempty"`
	UptimeSeconds  *int64    `json:"uptimeSeconds,omitempty"`
	LoadAverage    []float64 `json:"loadAverage,omitempty"`
	CPULimit       *int64    `json:"cpuLimit,omitempty"`
	RebootRequired *bool     `json:"rebootRequired,omitempty"`
	Updates        *Updates  `json:"updates,omitempty"`
}

// OS holds the operating system's identification from os-release.
type OS struct {
	ID        string   `json:"id"`
	IDLike    []string `json:"idLike"`
	VersionID string   `json:"versionId,omitempty"`
	// VersionCodename is os-release's VERSION_CODENAME, empty when the
	// distribution sets none.
	VersionCodename string `json:"versionCodename,omitempty"`
	PrettyName      string `json:"prettyName"`
}

// Kernel describes the running kernel and the installed ones.
type Kernel struct {
	Running string `json:"running"`
	// Installed lists the installed kernels in the form uname -r prints,
	// sorted; empty when the package manager knows none (a container).
	Installed []string `json:"installed,omitempty"`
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
	// Expected marks a privilege gap on a target that runs without root
	// on purpose: skipped because it needs root, so it does not make the
	// pass partial.
	Expected bool `json:"expected,omitempty"`
	// Reason names why it was not read (see ReasonOf).
	Reason string `json:"reason,omitempty"`
	// Accepted marks a gap that does not make the pass partial: a race
	// between listing and reading, or one the target file accepts. It is
	// still listed.
	Accepted bool `json:"accepted,omitempty"`
}

// PermissionDenied reports whether an error message reports a privilege
// gap. Kinds and facts say so with the words "permission denied" in the
// message, which is how the engine tells such a gap from any other
// failure.
func PermissionDenied(message string) bool {
	return strings.Contains(strings.ToLower(message), "permission denied")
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
