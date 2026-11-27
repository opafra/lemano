// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"fmt"
	"strings"
)

// RejectMasked returns an error that wraps [ErrMasked] when an argument or
// the rendered content of a task holds the placeholder ansible-core puts in
// place of a secret: Lemano would compare, store or write a value that is
// not the real one. The error names the host and the task, never a value.
func RejectMasked(host string, tasks []TaskResult) error {
	for _, t := range tasks {
		bad := strings.Contains(t.After, maskedPlaceholder)
		for _, v := range t.Args {
			bad = bad || strings.Contains(v, maskedPlaceholder)
		}
		if bad {
			return fmt.Errorf("host %s, task %q: %w", host, t.Name, ErrMasked)
		}
	}
	return nil
}
