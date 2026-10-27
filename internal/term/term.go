// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package term

import (
	"errors"
	"fmt"
	"io"
	"os"
)

// ErrNoTerminal means there is no terminal to ask on: the command runs
// from cron, a pipeline or a service.
var ErrNoTerminal = errors.New("no terminal to ask for the password on (give it as env: or file: instead)")

// maxPassword is the longest password read.
const maxPassword = 1024

// ReadPassword writes prompt to the controlling terminal and reads one
// line from it with echo off. The line ending is not returned. It fails
// with ErrNoTerminal when there is no controlling terminal.
func ReadPassword(prompt string) ([]byte, error) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, ErrNoTerminal
	}
	defer func() { _ = tty.Close() }()
	restore, err := noEcho(tty)
	if err != nil {
		return nil, ErrNoTerminal
	}
	defer restore()
	if _, err := io.WriteString(tty, prompt); err != nil {
		return nil, fmt.Errorf("ask for the password: %w", err)
	}
	b, err := readLine(tty)
	_, _ = io.WriteString(tty, "\n")
	return b, err
}

// readLine reads up to a newline, one byte at a time so that nothing
// after it is consumed.
func readLine(r io.Reader) ([]byte, error) {
	var b []byte
	one := make([]byte, 1)
	for {
		n, err := r.Read(one)
		if n == 1 {
			if one[0] == '\n' || one[0] == '\r' {
				return b, nil
			}
			if len(b) >= maxPassword {
				clear(b)
				return nil, errors.New("the password is too long")
			}
			b = append(b, one[0])
		}
		if errors.Is(err, io.EOF) {
			if len(b) == 0 {
				return nil, errors.New("no password was typed")
			}
			return b, nil
		}
		if err != nil {
			clear(b)
			return nil, fmt.Errorf("read the password: %w", err)
		}
	}
}
