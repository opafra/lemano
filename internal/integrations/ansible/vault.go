// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
)

// vaultHeader is the header of an Ansible Vault 1.1 payload.
const vaultHeader = "$ANSIBLE_VAULT;1.1;AES256"

// VaultEncrypt encrypts plain as an Ansible Vault 1.1 payload (AES256),
// as ansible-vault encrypt_string writes it: a key, an HMAC key and a
// counter are derived from the password and a random salt with
// PBKDF2-SHA256 (10000 rounds); the padded text is encrypted with
// AES-256 in CTR mode and authenticated with HMAC-SHA256.
func VaultEncrypt(password, plain []byte) (string, error) {
	return vaultEncrypt(rand.Reader, password, plain)
}

func vaultEncrypt(random io.Reader, password, plain []byte) (string, error) {
	if len(password) == 0 {
		return "", errors.New("the vault password is empty")
	}
	salt := make([]byte, 32)
	if _, err := io.ReadFull(random, salt); err != nil {
		return "", err
	}
	keys, err := pbkdf2.Key(sha256.New, string(password), salt, 10000, 80)
	if err != nil {
		return "", err
	}
	defer clear(keys)
	block, err := aes.NewCipher(keys[:32])
	if err != nil {
		return "", err
	}
	// PKCS#7 padding to the AES block size.
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	padded := make([]byte, len(plain)+pad)
	copy(padded, plain)
	for i := len(plain); i < len(padded); i++ {
		padded[i] = byte(pad) //nolint:gosec // G115: pad is 1 to 16
	}
	defer clear(padded)
	ct := make([]byte, len(padded))
	cipher.NewCTR(block, keys[64:80]).XORKeyStream(ct, padded)
	mac := hmac.New(sha256.New, keys[32:64])
	_, _ = mac.Write(ct)
	inner := hex.EncodeToString(salt) + "\n" + hex.EncodeToString(mac.Sum(nil)) + "\n" + hex.EncodeToString(ct)
	body := hex.EncodeToString([]byte(inner))
	var b strings.Builder
	b.WriteString(vaultHeader + "\n")
	for len(body) > 80 {
		b.WriteString(body[:80] + "\n")
		body = body[80:]
	}
	b.WriteString(body + "\n")
	return b.String(), nil
}
