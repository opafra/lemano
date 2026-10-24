// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
)

// AppID is Lemano's application ID for systemd's application-specific
// machine and boot IDs. It is fixed for good: changing it would give every
// host a new identity.
const AppID = "0f7d9373-9495-4824-be3c-62f987e548b0"

// ErrInvalidID means a value is not a usable 128-bit ID. Its message never
// includes the value, which may be a raw machine ID.
var ErrInvalidID = errors.New("not a valid 128-bit ID")

// ID128 is a 128-bit ID as systemd uses them: machine IDs, boot IDs and
// application-specific IDs.
type ID128 [16]byte

// lemanoAppID returns AppID as bytes.
func lemanoAppID() ID128 {
	return ID128{0x0f, 0x7d, 0x93, 0x73, 0x94, 0x95, 0x48, 0x24, 0xbe, 0x3c, 0x62, 0xf9, 0x87, 0xe5, 0x48, 0xb0}
}

// ParseID128 reads an ID in either of systemd's forms: 32 hexadecimal
// digits, or a UUID with dashes. Case does not matter.
func ParseID128(s string) (ID128, error) {
	return parseID128([]byte(s))
}

func parseID128(b []byte) (ID128, error) {
	var id ID128
	var digits [32]byte
	n := 0
	switch len(b) {
	case 32:
		n = copy(digits[:], b)
	case 36:
		for i, c := range b {
			if i == 8 || i == 13 || i == 18 || i == 23 {
				if c != '-' {
					return ID128{}, ErrInvalidID
				}
				continue
			}
			digits[n] = c
			n++
		}
	default:
		return ID128{}, ErrInvalidID
	}
	_, err := hex.Decode(id[:], digits[:n])
	clear(digits[:])
	if err != nil {
		clear(id[:])
		return ID128{}, ErrInvalidID
	}
	return id, nil
}

// String returns the ID as a lowercase UUID with dashes.
func (id ID128) String() string {
	var buf [36]byte
	hex.Encode(buf[0:8], id[0:4])
	buf[8] = '-'
	hex.Encode(buf[9:13], id[4:6])
	buf[13] = '-'
	hex.Encode(buf[14:18], id[6:8])
	buf[18] = '-'
	hex.Encode(buf[19:23], id[8:10])
	buf[23] = '-'
	hex.Encode(buf[24:36], id[10:16])
	return string(buf[:])
}

// AppSpecificID derives an application-specific ID from a machine or boot
// ID exactly as systemd's sd_id128_get_app_specific() does: HMAC-SHA-256
// of the application ID keyed with the base ID, truncated to 128 bits and
// marked as a random (version 4, variant 1) UUID. The result cannot be
// turned back into the base ID nor linked to other applications' IDs.
//
// An all-zero base ID is refused: systemd uses it for "no ID", and every
// host without one would otherwise share the same derived ID.
func AppSpecificID(base, app ID128) (ID128, error) {
	if base == (ID128{}) {
		return ID128{}, ErrInvalidID
	}
	mac := hmac.New(sha256.New, base[:])
	mac.Write(app[:])
	var id ID128
	copy(id[:], mac.Sum(nil))
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return id, nil
}

// isV4 reports whether the ID is marked as a version 4, variant 1 UUID, as
// every application-specific ID is.
func (id ID128) isV4() bool {
	return id[6]>>4 == 4 && id[8]&0xc0 == 0x80
}

// convertRaw turns a raw machine or boot ID, as read on the host, into
// Lemano's application-specific ID and wipes the raw bytes, so the raw
// value does not outlive this call in the caller's buffer.
func convertRaw(raw []byte) (ID128, error) {
	defer clear(raw)
	base, err := parseID128(raw)
	if err != nil {
		return ID128{}, err
	}
	defer clear(base[:])
	return AppSpecificID(base, lemanoAppID())
}
