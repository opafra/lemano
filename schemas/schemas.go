// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: Apache-2.0

// Package schemas embeds Lemano's JSON Schemas so the programs that
// validate against them read the same files that editors and other tools
// read from this directory.
package schemas

import "embed"

// FS holds the schema files, one per file format, named as in the
// directory, for example "target.json".
//
//go:embed *.json
var FS embed.FS
