// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package v1alpha1

import "time"

// BaselineRequest makes a generation the baseline of a target: the
// reference its later generations are compared with.
type BaselineRequest struct {
	Name string `json:"name"`
	// Seq is the generation to accept; nil for the latest.
	Seq *int64 `json:"seq,omitempty"`
	// Show only shows the baseline, changing nothing.
	Show bool `json:"show,omitempty"`
	// Only and Skip take chosen objects of the generation into the
	// baseline instead of moving it: Only the objects it names, Skip all
	// the objects that differ except those it names. Each name is an
	// object ("Kind/identity") or an identity alone. They cannot be
	// combined, and the baseline must already exist.
	Only []string `json:"only,omitempty"`
	Skip []string `json:"skip,omitempty"`
}

// BaselineResponse is a target's baseline after the request.
type BaselineResponse struct {
	Target string `json:"target"`
	// Set is true when the request changed the baseline: a new baseline,
	// the acceptance of objects, or the end of earlier acceptances; false
	// when the generation already was the baseline or the request only
	// showed it.
	Set bool `json:"set"`
	// AcceptedNow lists the objects the request took into the baseline.
	AcceptedNow []string `json:"acceptedNow,omitempty"`
	// Baseline is nil when the target has none (only when showing).
	Baseline *BaselineStatus `json:"baseline,omitempty"`
}

// BaselineRef names a target's baseline: a pointer to one of its
// generations, never a copy.
type BaselineRef struct {
	// Seq, TargetUID and Hash name the generation.
	Seq       int64  `json:"seq"`
	TargetUID string `json:"targetUid"`
	Hash      string `json:"hash"`
	// SetAt is when the baseline was set; SetBy who set it, when known.
	SetAt time.Time `json:"setAt"`
	SetBy string    `json:"setBy,omitempty"`
	// Accepted lists the objects whose accepted state comes from another
	// generation than Seq, sorted by identity. Left out when there are
	// none.
	Accepted []AcceptedObject `json:"accepted,omitempty"`
}

// AcceptedObject is an object taken into a baseline from a generation
// other than the baseline's own.
type AcceptedObject struct {
	// ID is the object, "Kind/identity".
	ID string `json:"id"`
	// Generation is where its accepted state comes from.
	Generation int64 `json:"generation"`
	// Absent is set when the object is not in that generation: the
	// accepted state is that it is gone.
	Absent bool `json:"absent,omitempty"`
}

// BaselineStatus is a baseline and how the target's latest generation
// compares with it: the number of objects in each state.
type BaselineStatus struct {
	BaselineRef
	// Generation is the generation compared: the latest.
	Generation int64 `json:"generation"`
	InSync     int   `json:"inSync"`
	Changed    int   `json:"changed"`
	Added      int   `json:"added"`
	Missing    int   `json:"missing"`
}

// The states of an object compared with a target's baseline, by its
// identity ("Kind/identity").
const (
	// ObjectInSync: the object is in the baseline with the same record.
	ObjectInSync = "inSync"
	// ObjectChanged: the object is in the baseline with another record.
	ObjectChanged = "changed"
	// ObjectAdded: the object is not in the baseline.
	ObjectAdded = "added"
	// ObjectMissing: the object is in the baseline and no longer seen.
	ObjectMissing = "missing"
)

// ObjectStateText says an object state in words: "in sync", "changed",
// "added", "missing".
func ObjectStateText(state string) string {
	if state == ObjectInSync {
		return "in sync"
	}
	return state
}
