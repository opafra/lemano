// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package targets loads and validates target files: the YAML files that
// say which servers Lemano manages and how to reach them.
//
// A target file holds one or more YAML documents in the Kubernetes
// Resource Model shape (apiVersion, kind, metadata, spec). [Load] reads a
// file or, recursively, a directory; [Parse] reads one buffer. Only
// documents whose apiVersion is in the lemano.dev group are Lemano's.
// Others, such as a kustomization.yaml or Kubernetes manifests that share
// the tree, are ignored without a word. A document in the lemano.dev group
// with a kind other than Target, or with an unsupported version, is an
// error: it is addressed to Lemano and Lemano cannot read it.
//
// # Types come from the schema
//
// The files are YAML 1.2, and the type of every value is taken from
// schemas/target.json, never from the YAML parser. The parser is asked
// only for the document's structure and the text of each scalar. A string
// field keeps the text as written, so the label value NO, the host 0123
// and the version 1.10 are strings, not a boolean, a number and 1.1. A
// number or boolean field accepts only the plain YAML 1.2 forms (a quoted
// "22" is not a port). Anchors and aliases are expanded within a budget;
// explicit tags are refused. The converted value is then validated against
// the schema, and every error carries the file, line, column and field
// path.
//
// # Credentials are references
//
// A credential is one of agent, file:<path>, env:<NAME> or
// secret://<path>, parsed by [connector.ParseCredential]. A relative
// file: path is resolved against the directory of the file that
// declares it, so a directory of targets and keys can be moved as a
// whole. Anything that looks like private key material in any field
// is rejected without being echoed.
//
// # Limits
//
// A file larger than [MaxFileSize] bytes or with more than [MaxDocuments]
// documents is refused, a document nests at most [MaxDepth] levels, and a
// document may expand to at most [MaxNodes] nodes through aliases, so a
// hostile file costs bounded time and memory.
//
// # Selecting targets
//
// [DerivedLabels] gives the labels Lemano derives from discovered facts,
// and [ParseSelector] parses the key=value selectors that discover -l
// takes.
package targets
