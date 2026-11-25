// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"maps"
	"slices"
	"strings"
)

// Fact names, as the facts step sends them and as paths into Facts.
const (
	FactMachineAppID      = "machineAppId"
	FactHostKeySHA256     = "hostKeySha256"
	FactHostname          = "hostname"
	FactOSID              = "os.id"
	FactOSVersionID       = "os.versionId"
	FactOSIDLike          = "os.idLike"
	FactOSPrettyName      = "os.prettyName"
	FactOSVersionCodename = "os.versionCodename"
	FactFamily            = "family"
	FactArch              = "arch"
	FactKernelRunning     = "kernel.running"
	FactKernelInstalled   = "kernel.installed"
	FactBootAppID         = "bootAppId"
	FactUptimeSeconds     = "uptimeSeconds"
	// FactLoadAverage is sent only when the kernel gives it: the load
	// average over 1, 5 and 15 minutes.
	FactLoadAverage = "loadAverage"
	// FactCPULimit is sent only when a cgroup caps the processors below
	// those the host has: the most whole processors its quota allows.
	FactCPULimit           = "cpuLimit"
	FactRebootRequired     = "rebootRequired"
	FactUpdatesPending     = "updates.pending"
	FactUpdatesSecurity    = "updates.security"
	FactVirtualization     = "virtualization"
	FactCPUs               = "cpus"
	FactMemoryBytes        = "memoryBytes"
	FactSSHPermitRootLogin = "ssh.permitRootLogin"
	FactSSHEffective       = "ssh.effective"
	// FactFirstBoot and FactFirstBootSource are sent only when something
	// on the host marks its first boot.
	FactFirstBoot       = "firstBoot"
	FactFirstBootSource = "firstBootSource"
	// FactContainers is sent only when a container engine answers: engine,
	// running containers, swarm member (0 or 1), volumes, networks, images
	// and compose projects (the last two comma-separated), tab-separated.
	FactContainers = "containers"
	// FactUnfinishedTrials is sent only when there is such a trial.
	FactUnfinishedTrials = "lemano.unfinishedTrials"
	// FactFailedUndos names the unfinished trials whose undo began and did
	// not end; sent only when there is one.
	FactFailedUndos = "lemano.failedUndos"
)

// unknownValue is what the facts step sends for a fact it could not
// determine without it being an error (no package cache, no
// needs-restarting tool).
const unknownValue = "unknown"

// ReasonNeedsDnf is the reason recorded for data that cannot be read on
// this family at all, as opposed to data that could not be read this time:
// only dnf could read it, and dnf writes on the host even when it only
// reads. The facts step sends it in place of the pending update counts of
// the RHEL family when they cannot be read without running dnf as root,
// and the Package kind records it the same way.
const ReasonNeedsDnf = "NeedsDnf"

// ReasonNoDnfCache is the reason of a pending update count on the RHEL
// family when dnf, run from its cache only as an ordinary account, found
// no repository metadata to count from (nothing ever ran a dnf that
// refreshes it, or the cache was cleaned). Lemano never refreshes it: that
// is a download and a write only an administrator decides on.
const ReasonNoDnfCache = "NoDnfCache"

// UnsupportedMessage is the fixed message of the error record by which a
// kind says it cannot apply on the host at all (lemano_emit_unsupported):
// sent with an empty scope, it is not an error of the pass but the kind's
// coverage state.
const UnsupportedMessage = "not supported on this host"

// Unsupported reports whether an error record is a kind's statement that
// it is not supported on the host: the fixed message, for the whole kind
// (an empty scope).
func Unsupported(scope, message string) bool {
	return scope == "" && message == UnsupportedMessage
}

// sensitiveSSHSettings are the keywords of ssh.effective whose values hold
// a command line or free text, which can carry a secret: they are kept as
// keyed hashes, so a change still shows and the value is never stored.
var sensitiveSSHSettings = []string{
	"authorizedkeyscommand", "authorizedprincipalscommand", "forcecommand",
	"setenv", "subsystem", "versionaddendum",
}

// SensitiveSSHSettings returns the keywords of ssh.effective whose values
// are kept as keyed hashes.
func SensitiveSSHSettings() []string { return slices.Clone(sensitiveSSHSettings) }

// sealSSHSetting returns the value of one setting of ssh.effective as it
// is kept: as sent for most settings and for "none" (not set); sealed for
// a sensitive one. A subsystem keeps its name, which is not free text
// ("sftp"), and seals its command.
func sealSSHSetting(key, value string, seal func([]byte) string) string {
	if value == "none" || !slices.Contains(sensitiveSSHSettings, key) {
		return value
	}
	if key == "subsystem" {
		if name, command, ok := strings.Cut(value, " "); ok && name != "" {
			return name + " " + seal([]byte(command))
		}
	}
	return seal([]byte(value))
}

// Names under which the script sends a raw ID when the host cannot derive
// the application-specific one. Distinct names make the raw value fail
// safe: an engine that did not know them would ignore them rather than
// store a raw ID as an identity.
const (
	wireMachineIDRaw = "machineIdRaw"
	wireBootIDRaw    = "bootIdRaw"
)

// CountedFacts returns the facts whose change is a change of the target,
// worth a new generation.
func CountedFacts() []string {
	return []string{
		FactMachineAppID, FactHostKeySHA256, FactHostname,
		FactOSID, FactOSVersionID, FactOSIDLike, FactOSPrettyName, FactOSVersionCodename,
		FactFamily, FactArch, FactKernelRunning, FactKernelInstalled,
		FactVirtualization, FactCPUs, FactMemoryBytes, FactSSHPermitRootLogin,
	}
}

// VolatileFacts returns the facts that change without the target's
// configuration changing: the uptime grows by itself, the boot ID
// changes at every reboot, pending updates and a pending reboot
// follow the package archives, and the first boot is read from file
// times that a rewrite of /etc/machine-id moves. They are reported
// with each pass, never a reason for a generation; a changed boot
// ID tells the engine the host rebooted.
func VolatileFacts() []string {
	return []string{FactBootAppID, FactUptimeSeconds, FactLoadAverage, FactCPULimit, FactRebootRequired, FactUpdatesPending, FactUpdatesSecurity, FactUnfinishedTrials, FactFailedUndos,
		FactFirstBoot, FactFirstBootSource, FactContainers}
}

// IsVolatile reports whether the named fact is volatile.
func IsVolatile(name string) bool {
	return slices.Contains(VolatileFacts(), name)
}

// Counted returns a copy of f without its volatile facts, the part to
// compare between passes to decide whether something changed.
func (f Facts) Counted() Facts {
	c := f
	c.BootAppID = ""
	c.UptimeSeconds = nil
	c.LoadAverage = nil
	c.CPULimit = nil
	c.RebootRequired = nil
	c.Updates = nil
	c.UnfinishedTrials = nil
	c.FailedUndos = nil
	c.FirstBoot = nil
	c.Containers = nil
	if f.OS != nil {
		o := *f.OS
		o.IDLike = append([]string{}, f.OS.IDLike...)
		c.OS = &o
	}
	if f.Kernel != nil {
		k := *f.Kernel
		k.Installed = slices.Clone(f.Kernel.Installed)
		c.Kernel = &k
	}
	if f.SSH != nil {
		s := *f.SSH
		s.Effective = maps.Clone(f.SSH.Effective)
		c.SSH = &s
	}
	return c
}

// Volatile returns only the volatile facts of f.
func (f Facts) Volatile() VolatileState {
	return VolatileState{
		BootAppID: f.BootAppID, UptimeSeconds: f.UptimeSeconds, LoadAverage: f.LoadAverage, CPULimit: f.CPULimit,
		RebootRequired: f.RebootRequired, Updates: f.Updates,
	}
}
