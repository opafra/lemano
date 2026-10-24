// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	_ "embed"
	"errors"
)

// ScriptVersion is the version of the identity script, sent in the header
// of its stream. It changes whenever the script's output changes.
const ScriptVersion = "0.1.0"

// maxPassIDLen bounds a pass ID; "pass-" and a UUID take 41 bytes.
const maxPassIDLen = 128

//go:embed identity.sh
var identityScript string

// IdentityScript returns the identity script for one pass, ready to be
// sent to `sh -s`. The pass ID is set in the script so the stream's header
// names the pass it belongs to. It may hold only ASCII letters, digits,
// '.', '_' and '-', which need no quoting in the shell.
func IdentityScript(passID string) ([]byte, error) {
	if !validPassID(passID) {
		return nil, errors.New("pass ID must be 1 to 128 ASCII letters, digits, '.', '_' or '-'")
	}
	return []byte("LEMANO_PASS_ID=" + passID + "\n" + identityScript), nil
}

func validPassID(s string) bool {
	if s == "" || len(s) > maxPassIDLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}
