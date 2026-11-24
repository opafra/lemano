// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package v1alpha1

// ObjectsRequest asks for the objects of one generation of a target, with
// the conditions and notes their kinds declare.
type ObjectsRequest struct {
	Name string `json:"name"`
	// Generation is the generation to show; nil is the latest.
	Generation *int64 `json:"generation,omitempty"`
	// Kind, if not empty, keeps only the objects of that kind.
	Kind string `json:"kind,omitempty"`
	// Flagged keeps only the objects that have a condition or a note.
	Flagged bool `json:"flagged,omitempty"`
	// IncludeStatus adds each object's status to the answer.
	IncludeStatus bool `json:"includeStatus,omitempty"`
}

// ObjectList is the objects of one generation.
type ObjectList struct {
	Target string `json:"target"`
	// Generation is the generation the objects belong to.
	Generation int64        `json:"generation"`
	Items      []ObjectItem `json:"items"`
}

// AllObjectList is the objects of the latest generation of every target
// that has one, each item naming its target.
type AllObjectList struct {
	Items []ObjectItem `json:"items"`
}

// ObjectItem is one object of a generation: what was observed, and what
// its kind's conditions and notes say about it. Conditions and notes are
// computed from the status when they are asked for and never stored, so
// the same generation can be shown again with newer expressions.
type ObjectItem struct {
	// Target and Generation say where the object is, in a list of the
	// objects of several targets (AllObjectList); left out when the list
	// is of one generation of one target.
	Target     string `json:"target,omitempty"`
	Generation *int64 `json:"generation,omitempty"`
	Kind       string `json:"kind"`
	// ID is the object's identity within its kind.
	ID string `json:"id"`
	// Conditions are the object's conditions that hold or could not be
	// judged, in the order the kind declares them.
	Conditions []ObjectCondition `json:"conditions"`
	// Notes are the kind's notes that apply.
	Notes []string `json:"notes,omitempty"`
	// Problems are the notes that could not be computed.
	Problems []string `json:"problems,omitempty"`
	// Status is the object's stored status; set only when asked for.
	// Sensitive fields hold keyed hashes, never their values.
	Status map[string]any `json:"status,omitempty"`
}

// The statuses of an [ObjectCondition].
const (
	// ConditionTrue: the condition holds. A condition that does not hold
	// is not listed.
	ConditionTrue = "True"
	// ConditionUnknown: the condition could not be judged on this status.
	ConditionUnknown = "Unknown"
)

// ObjectCondition is a named state of an object, in the shape of a
// Kubernetes condition without a transition time: it is computed when
// shown, so it has no history of its own.
type ObjectCondition struct {
	// Type is the condition, for example LiveDiffersFromPersisted.
	Type string `json:"type"`
	// Status is ConditionTrue or ConditionUnknown.
	Status string `json:"status"`
	// Reason says why a condition is unknown: EvaluationError or
	// CostLimitExceeded.
	Reason string `json:"reason,omitempty"`
	// Message explains an unknown condition.
	Message string `json:"message,omitempty"`
}

// ObjectConditionCount says how many objects of a kind have a condition,
// in the latest generation of a target.
type ObjectConditionCount struct {
	Kind string `json:"kind"`
	Type string `json:"type"`
	// Status is ConditionTrue or ConditionUnknown.
	Status string `json:"status"`
	Count  int    `json:"count"`
}
