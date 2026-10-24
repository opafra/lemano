// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package canonical

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxSafeInteger is the largest integer, 2^53-1, below which every integer
// has its own IEEE 754 double. [Marshal] rejects Go integers beyond it.
const MaxSafeInteger = 1<<53 - 1

// precheck enforces, in one pass over the raw text, the rules the RFC 8785
// library does not: valid UTF-8 everywhere, the depth limit before the
// library recurses, and numbers that a double cannot carry. It never
// accepts input the library would refuse and never rejects well-formed
// JSON for any other reason than these rules, so malformed input is left
// for the library to report.
func precheck(data []byte) error {
	if !utf8.Valid(data) {
		return ErrInvalidUTF8
	}
	depth := 0
	for i := 0; i < len(data); {
		switch c := data[i]; {
		case c == '"':
			next, err := endOfString(data, i+1)
			if err != nil {
				return err
			}
			i = next
		case c == '[' || c == '{':
			depth++
			if depth > MaxDepth {
				return ErrTooDeep
			}
			i++
		case c == ']' || c == '}':
			depth--
			i++
		case c == '-' || '0' <= c && c <= '9':
			end := endOfNumber(data, i)
			if err := checkNumber(string(data[i:end])); err != nil {
				return err
			}
			i = end
		default:
			i++
		}
	}
	return nil
}

// endOfString returns the index just after the string whose opening quote
// precedes start, or len(data) when it is not terminated. It fails with
// ErrInvalidUTF8 on a \u escape that is an unpaired surrogate; other bad
// escapes are left to the library.
func endOfString(data []byte, start int) (int, error) {
	for i := start; i < len(data); i++ {
		switch data[i] {
		case '\\':
			if i+1 < len(data) && data[i+1] == 'u' {
				next, err := checkSurrogates(data, i)
				if err != nil {
					return 0, err
				}
				i = next - 1
			} else {
				i++ // the escaped byte cannot end the string
			}
		case '"':
			return i + 1, nil
		}
	}
	return len(data), nil
}

// checkSurrogates examines the \u escape that starts at data[i]. A high
// surrogate must be followed by a \u escape of a low surrogate, and a low
// surrogate must not stand alone. It returns the index after the escape, or
// after the pair. An escape that is not four hex digits is left for the
// library to refuse.
func checkSurrogates(data []byte, i int) (int, error) {
	u, ok := hex4(data, i+2)
	if !ok {
		return i + 2, nil
	}
	switch {
	case 0xdc00 <= u && u <= 0xdfff:
		return 0, ErrInvalidUTF8
	case 0xd800 <= u && u <= 0xdbff:
		j := i + 6
		if j+1 >= len(data) || data[j] != '\\' || data[j+1] != 'u' {
			return 0, ErrInvalidUTF8
		}
		low, ok := hex4(data, j+2)
		if !ok || low < 0xdc00 || low > 0xdfff {
			return 0, ErrInvalidUTF8
		}
		return j + 6, nil
	}
	return i + 6, nil
}

// hex4 reads four hex digits at data[i:], upper or lower case.
func hex4(data []byte, i int) (rune, bool) {
	if i+4 > len(data) {
		return 0, false
	}
	var u rune
	for _, c := range data[i : i+4] {
		switch {
		case '0' <= c && c <= '9':
			u = u<<4 | rune(c-'0')
		case 'a' <= c && c <= 'f':
			u = u<<4 | rune(c-'a'+10)
		case 'A' <= c && c <= 'F':
			u = u<<4 | rune(c-'A'+10)
		default:
			return 0, false
		}
	}
	return u, true
}

// endOfNumber returns the index just after the run of characters that can
// make up a JSON number, beginning at start.
func endOfNumber(data []byte, start int) int {
	i := start
	for i < len(data) {
		c := data[i]
		if '0' <= c && c <= '9' || c == '-' || c == '+' || c == '.' || c == 'e' || c == 'E' {
			i++
			continue
		}
		break
	}
	return i
}

// checkNumber applies the number rules to one token. A token that is not a
// well-formed number passes: the library rejects it.
func checkNumber(tok string) error {
	digits := strings.TrimPrefix(tok, "-")
	if isDigits(digits) {
		return checkInteger(tok, digits)
	}
	if strings.ContainsAny(tok, "eE") {
		// A float parse error here is either a malformed token, which the
		// library reports, or an overflow, which it reports as out of range.
		f, err := strconv.ParseFloat(tok, 64)
		if err == nil && f == 0 && hasNonZeroMantissa(tok) {
			return ErrNumber
		}
	}
	return nil
}

// checkInteger accepts an integer literal only if the canonical form of its
// double is the same digits. Up to 15 digits that always holds. Beyond that
// it holds for an integer that is exactly the shortest form of a double, and
// that is also what canonical output looks like for numbers below 1e21, so
// the check keeps Transform idempotent. From 22 digits on, canonical form
// uses an exponent and a plain integer cannot match it.
func checkInteger(tok, digits string) error {
	if len(digits) <= 15 || digits[0] == '0' {
		// A leading zero is malformed JSON, left to the library.
		return nil
	}
	if len(digits) > 21 {
		return ErrNumber
	}
	f, err := strconv.ParseFloat(tok, 64)
	if err != nil || strconv.FormatFloat(math.Abs(f), 'f', -1, 64) != digits {
		return ErrNumber
	}
	return nil
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// hasNonZeroMantissa reports whether a digit other than zero appears before
// the exponent marker.
func hasNonZeroMantissa(tok string) bool {
	for i := 0; i < len(tok); i++ {
		switch c := tok[i]; {
		case c == 'e' || c == 'E':
			return false
		case '1' <= c && c <= '9':
			return true
		}
	}
	return false
}
