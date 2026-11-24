// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package v1alpha1

import "time"

// DefaultParallel is how many targets discover reads at once unless told
// otherwise: enough to cover a fleet quickly without loading the network
// or the operator's machine.
const DefaultParallel = 5

// DiscoverRequest runs a discovery pass on targets.
//
// With Names, those targets are read; with Selector, the targets whose
// labels match; with neither, every target loaded from Filename. Names and
// Selector cannot be combined.
type DiscoverRequest struct {
	// Filename is a target file or a directory of them, read recursively.
	// Empty means the current directory.
	Filename string `json:"filename,omitempty"`
	// Names are the targets to read.
	Names []string `json:"names,omitempty"`
	// Selector selects targets by label ("key=value,key2=value2").
	Selector string `json:"selector,omitempty"`
	// AcceptNewHostKey pins the host key of a target that has none pinned
	// instead of refusing it. A changed host key is refused either way.
	AcceptNewHostKey bool `json:"acceptNewHostKey,omitempty"`
	// Parallel is how many targets are read at once; 0 means
	// DefaultParallel.
	Parallel int `json:"parallel,omitempty"`
	// Run, if set, says that the passes are taken around a run of
	// another tool: just before it, or just after it with hints of what
	// it changed. A pass after the run writes its generation with
	// trigger run, and the changes it finds since the run's pass before
	// are attributed to the run.
	Run *OutsideRun `json:"run,omitempty"`
	// FullPackageCheck runs the package manager's full check of the
	// package files in this pass, whether or not it is due. It is
	// ignored with Run: a pass around another tool's run only ever
	// compares the package files' metadata.
	FullPackageCheck bool `json:"fullPackageCheck,omitempty"`
}

// PackageCheck says how a pass checked the files the packages own.
type PackageCheck struct {
	// Mode is "full" for the package manager's full check, which reads
	// every package file, or "fast" for a comparison of their metadata
	// with the previous pass's, which checks only the files that differ.
	Mode string `json:"mode"`
	// LastFull is when the full check last ran whole on the target; nil
	// when it never did. Until it does, only the package files under the
	// places the File kind reads say whether they differ from their
	// package.
	LastFull *time.Time `json:"lastFull,omitempty"`
}

// DiscoverResponse reports one pass per selected target, in the order the
// targets were loaded or named.
type DiscoverResponse struct {
	// Run identifies this discovery run ("run-<uuid>").
	Run     string           `json:"run"`
	Results []DiscoverResult `json:"results"`
}

// DiscoverResult is the outcome of the pass on one target.
type DiscoverResult struct {
	Target string `json:"target"`
	// PassID is empty when no pass was attempted, for example when the
	// target was locked.
	PassID string `json:"passId,omitempty"`
	// Result is empty when no pass was attempted.
	Result PassResult `json:"result,omitempty"`
	// Generation is the generation the pass wrote, if any.
	Generation *int64 `json:"generation,omitempty"`
	// Rebooted is set when the host rebooted since its previous pass.
	Rebooted bool `json:"rebooted,omitempty"`
	// Privilege is what the script ran as: root or user.
	Privilege string `json:"privilege,omitempty"`
	// PackageCheck says how the pass checked the package files; nil when
	// it checked none (no package manager, or the pass stopped before).
	PackageCheck *PackageCheck `json:"packageCheck,omitempty"`
	// Changed lists the facts that changed since the latest generation.
	Changed []string `json:"changed,omitempty"`
	// Objects lists the objects added, removed and changed since the
	// latest generation; nil for a first discovery or a pass that wrote
	// nothing.
	Objects *ObjectDiff `json:"objects,omitempty"`
	// Attribution counts how the changes of the generation a pass after a
	// run of another tool wrote were attributed: Run those attributed to
	// the run, Named those of them a hint of the run named. Nil for any
	// other pass.
	Attribution *AttributionCounts `json:"attribution,omitempty"`
	// RunNotAttributedKinds lists the kinds whose changes were not
	// attributed to the run because the pass before the run did not read
	// them whole. Left out when there are none.
	RunNotAttributedKinds []string `json:"runNotAttributedKinds,omitempty"`
	// Kinds lists the kinds whose coverage state changed since the latest
	// generation between read and skipped or unsupported; the objects of
	// these kinds are not in Objects.
	Kinds []KindChange `json:"kinds,omitempty"`
	// Coverage says which kinds the pass read, which failed, which were
	// skipped because they need root and which are not supported on the
	// host.
	Coverage *Coverage `json:"coverage,omitempty"`
	// Content counts the file content fetched by the pass: only content
	// the store does not hold yet is fetched.
	Content *ContentStats `json:"content,omitempty"`
	// UsersNotRead names, on a target's first generation, the ordinary
	// users with a home whose own files the target adds none of: the
	// files in their homes are not read.
	UsersNotRead []string `json:"usersNotRead,omitempty"`
	// TimeLimit is set when the pass ran out of its time limit and kept
	// what it had read: it counts what was read and what was not.
	TimeLimit *PassTimeLimit `json:"timeLimit,omitempty"`
	// Volatile holds what the pass saw that is never stored: the volatile
	// facts and the volatile fields of objects.
	Volatile *Volatile `json:"volatile,omitempty"`
	// HostKey is the host key the target presented.
	HostKey *HostKey `json:"hostKey,omitempty"`
	// Connection is how the target was reached.
	Connection *Connection `json:"connection,omitempty"`
	// Errors lists what the pass could not read, expected privilege gaps
	// included.
	Errors []PassError `json:"errors,omitempty"`
	// Error is why the pass failed or was not attempted.
	Error *Error `json:"error,omitempty"`
}

// ContentStats counts the file content a pass fetched.
type ContentStats struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

// ReasonPassTimeLimit is the reason of what a pass did not read because
// its time limit ran out.
const ReasonPassTimeLimit = "passTimeLimit"

// PassTimeLimit describes a pass the time limit stopped before it read
// everything. The kinds and files not read keep their reason
// (passTimeLimit) in the pass's errors.
type PassTimeLimit struct {
	// Limit is the pass's time limit, and Setting where the target file
	// sets it.
	Limit   string `json:"limit"`
	Setting string `json:"setting"`
	// KindsNotRead are the kinds whose read did not finish; KindsRead
	// counts the others.
	KindsNotRead []string `json:"kindsNotRead,omitempty"`
	KindsRead    int      `json:"kindsRead"`
	// FilesRead counts the files whose content the pass fetched, and
	// FilesNotRead those it had still to fetch.
	FilesRead    int `json:"filesRead"`
	FilesNotRead int `json:"filesNotRead"`
	// CPUs is the host's processor count, CPULimit the fewer a cgroup's
	// CPU quota allows (nil when none does) and LoadAverage the load
	// average over 1, 5 and 15 minutes, when the facts gave them.
	CPUs        *int64    `json:"cpus,omitempty"`
	CPULimit    *int64    `json:"cpuLimit,omitempty"`
	LoadAverage []float64 `json:"loadAverage,omitempty"`
}

// Volatile holds the values a pass shows but never stores.
type Volatile struct {
	// Facts holds the volatile facts: bootAppId, uptimeSeconds, loadAverage, cpuLimit,
	// rebootRequired, updates.
	Facts map[string]any `json:"facts,omitempty"`
	// Objects maps an object's identity ("Kind/identity") to its volatile
	// fields.
	Objects map[string]map[string]any `json:"objects,omitempty"`
}

// HostKey describes a host key.
type HostKey struct {
	// Type is the key's algorithm, for example ssh-ed25519.
	Type string `json:"type"`
	// Fingerprint is "SHA256:" and the unpadded base64 of its SHA-256.
	Fingerprint string `json:"fingerprint"`
	// NewlyPinned reports that the key was pinned by this command.
	NewlyPinned bool `json:"newlyPinned,omitempty"`
}

// PassResult is the outcome of a discovery pass.
type PassResult string

// Pass results.
const (
	// PassChanged: something counted changed; a generation was written,
	// unless the target's identity changed.
	PassChanged PassResult = "changed"
	// PassUnchanged: nothing counted changed; no generation was written.
	PassUnchanged PassResult = "unchanged"
	// PassUnreachable: no session could be opened.
	PassUnreachable PassResult = "unreachable"
	// PassPartial: the pass ran but did not read everything it was meant
	// to read. A changed or unchanged pass on a target whose privilege is
	// user may still list expected privilege gaps; on a target whose
	// privilege is root, any permission gap (sudo refused, say) makes the
	// pass partial.
	PassPartial PassResult = "partial"
)

// Pass is one discovery pass as the history records it.
type Pass struct {
	ID        string    `json:"id"`
	Run       string    `json:"run,omitempty"`
	StartedAt time.Time `json:"startedAt"`
	// DurationMs is how long the pass took, in milliseconds.
	DurationMs int64      `json:"durationMs"`
	Result     PassResult `json:"result"`
	Rebooted   bool       `json:"rebooted"`
	// Privilege is root or user; empty when the script never ran.
	Privilege  string `json:"privilege,omitempty"`
	Generation *int64 `json:"generation,omitempty"`
	// PackageCheck is the check of the package files the pass ran: full,
	// fast, or off when the files could not be listed; empty when it ran
	// none (no package manager, or the pass stopped before).
	PackageCheck string `json:"packageCheck,omitempty"`
	// StepMs is how long each step of the inventory took, in
	// milliseconds, by kind ("fact" for the facts); empty when the steps
	// ran in one script, untimed one by one. The times vary from pass to
	// pass and are never compared.
	StepMs map[string]int64 `json:"stepMs,omitempty"`
	// KindsFailed lists the kinds the pass could not read, in reading
	// order.
	KindsFailed []string    `json:"kindsFailed,omitempty"`
	Errors      []PassError `json:"errors"`
}

// PassError is one thing a pass could not read or do. Kind is an object
// kind, "fact", "wire" or "connector"; messages never hold secrets.
type PassError struct {
	Kind    string `json:"kind"`
	Scope   string `json:"scope"`
	Message string `json:"message"`
	// Expected marks a privilege gap on a target whose privilege is user:
	// skipped because it needs root. Expected errors never make a pass
	// partial.
	Expected bool `json:"expected,omitempty"`
	// Reason names why it was not read: unsafeFolder, permissionDenied,
	// vanished, hostKernel, notRegular, invalidPath, unreadable,
	// contentChanged, passTimeLimit, stepFailed, stream, connection or
	// other.
	Reason string `json:"reason,omitempty"`
	// Accepted marks a gap that does not make the pass partial: a file
	// that vanished between listing and reading, a kernel parameter of
	// the host, or one the target file accepts
	// (spec.discovery.acceptNotRead). It is still listed.
	Accepted bool `json:"accepted,omitempty"`
}
