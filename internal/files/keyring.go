// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import "strings"

// keyringFolders are the folders where a package manager's signing keys
// are kept for the sources that name them. A key there is public by
// design: it only checks signatures.
var keyringFolders = []string{
	"/etc/apt/keyrings/", "/etc/apt/trusted.gpg.d/", "/usr/share/keyrings/",
}

// KeyringPath reports whether a path is in a folder of public signing
// keys. It says nothing of the content: PublicKeyring decides that.
func KeyringPath(p string) bool {
	for _, d := range keyringFolders {
		if strings.HasPrefix(p, d) && len(p) > len(d) {
			return true
		}
	}
	return false
}

// PublicKeyring reports whether binary content is a keyring of public
// keys: an OpenPGP packet stream made only of public keys and subkeys,
// their user IDs, attributes and signatures (RFC 4880 section 4.3).
// Anything else is refused, in particular a stream with a secret key or
// subkey, one that cannot be read to its end, and any other kind of file.
func PublicKeyring(data []byte) bool {
	const (
		tagSignature = 2
		tagPublicKey = 6
		tagUserID    = 13
		tagPublicSub = 14
		tagAttribute = 17
	)
	if len(data) == 0 {
		return false
	}
	first := true
	for i := 0; i < len(data); {
		b := data[i]
		if b&0x80 == 0 {
			return false
		}
		var tag, length int
		i++
		if b&0x40 != 0 {
			// New format: the length is one, two or five octets.
			tag = int(b & 0x3f)
			if i >= len(data) {
				return false
			}
			o := int(data[i])
			switch {
			case o < 192:
				length = o
				i++
			case o < 224:
				if i+1 >= len(data) {
					return false
				}
				length = (o-192)<<8 + int(data[i+1]) + 192
				i += 2
			case o == 255:
				if i+4 >= len(data) {
					return false
				}
				length = int(data[i+1])<<24 | int(data[i+2])<<16 | int(data[i+3])<<8 | int(data[i+4])
				i += 5
			default:
				// A partial length: no key is written so.
				return false
			}
		} else {
			// Old format: the length type says how many octets follow.
			tag = int(b>>2) & 0xf
			n := 1 << (b & 3)
			if b&3 == 3 || i+n > len(data) {
				return false
			}
			for j := 0; j < n; j++ {
				length = length<<8 | int(data[i+j])
			}
			i += n
		}
		if length < 0 || length > len(data)-i {
			return false
		}
		switch tag {
		case tagPublicKey:
		case tagSignature, tagUserID, tagPublicSub, tagAttribute:
			if first {
				return false
			}
		default:
			return false
		}
		first = false
		i += length
	}
	return true
}
