// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package v1alpha1

// KindSpec is the kind of a [Declaration]: the declaration of what a
// server is.
const KindSpec = "Spec"

// DefaultInlineLimit is the largest file content, in bytes, a declaration
// writes when the request gives no limit.
const DefaultInlineLimit = 16 << 10

// ContentNotShownTooLarge is the reason a declaration does not write a
// file's content: it is larger than the request's limit.
const ContentNotShownTooLarge = "tooLarge"

// DeclarationRequest asks for the declaration of a server as one
// generation of its target recorded it.
type DeclarationRequest struct {
	Name string `json:"name"`
	// Generation is the generation to declare; nil is the latest.
	Generation *int64 `json:"generation,omitempty"`
	// Files gives the content of each file in Declaration.Files, by a
	// path the file names as its source, and leaves content out of the
	// document; without it the content of a small text file is part of
	// the document.
	Files bool `json:"files,omitempty"`
	// InlineLimit is the largest content, in bytes, that is written, in
	// the document or in a file; zero means DefaultInlineLimit.
	InlineLimit int64 `json:"inlineLimit,omitempty"`
}

// Declaration is the declaration of one server: what someone would have
// written to define it, from what a generation observed. It is a Spec in
// the shape of a file the engine reads (spec_format), and it is only
// read: nothing applies it yet.
type Declaration struct {
	TypeMeta
	Metadata DeclarationMeta `json:"metadata"`
	Spec     DeclarationSpec `json:"spec"`

	// Head is what the document says before its data, line by line: what
	// was listed and what was only counted. A YAML document writes it as
	// comments; JSON has none, so it is not part of the data.
	Head []string `json:"-"`
	// Files holds the content of the files that name a source, by that
	// path, relative to the folder the document is kept in.
	Files map[string][]byte `json:"-"`
}

// DeclarationMeta is the metadata of a [Declaration].
type DeclarationMeta struct {
	Name string `json:"name"`
	// Annotations say where the declaration comes from.
	Annotations map[string]string `json:"annotations,omitempty"`
}

// DeclarationSpec is the spec of a [Declaration].
type DeclarationSpec struct {
	Targets   DeclarationTargets `json:"targets"`
	Resources []DeclaredResource `json:"resources"`
}

// DeclarationTargets chooses the targets a declaration is for.
type DeclarationTargets struct {
	Names []string `json:"names"`
}

// DeclaredResource is one resource of a declaration: its kind, its name
// (the identity of the object), and the fields of its kind a declaration
// sets. A field at its default, and anything only observed, is left out.
type DeclaredResource struct {
	Kind string         `json:"kind"`
	Name string         `json:"name"`
	Spec map[string]any `json:"spec"`

	// Order lists the fields of Spec in the order a document writes them.
	Order []string `json:"-"`
	// Comments are the lines a YAML document writes above the resource:
	// what changed since the baseline and by whom, what is left out and
	// why.
	Comments []string `json:"-"`
}
