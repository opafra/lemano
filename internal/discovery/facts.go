// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

// Fact names, as the identity script sends them and as paths into Facts.
const (
	FactMachineAppID  = "machineAppId"
	FactHostKeySHA256 = "hostKeySha256"
	FactHostname      = "hostname"
	FactOSID          = "os.id"
	FactOSVersionID   = "os.versionId"
	FactOSIDLike      = "os.idLike"
	FactOSPrettyName  = "os.prettyName"
	FactFamily        = "family"
	FactArch          = "arch"
	FactKernelRunning = "kernel.running"
	FactBootAppID     = "bootAppId"
	FactUptimeSeconds = "uptimeSeconds"
)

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
		FactFamily, FactArch, FactKernelRunning,
	}
}

// VolatileFacts returns the facts that change without the target
// changing: the uptime grows by itself and the boot ID changes at every
// reboot. They are kept with each pass, never a reason for a generation;
// a changed boot ID tells the engine the host rebooted.
func VolatileFacts() []string {
	return []string{FactBootAppID, FactUptimeSeconds}
}

// IsVolatile reports whether the named fact is volatile.
func IsVolatile(name string) bool {
	return name == FactBootAppID || name == FactUptimeSeconds
}

// Counted returns a copy of f without its volatile facts, the part to
// compare between passes to decide whether something changed.
func (f Facts) Counted() Facts {
	c := f
	c.BootAppID = ""
	c.UptimeSeconds = nil
	if f.OS != nil {
		o := *f.OS
		o.IDLike = append([]string{}, f.OS.IDLike...)
		c.OS = &o
	}
	if f.Kernel != nil {
		k := *f.Kernel
		c.Kernel = &k
	}
	return c
}
