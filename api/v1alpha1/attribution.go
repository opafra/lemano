// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package v1alpha1

import "time"

// Confidence says how well a change is attributed.
type Confidence string

// The confidences of an attribution. The engine never guesses an actor:
// without evidence on the host, a change is unknown.
const (
	// ConfidencePackage: the change belongs to a package operation that
	// the package manager's log records.
	ConfidencePackage Confidence = "package"
	// ConfidenceEvidence: a log of the host (sudo, auditd) records a
	// command or a system call that names the object.
	ConfidenceEvidence Confidence = "evidence"
	// ConfidenceUnknown: seen, not attributed.
	ConfidenceUnknown Confidence = "unknown"
)

// Attribution is what is known about one change a discovery pass found
// and the engine did not make: an object added, changed or removed since
// the previous pass, with the evidence the host recorded for that period.
type Attribution struct {
	// ID is the object ("Kind/identity").
	ID string `json:"id"`
	// DetectedBy is the pass that found the change.
	DetectedBy string `json:"detectedBy"`
	// Confidence is package, evidence or unknown.
	Confidence Confidence `json:"confidence"`
	// Evidence lists what the host recorded about the object in the
	// period, oldest first; empty when the change is unknown.
	Evidence []Evidence `json:"evidence,omitempty"`
	// Run is the outside run a change of confidence run is attributed
	// to.
	Run *RunAttribution `json:"run,omitempty"`
}

// Evidence is one record of a host's log about a change. A command line
// can hold a secret: the record keeps the keyed hash of the whole line,
// which only its key can check against a guess, and Program names the
// program alone. The text of a sudo command line that does not look like
// it holds a secret is also kept, encrypted apart from the record, and
// shown as CommandLine. The keyed hash is never shown.
type Evidence struct {
	// Source is the log the record comes from: apt, dpkg, dnf (dnf's
	// history), dnf-rpm (dnf's rpm log), sudo, sshd or auditd.
	Source string `json:"source"`
	// At is when the host recorded it, by the host's clock.
	At time.Time `json:"at"`
	// User is who did it: the user who ran sudo or dnf, or who logged in;
	// UID the user's number when the log gives it.
	User string `json:"user,omitempty"`
	UID  *int64 `json:"uid,omitempty"`
	// RunAs is the user sudo ran the command as.
	RunAs string `json:"runAs,omitempty"`
	// Action is what a package operation did: install, upgrade, remove
	// and the like, as the log names it.
	Action string `json:"action,omitempty"`
	// Package is the package the record names, with Version its version
	// after the operation when the log gives it.
	Package string `json:"package,omitempty"`
	Version string `json:"version,omitempty"`
	// Program is the program that ran (sudo's command, the executable a
	// system call came from, apt's command).
	Program string `json:"program,omitempty"`
	// Command is the keyed hash (hmac-sha256:...) of the whole command
	// line, as the store keeps it. What the engine shows leaves it out:
	// the line itself is in CommandLine when it may be shown, else the
	// field is named in Sensitive.
	Command string `json:"command,omitempty"`
	// CommandLine is a sudo command line as the host logged it. It is
	// shown unless it looks like it holds a secret (the rule a file's
	// content and a cron command follow) or its text was not kept when
	// the change was found.
	CommandLine string `json:"commandLine,omitempty"`
	// Sensitive names the fields of this record that are sealed and not
	// shown, such as "command": the record had a value there, and the
	// keyed hash that stands for it is never printed.
	Sensitive []string `json:"sensitive,omitempty"`
	// From, Method and Key describe an SSH login: the client's address,
	// the authentication method and the key's fingerprint.
	From   string `json:"from,omitempty"`
	Method string `json:"method,omitempty"`
	Key    string `json:"key,omitempty"`
	// Rule is the key of the audit rule that recorded a system call.
	Rule string `json:"rule,omitempty"`
}

// AttributionCounts counts a generation's attributions by confidence.
type AttributionCounts struct {
	Package  int `json:"package"`
	Evidence int `json:"evidence"`
	Unknown  int `json:"unknown"`
	// Run counts the changes attributed to an outside run, and Named
	// those of them a hint of the run named.
	Run   int `json:"run,omitempty"`
	Named int `json:"named,omitempty"`
}

// packageSourceRank ranks the logs that record package operations: the
// package manager's own history names who asked and how, the low-level
// logs only what changed.
var packageSourceRank = map[string]int{"apt": 2, "dnf": 2, "dpkg": 1, "dnf-rpm": 1}

// Cause returns the record the attribution's cause is read from: for a
// package, the latest record of the best source; for evidence, the latest
// sudo or audit record. ok is false when there is none.
func (a Attribution) Cause() (ev Evidence, ok bool) {
	var pick *Evidence
	switch a.Confidence {
	case ConfidencePackage:
		for i := range a.Evidence {
			e := &a.Evidence[i]
			if r := packageSourceRank[e.Source]; r > 0 && (pick == nil || r >= packageSourceRank[pick.Source]) {
				pick = e
			}
		}
	case ConfidenceEvidence:
		for i := range a.Evidence {
			if e := &a.Evidence[i]; e.Source == "sudo" || e.Source == "auditd" {
				pick = e
			}
		}
	}
	if pick == nil {
		return Evidence{}, false
	}
	return *pick, true
}
