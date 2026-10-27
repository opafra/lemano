// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package v1alpha1

import "time"

// KindSecretList is the kind of a [SecretList].
const KindSecretList = "SecretList"

// SecretInfo describes a secret stored in Lemano, never its value.
type SecretInfo struct {
	// Name is what target files write after secret://.
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// SecretList lists the stored secrets.
type SecretList struct {
	TypeMeta
	Items []SecretInfo `json:"items"`
}

// SetSecretRequest stores a secret, replacing one of the same name.
type SetSecretRequest struct {
	Name string `json:"name"`
	// Value is the secret's value. It is never encoded, printed or
	// logged; the engine wipes it once stored.
	Value []byte `json:"-"`
}

// String names the secret, never its value.
func (r SetSecretRequest) String() string { return "set secret " + r.Name }

// GoString names the secret, never its value.
func (r SetSecretRequest) GoString() string { return r.String() }

// SetSecretResponse says what was stored.
type SetSecretResponse struct {
	Name string `json:"name"`
	// Replaced is set when a secret of that name existed.
	Replaced  bool      `json:"replaced"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// DeleteSecretRequest removes a secret.
type DeleteSecretRequest struct {
	Name string `json:"name"`
}

// DeleteSecretResponse names the secret removed.
type DeleteSecretResponse struct {
	Name string `json:"name"`
}
