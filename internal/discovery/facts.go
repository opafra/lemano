// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"maps"
	"slices"
)

// Fact names, as the facts step sends them and as paths into Facts.
const (
	FactMachineAppID       = "machineAppId"
	FactHostKeySHA256      = "hostKeySha256"
	FactHostname           = "hostname"
	FactOSID               = "os.id"
	FactOSVersionID        = "os.versionId"
	FactOSIDLike           = "os.idLike"
	FactOSPrettyName       = "os.prettyName"
	FactFamily             = "family"
	FactArch               = "arch"
	FactKernelRunning      = "kernel.running"
	FactKernelInstalled    = "kernel.installed"
	FactBootAppID          = "bootAppId"
	FactUptimeSeconds      = "uptimeSeconds"
	FactRebootRequired     = "rebootRequired"
	FactUpdatesPending     = "updates.pending"
	FactUpdatesSecurity    = "updates.security"
	FactVirtualization     = "virtualization"
	FactCPUs               = "cpus"
	FactMemoryBytes        = "memoryBytes"
	FactSSHPermitRootLogin = "ssh.permitRootLogin"
	FactSSHEffective       = "ssh.effective"
)

// unknownValue is what the facts step sends for a fact it could not
// determine without it being an error (no package cache, no
// needs-restarting tool).
const unknownValue = "unknown"

// ReasonNeedsDnf is the reason recorded for data that cannot be read on
// this family at all, as opposed to data that could not be read this time:
// only dnf could read it, and dnf writes on the host even when it only
// reads. The facts step sends it in place of the pending update counts of
// the RHEL family, and the Package kind records it the same way.
const ReasonNeedsDnf = "NeedsDnf"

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
		FactOSID, FactOSVersionID, FactOSIDLike, FactOSPrettyName,
		FactFamily, FactArch, FactKernelRunning, FactKernelInstalled,
		FactVirtualization, FactCPUs, FactMemoryBytes, FactSSHPermitRootLogin,
	}
}

// VolatileFacts returns the facts that change without the target's
// configuration changing: the uptime grows by itself, the boot ID changes
// at every reboot, and pending updates and a pending reboot follow the
// package archives. They are reported with each pass, never a reason for
// a generation; a changed boot ID tells the engine the host rebooted.
func VolatileFacts() []string {
	return []string{FactBootAppID, FactUptimeSeconds, FactRebootRequired, FactUpdatesPending, FactUpdatesSecurity}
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
	c.RebootRequired = nil
	c.Updates = nil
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
		BootAppID: f.BootAppID, UptimeSeconds: f.UptimeSeconds,
		RebootRequired: f.RebootRequired, Updates: f.Updates,
	}
}
