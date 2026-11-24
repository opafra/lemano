// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package v1alpha1

import (
	"encoding/json"
	"fmt"
	"time"
)

// HistoryRequest asks for a target's generations, and with Passes for its
// passes and blind windows too.
type HistoryRequest struct {
	Name   string `json:"name"`
	Passes bool   `json:"passes,omitempty"`
}

// History is a target's recorded history.
type History struct {
	Target string `json:"target"`
	// Generations are oldest first.
	Generations []GenerationSummary `json:"generations"`
	// Passes are oldest first; set only when asked for.
	Passes []Pass `json:"passes,omitempty"`
	// Interval is the target's declared interval, which blind windows
	// are measured against; set only when passes were asked for.
	Interval string `json:"interval,omitempty"`
	// BlindWindows are the periods in which the target was not seen; set
	// only when passes were asked for.
	BlindWindows []BlindWindow `json:"blindWindows,omitempty"`
	// LastFullPackageCheck is when the package manager's full check last
	// ran whole on the target; set only when passes were asked for, and
	// nil when it never did.
	LastFullPackageCheck *time.Time `json:"lastFullPackageCheck,omitempty"`
	// Runs lists every pass taken right after a run of another tool,
	// oldest first, whether it wrote a generation or not: an entry with
	// no generation and result unchanged is a run that changed nothing.
	// It has no seq, since no generation was written.
	Runs []RunPass `json:"runs,omitempty"`
}

// GenerationSummary is one line of a history.
type GenerationSummary struct {
	Seq int64 `json:"seq"`
	// TargetUID is the life of the target the generation belongs to; it
	// differs from the previous generation's after a confirmed new
	// machine identity.
	TargetUID string    `json:"targetUid"`
	Hash      string    `json:"hash"`
	CreatedAt time.Time `json:"createdAt"`
	// Trigger is what wrote the generation, for example discover.
	Trigger string `json:"trigger"`
	// Status is complete, partial or failed.
	Status string `json:"status"`
	// PassID is the pass behind the observed side.
	PassID string `json:"passId,omitempty"`
	// Changed lists the facts that differ from the previous generation;
	// empty for generation 0.
	Changed []string `json:"changed"`
	// Summary says the same in a few words.
	Summary string `json:"summary"`
	// Attribution counts the generation's attributed changes by
	// confidence; nil when it records none.
	Attribution *AttributionCounts `json:"attribution,omitempty"`
	// Source is the generation a revert or a trial went back to.
	Source *int64 `json:"source,omitempty"`
	// Changes counts the changes a revert or a trial attempted, by
	// result; nil for other generations.
	Changes *ChangeCounts `json:"changes,omitempty"`
	// Trial is the trial a generation of trigger trial records: its ID
	// and outcome.
	Trial *TrialRef `json:"trial,omitempty"`
	// Approval says how a revert was approved, or a trial kept: one of
	// the Approval values.
	Approval string `json:"approval,omitempty"`
	// Run is the outside run a generation of trigger run records.
	Run *RunRef `json:"run,omitempty"`
}

// ChangeCounts counts changes by result.
type ChangeCounts struct {
	Applied int `json:"applied"`
	Skipped int `json:"skipped"`
	Failed  int `json:"failed"`
	Unknown int `json:"unknown"`
}

// TrialRef names a trial and its outcome.
type TrialRef struct {
	ID        string    `json:"id"`
	Outcome   string    `json:"outcome"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// BlindWindow is a period in which the target was not seen: from the end
// of the last pass that reached it to the start of the next one, when no
// pass succeeded for more than two of the target's intervals. To is nil
// while the target has not been reached again. UnreachablePasses counts
// the passes in the window that found the target unreachable; it is zero
// when no pass ran at all.
type BlindWindow struct {
	From              time.Time  `json:"from"`
	To                *time.Time `json:"to,omitempty"`
	UnreachablePasses int        `json:"unreachablePasses"`
}

// DiffRequest compares two generations of one target, or, with Baseline,
// the target's baseline with one of its generations.
type DiffRequest struct {
	Name string `json:"name"`
	// From is ignored with Baseline: the baseline is the generation
	// compared from.
	From int64 `json:"from"`
	// To is the generation compared to; with Baseline, a negative To
	// means the latest generation.
	To       int64 `json:"to"`
	Baseline bool  `json:"baseline,omitempty"`
	// Content says whether the diff carries the content of changed files:
	// ContentNone (the zero value), ContentSafe or ContentAll.
	Content ContentMode `json:"content,omitempty"`
}

// ContentMode says which changes of file content a diff spells out, line
// by line. The content is read from the store and decrypted in memory for
// the request; it is never written down.
type ContentMode string

// The content modes.
const (
	// ContentNone gives no content: a changed file shows only the fields
	// of its record.
	ContentNone ContentMode = ""
	// ContentSafe gives the content of a text file that anyone on the host
	// can read, in both generations, that the target does not exclude and
	// that is not a file of secrets (a crontab, a sudoers file, the table
	// of mounts, a list of authorized keys).
	ContentSafe ContentMode = "safe"
	// ContentAll gives that content, and the content of files that only
	// some users can read, or that hold what other kinds keep sealed,
	// which can hold secrets. Files the target excludes, binary files and
	// content that was not stored are never given.
	ContentAll ContentMode = "all"
)

// Valid reports whether m is one of the content modes.
func (m ContentMode) Valid() bool {
	return m == ContentNone || m == ContentSafe || m == ContentAll
}

// Diff is what changed between two generations.
type Diff struct {
	Target string `json:"target"`
	From   int64  `json:"from"`
	To     int64  `json:"to"`
	// FromTargetUID and ToTargetUID are the two generations' targetUid;
	// they differ when the generations belong to different lives of the
	// target (a reinstall or a replacement in between).
	FromTargetUID string `json:"fromTargetUid"`
	ToTargetUID   string `json:"toTargetUid"`
	// Facts lists each fact that differs, by its dotted name.
	Facts []FactChange `json:"facts"`
	// Objects compares the two generations' object maps. The objects of a
	// kind listed in Kinds are left out: the generation that did not read
	// the kind holds none of them, so they would show as removed or added
	// without any change on the host.
	Objects ObjectDiff `json:"objects"`
	// Kinds lists each kind that was skipped (it needs root) or not
	// supported on the host in one generation and read in the other, in
	// the order of the kind names.
	Kinds []KindChange `json:"kinds,omitempty"`
	// Baseline is set when From is the target's baseline. States then
	// gives the state of every object compared, by its identity:
	// ObjectInSync, ObjectChanged, ObjectAdded or ObjectMissing. The
	// objects of a kind listed in Kinds have no state.
	Baseline *BaselineRef      `json:"baseline,omitempty"`
	States   map[string]string `json:"states,omitempty"`
	// NotRead lists the files or directories generation To could not
	// read for lack of privilege: the objects read from each before are
	// kept there unchanged, so they show as unchanged, not as removed.
	NotRead []SourceNotRead `json:"notRead,omitempty"`
	// Attribution lists what the generations after From, up to To,
	// recorded about the changes they found, in their order; empty when To
	// is not after From.
	Attribution []Attribution `json:"attribution,omitempty"`
}

// KindChange is a kind whose coverage state differs between two
// generations, one of them being skipped or unsupported. From and To are
// KindStateRead, KindStateSkipped or KindStateUnsupported.
type KindChange struct {
	Kind string `json:"kind"`
	From string `json:"from"`
	To   string `json:"to"`
}

// FactChange is one fact that differs. Old is absent for a fact that
// appeared, New for one that disappeared; both are JSON values.
type FactChange struct {
	Name string          `json:"name"`
	Old  json.RawMessage `json:"old,omitempty"`
	New  json.RawMessage `json:"new,omitempty"`
	// Sensitive marks a fact that Lemano keeps sealed (a setting of
	// ssh.effective that holds a command line): neither value is shown,
	// not even the keyed hash stored in its place. Op then says what
	// happened, which the missing values no longer do: FieldAdd,
	// FieldRemove or FieldReplace. Both are left out for other facts.
	Sensitive bool   `json:"sensitive,omitempty"`
	Op        string `json:"op,omitempty"`
}

// ObjectDiff lists object identities ("Kind/identity") that were added,
// removed or changed, each sorted, and what changed in each changed one.
type ObjectDiff struct {
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
	// Changed lists the objects whose content differs. An object whose
	// record differs only in the version of the kind that read it is not
	// listed: it is counted in KindUpdated.
	Changed []string `json:"changed"`
	// KindUpdated lists, for each kind that was read with another version
	// in one of the two generations, how many objects differ in that
	// version alone. Nothing changed on the host for them. Left out when
	// there are none.
	KindUpdated []KindUpdate `json:"kindUpdated,omitempty"`
	// FirstPackageCheck lists the package files that the target's first
	// full package check, between the two generations, found as they
	// still are, by path: those that differ from their package, and
	// those that are gone. They are the starting point, not changes, and
	// their File objects are not in Added or Changed. Nil when there are
	// none.
	FirstPackageCheck *FirstPackageCheck `json:"firstPackageCheck,omitempty"`
	// Fields lists, for each changed object, the fields of its record
	// that differ, in the order of their paths. Set by diff; a pass's
	// result leaves it out.
	Fields map[string][]FieldChange `json:"fields,omitempty"`
	// Content gives, for each changed file whose content changed, the
	// difference of the content or the reason it is not shown. Set only
	// when the request asked for content.
	Content map[string]ContentChange `json:"content,omitempty"`
}

// ContentChange is the change of one file's content between two
// generations. Either Reason says why the content is not shown, or Unified
// holds the lines that changed.
type ContentChange struct {
	// Reason is one of the ContentNotShown values, set when the content
	// is not shown.
	Reason string `json:"reason,omitempty"`
	// SecretRule names the rule by which the content looks like it holds
	// secrets, set with the reason ContentNotShownSecret. It names a kind
	// of secret and quotes nothing of the file.
	SecretRule string `json:"secretRule,omitempty"`
	// Unified holds the changed lines as unified hunks ("@@ -1,3 +1,4
	// @@", then lines starting with a space, "-" or "+"). A long diff is
	// cut: OmittedLines counts the lines left out. It is the content of
	// the file, in clear, and holds whatever the file holds.
	Unified string `json:"unified,omitempty"`
	// Added and Removed count the lines that differ, in the whole diff.
	Added   int `json:"added,omitempty"`
	Removed int `json:"removed,omitempty"`
	// OmittedLines counts the lines of the diff left out of Unified
	// because it is too long.
	OmittedLines int `json:"omittedLines,omitempty"`
}

// The reasons a changed file's content is not shown.
const (
	// ContentNotShownRestricted: the file is not readable by every user in
	// one of the generations, so it may hold secrets.
	ContentNotShownRestricted = "restricted"
	// ContentNotShownSensitive: the file is one whose content holds what
	// Lemano keeps sealed elsewhere (the commands of a crontab, a sudoers
	// file or sshd's configuration, mount options, authorized keys),
	// whoever can read it.
	ContentNotShownSensitive = "sensitive"
	// ContentNotShownSecret: the file's name or content looks like it
	// holds secrets (a key, a password, a token), whoever can read it.
	// SecretRule names the rule.
	ContentNotShownSecret = "secret"
	// ContentNotShownExcluded: the target keeps the file's content out of
	// the store (contentExcludePaths).
	ContentNotShownExcluded = "excluded"
	// ContentNotShownBinary: the content is not text.
	ContentNotShownBinary = "binary"
	// ContentNotShownNotStored: the content of one of the generations is
	// not in the store, because the file was larger than the content limit
	// or could not be read.
	ContentNotShownNotStored = "notStored"
	// ContentNotShownCredentials: the file holds credentials by its name
	// or its content, and Lemano never keeps them: it is moved or
	// replaced by hand.
	ContentNotShownCredentials = "credentials"
)

// ContentReasonText says in words why a content is not shown, as the
// commands print it after "not shown:".
func ContentReasonText(reason string) string {
	switch reason {
	case ContentNotShownRestricted:
		return "the file may hold secrets, it is not world-readable"
	case ContentNotShownSensitive:
		return "the file may hold secrets, it holds commands, keys or mount options that Lemano keeps sealed"
	case ContentNotShownSecret:
		return "it looks like it holds secrets"
	case ContentNotShownExcluded:
		return "excluded by the target"
	case ContentNotShownBinary:
		return "binary content"
	case ContentNotShownNotStored:
		return "content not stored (oversize or not read)"
	case ContentNotShownCredentials:
		return "it holds credentials, which Lemano never reads or keeps: move or replace it by hand"
	case ContentNotShownTooLarge:
		return "larger than the limit for content in a declaration"
	}
	return reason
}

// ContentNotShownText says in words why a content is not shown, with the
// rule that found a secret when there is one.
func ContentNotShownText(reason, secretRule string) string {
	t := ContentReasonText(reason)
	if reason == ContentNotShownSecret && secretRule != "" {
		t += ": " + secretRule
	}
	return t
}

// ContentHidden reports whether the reason a content is not given is one
// of the rules that keep secrets out of outputs: the file is not
// world-readable, holds what Lemano seals elsewhere, or looks like it
// holds secrets.
func ContentHidden(reason string) bool {
	return reason == ContentNotShownRestricted || reason == ContentNotShownSensitive || reason == ContentNotShownSecret
}

// KindUpdate says that a kind's version changed between two generations
// and Objects of its objects differ in nothing else: their records were
// written again by the new version, and their content is the same. An
// object whose content changed too is a change like any other.
type KindUpdate struct {
	Kind    string `json:"kind"`
	From    string `json:"from"`
	To      string `json:"to"`
	Objects int    `json:"objects"`
}

// KindUpdateText says a kind update in words: "Package: kind updated
// 1.0.0 -> 1.1.0, 181 objects, no content change".
func KindUpdateText(u KindUpdate) string {
	noun := "objects"
	if u.Objects == 1 {
		noun = "object"
	}
	return fmt.Sprintf("%s: kind updated %s -> %s, %d %s, no content change", u.Kind, u.From, u.To, u.Objects, noun)
}

// FieldChange is one field of an object record that differs between two
// records of the object. Nested fields are compared one by one, and an
// array element by its index.
type FieldChange struct {
	// Path is the field's place in the record, as a JSON Pointer (RFC
	// 6901): "/status/port", "/status/rules/0/users/1".
	Path string `json:"path"`
	// Op is FieldAdd, FieldRemove or FieldReplace.
	Op string `json:"op"`
	// From is the value before, absent for an added field; To is the
	// value after, absent for a removed one. Both are JSON values, and
	// both are absent for a sensitive field.
	From json.RawMessage `json:"from,omitempty"`
	To   json.RawMessage `json:"to,omitempty"`
	// Sensitive marks a field the kind declares sensitive: its value is
	// never shown, not even the keyed hash stored in its place.
	Sensitive bool `json:"sensitive,omitempty"`
}

// The operations of a [FieldChange], named as in JSON Patch (RFC 6902).
const (
	FieldAdd     = "add"
	FieldRemove  = "remove"
	FieldReplace = "replace"
)

// VerifyRequest asks for a target's hash chain to be checked.
type VerifyRequest struct {
	Name string `json:"name"`
}

// VerifyResult is the outcome of checking one chain.
type VerifyResult struct {
	Target string `json:"target"`
	// OK is true when the whole chain verified.
	OK bool `json:"ok"`
	// Generations, Objects and Blobs count what was checked before the
	// first break, or in all.
	Generations int `json:"generations"`
	Objects     int `json:"objects"`
	Blobs       int `json:"blobs"`
	// Break is the first break, when there is one.
	Break *ChainBreak `json:"break,omitempty"`
}

// ChainBreak is where a chain first fails to verify.
type ChainBreak struct {
	Seq int64 `json:"seq"`
	// Kind is missing-parent, malformed, hash-mismatch, missing-object or
	// missing-blob.
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
}
