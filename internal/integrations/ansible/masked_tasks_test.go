// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"errors"
	"strings"
	"testing"
)

func TestRejectMasked(t *testing.T) {
	ok := []TaskResult{{Name: "plain", Args: map[string]string{"dest": "/etc/app.conf"}, After: "a=1\n"}}
	if err := RejectMasked("web", ok); err != nil {
		t.Errorf("unmasked tasks refused: %v", err)
	}
	for name, task := range map[string]TaskResult{
		"argument": {Name: "t", Args: map[string]string{"path": "/home/$REDACTED$/key"}},
		"content":  {Name: "t", After: "secret=$REDACTED$\n"},
	} {
		t.Run(name, func(t *testing.T) {
			err := RejectMasked("web", []TaskResult{task})
			if !errors.Is(err, ErrMasked) || !strings.Contains(err.Error(), `host web, task "t"`) {
				t.Errorf("error = %v", err)
			}
		})
	}
}
