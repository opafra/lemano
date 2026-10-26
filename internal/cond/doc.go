// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package cond is the expression language of the conditions and notes a
// kind declares in kind.yaml, and the only package that imports the CEL
// library, so that what an expression can do is fixed in one place.
//
// An expression sees one variable, status, the object's status as the
// store holds it, and the pure functions sealed() and words(). It is
// compiled and type-checked when the kinds are loaded (Check), and
// evaluated when an object is shown, with a cost limit (Bool, Render). The
// result is never stored.
package cond
