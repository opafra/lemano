// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package crypto

import (
	"errors"
	"fmt"
	"strings"
)

// Bech32 as specified in BIP 173, without its 90-character limit on the
// whole string, as age does for its keys. Strings are all lowercase or all
// uppercase, and the checksum is always computed over the lowercase form.
//
// Errors name positions, never characters, because the strings decoded
// here are secret keys.

const bech32Charset = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"

var errBech32 = errors.New("invalid bech32 string")

func bech32Polymod(values []byte) uint32 {
	gen := [5]uint32{0x3b6a57b2, 0x26508e6d, 0x1ea119fa, 0x3d4233dd, 0x2a1462b3}
	chk := uint32(1)
	for _, v := range values {
		top := chk >> 25
		chk = (chk&0x1ffffff)<<5 ^ uint32(v)
		for i := range 5 {
			if (top>>i)&1 == 1 {
				chk ^= gen[i]
			}
		}
	}
	return chk
}

// bech32HRPExpand spreads the human-readable part over 5-bit values so the
// checksum covers it.
func bech32HRPExpand(hrp string) []byte {
	out := make([]byte, 0, 2*len(hrp)+1)
	for i := range len(hrp) {
		out = append(out, hrp[i]>>5)
	}
	out = append(out, 0)
	for i := range len(hrp) {
		out = append(out, hrp[i]&31)
	}
	return out
}

// bech32Encode encodes 5-bit values under a lowercase human-readable part.
func bech32Encode(hrp string, data []byte) (string, error) {
	if hrp == "" || strings.ToLower(hrp) != hrp {
		return "", fmt.Errorf("%w: the human-readable part must be lowercase and not empty", errBech32)
	}
	for i := range len(hrp) {
		if hrp[i] < 33 || hrp[i] > 126 {
			return "", fmt.Errorf("%w: human-readable part character %d out of range", errBech32, i)
		}
	}
	values := append(bech32HRPExpand(hrp), data...)
	values = append(values, 0, 0, 0, 0, 0, 0)
	mod := bech32Polymod(values) ^ 1

	var b strings.Builder
	b.Grow(len(hrp) + 1 + len(data) + 6)
	b.WriteString(hrp)
	b.WriteByte('1')
	for i, v := range data {
		if v > 31 {
			return "", fmt.Errorf("%w: data value %d out of range", errBech32, i)
		}
		b.WriteByte(bech32Charset[v])
	}
	for i := range 6 {
		b.WriteByte(bech32Charset[(mod>>(5*(5-i)))&31])
	}
	return b.String(), nil
}

// bech32Decode returns the lowercase human-readable part and the 5-bit
// data values, without the checksum.
func bech32Decode(s string) (string, []byte, error) {
	lower, upper := false, false
	for i := range len(s) {
		c := s[i]
		if c < 33 || c > 126 {
			return "", nil, fmt.Errorf("%w: character %d out of range", errBech32, i)
		}
		lower = lower || (c >= 'a' && c <= 'z')
		upper = upper || (c >= 'A' && c <= 'Z')
	}
	if lower && upper {
		return "", nil, fmt.Errorf("%w: mixed case", errBech32)
	}
	s = strings.ToLower(s)
	sep := strings.LastIndexByte(s, '1')
	if sep < 1 {
		return "", nil, fmt.Errorf("%w: missing separator or empty human-readable part", errBech32)
	}
	if len(s)-sep-1 < 6 {
		return "", nil, fmt.Errorf("%w: checksum too short", errBech32)
	}
	hrp := s[:sep]
	data := make([]byte, 0, len(s)-sep-1)
	for i := sep + 1; i < len(s); i++ {
		v, ok := bech32Value(s[i])
		if !ok {
			return "", nil, fmt.Errorf("%w: invalid data character at position %d", errBech32, i)
		}
		data = append(data, v)
	}
	if bech32Polymod(append(bech32HRPExpand(hrp), data...)) != 1 {
		return "", nil, fmt.Errorf("%w: checksum mismatch", errBech32)
	}
	return hrp, data[:len(data)-6], nil
}

// bech32Value returns the 5-bit value of a lowercase data character.
func bech32Value(c byte) (byte, bool) {
	for v := byte(0); v < 32; v++ {
		if bech32Charset[v] == c {
			return v, true
		}
	}
	return 0, false
}

// convertBits regroups bits, from 8-bit bytes to 5-bit values or back.
// Going to 5 bits pads the last group with zeros; going back, leftover
// bits must be fewer than from and all zero, as BIP 173 requires.
func convertBits(data []byte, from, to uint, pad bool) ([]byte, error) {
	var acc, bits uint
	maxv := uint(1)<<to - 1
	// Enough for the larger direction, 8 to 5 bits.
	out := make([]byte, 0, len(data)*8/5+1)
	for _, v := range data {
		if uint(v)>>from != 0 {
			return nil, fmt.Errorf("%w: value out of range", errBech32)
		}
		acc = acc<<from | uint(v)
		bits += from
		for bits >= to {
			bits -= to
			out = append(out, byte(acc>>bits&maxv)) //nolint:gosec // masked to at most 8 bits
		}
	}
	if pad {
		if bits > 0 {
			out = append(out, byte(acc<<(to-bits)&maxv)) //nolint:gosec // masked to at most 8 bits
		}
	} else if bits >= from || acc<<(to-bits)&maxv != 0 {
		return nil, fmt.Errorf("%w: invalid padding", errBech32)
	}
	return out, nil
}
