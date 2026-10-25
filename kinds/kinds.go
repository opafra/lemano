// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: Apache-2.0

// Package kinds embeds Lemano's built-in kinds, so the engine reads the
// same declarations, schemas and scripts that are kept in this directory.
//
// Each kind is a folder named after the kind in lowercase, holding its
// declaration (kind.yaml), the JSON Schema of its fields (schema.json) and
// its read step (read.sh). helpers.sh is the shell library placed in front
// of every step. Tests and documentation stay out of the binary.
package kinds

import "embed"

// FS holds helpers.sh and, for each kind, <folder>/kind.yaml,
// <folder>/schema.json and <folder>/read.sh.
//
//go:embed helpers.sh */kind.yaml */schema.json */read.sh
var FS embed.FS
