// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package term

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestReadLine(t *testing.T) {
	for _, tc := range []struct {
		in, want, err string
	}{
		{"pw-1\nrest", "pw-1", ""},
		{"pw-2\r\n", "pw-2", ""},
		{"pw-3", "pw-3", ""},
		{"", "", "no password"},
		{strings.Repeat("x", maxPassword+1) + "\n", "", "too long"},
	} {
		got, err := readLine(strings.NewReader(tc.in))
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("readLine(%.10q) error = %v", tc.in, err)
			}
			continue
		}
		if err != nil || string(got) != tc.want {
			t.Errorf("readLine(%.10q) = %q, %v", tc.in, got, err)
		}
	}
}

func TestNoTerminal(t *testing.T) {
	if f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0); err == nil {
		_ = f.Close()
		t.Skip("there is a terminal here")
	}
	if _, err := ReadPassword("Password: "); !errors.Is(err, ErrNoTerminal) {
		t.Errorf("ReadPassword without a terminal: %v", err)
	}
}
