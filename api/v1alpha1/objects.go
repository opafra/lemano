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

// ObjectRequest asks for one object of a generation of a target.
type ObjectRequest struct {
	Name string `json:"name"`
	// Address names the object as a diff prints it: "Kind/identity".
	Address string `json:"address"`
	// Generation is the generation to show; nil is the latest.
	Generation *int64 `json:"generation,omitempty"`
}

// ObjectDetail is one object with what is known about it beyond what its
// generation recorded.
type ObjectDetail struct {
	// Item is the object as stored, with its status. Sensitive fields
	// hold keyed hashes, never their values.
	Item ObjectItem `json:"item"`
	// Sensitive lists the fields of the record that are sensitive, as
	// JSON Pointers ("/status/command"); a person is never shown their
	// values, not even the keyed hashes.
	Sensitive []string `json:"sensitive,omitempty"`
	// Baseline compares the object with the target's baseline; nil when
	// the target has none.
	Baseline *ObjectBaseline `json:"baseline,omitempty"`
	// Content says why the content of a file is not given with the
	// object; nil for an object that is not a file.
	Content *ObjectContent `json:"content,omitempty"`
}

// ObjectBaseline is an object compared with the baseline of its target.
type ObjectBaseline struct {
	// Generation is the baseline's generation.
	Generation int64 `json:"generation"`
	// State is ObjectInSync, ObjectChanged or ObjectAdded.
	State string `json:"state"`
	// Fields lists, for a changed object, the fields that differ from
	// the accepted state.
	Fields []FieldChange `json:"fields,omitempty"`
}

// ObjectContent says what became of the content of a file. The content
// itself is never part of an object.
type ObjectContent struct {
	// Reason is one of the ContentNotShown values when the content is
	// withheld by the rules of a diff's content; empty when a diff would
	// show it.
	Reason string `json:"reason,omitempty"`
	// SecretRule names the rule by which the content looks like it holds
	// secrets, set with the reason ContentNotShownSecret.
	SecretRule string `json:"secretRule,omitempty"`
}

// KindStateList is the kind of a [StateList].
const KindStateList = "StateList"

// StateRequest asks for the whole recorded state of a target in one
// generation.
type StateRequest struct {
	Name string `json:"name"`
	// Generation is the generation to export; nil is the latest.
	Generation *int64 `json:"generation,omitempty"`
}

// StateList is the whole recorded state of one generation of a target:
// its facts and every object with its stored status. Sensitive fields
// hold keyed hashes, never their values, and the content of files is not
// part of it.
type StateList struct {
	TypeMeta
	Target string `json:"target"`
	// Generation is the generation the state belongs to.
	Generation int64 `json:"generation"`
	// Facts are the facts the generation records.
	Facts *Facts `json:"facts,omitempty"`
	// Items are the objects, sorted by kind and identity, each with its
	// status, conditions and notes.
	Items []ObjectItem `json:"items"`
}
