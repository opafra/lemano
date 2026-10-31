// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package v1alpha1

// ContentsRequest asks for the stored content of files of one generation
// of a target.
type ContentsRequest struct {
	Name string `json:"name"`
	// Generation is the generation to read; nil is the latest.
	Generation *int64 `json:"generation,omitempty"`
	// Paths are the files whose content is asked for.
	Paths []string `json:"paths"`
	// Content says which files' content is given, with the rules of a
	// diff: ContentSafe gives the content of text files that every user
	// on the host can read and that hold nothing kept sealed elsewhere;
	// ContentAll gives the content of every stored text file.
	// ContentNone is refused.
	Content ContentMode `json:"content"`
}

// Contents is the content of the files asked for, by path.
type Contents struct {
	Target     string                 `json:"target"`
	Generation int64                  `json:"generation"`
	Files      map[string]FileContent `json:"files"`
}

// FileContent is the content of one file, or the reason it is not given.
type FileContent struct {
	// Reason is one of the ContentNotShown values, or ContentNotAFile,
	// set when the content is not given.
	Reason string `json:"reason,omitempty"`
	// SecretRule names the rule by which the file looks like it holds
	// secrets. It is set with the reason ContentNotShownSecret, and also
	// with Data when the request asked for every content (ContentAll), so
	// that a caller writing the content out knows to encrypt it.
	SecretRule string `json:"secretRule,omitempty"`
	// Data is the content, in clear: it holds whatever the file holds.
	Data []byte `json:"data,omitempty"`
}

// ContentNotAFile is the reason given when the generation holds no regular
// file at that path.
const ContentNotAFile = "notAFile"
