// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// maxCredentialRequest bounds the request read from standard input.
const maxCredentialRequest = 64 << 10

// credentialRequest is what lemano sends a credential helper on standard
// input (docs/reference/lemano/credential-helpers.md).
type credentialRequest struct {
	Reference string   `json:"reference"`
	Target    string   `json:"target"`
	Purposes  []string `json:"purposes"`
	Directory string   `json:"directory"`
}

// credentialResponse is what the helper prints on standard output.
type credentialResponse struct {
	Passwords map[string]string `json:"passwords"`
	Errors    map[string]string `json:"errors,omitempty"`
}

// CredentialGet answers one request of the credential helper protocol:
// it reads the request from in and writes the answer to out. A request it
// cannot understand is an error, which the caller reports on standard
// error with a non-zero exit; a password it cannot give is an entry of the
// answer's errors. Nothing it is given or finds is written anywhere but
// out, and an error never holds a password.
func CredentialGet(ctx context.Context, in io.Reader, out io.Writer) error {
	raw, err := io.ReadAll(io.LimitReader(in, maxCredentialRequest+1))
	if err != nil {
		return fmt.Errorf("read the request: %w", err)
	}
	if len(raw) > maxCredentialRequest {
		return errors.New("the request is larger than 64 KiB")
	}
	var req credentialRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return errors.New("the request is not a JSON object")
	}
	ref, err := ParseRef(req.Reference)
	if err != nil {
		return err
	}
	if len(req.Purposes) == 0 {
		return errors.New("the request asks for no purpose: want login, sudo or both")
	}
	reqs := make([]PasswordRequest, 0, len(req.Purposes))
	seen := map[string]bool{}
	for _, p := range req.Purposes {
		if p != string(PurposeLogin) && p != string(PurposeSudo) {
			return errors.New("the request asks for a purpose that is not login or sudo")
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		reqs = append(reqs, PasswordRequest{Ref: ref.Resolve(req.Directory), Purpose: PasswordPurpose(p)})
	}

	resp := credentialResponse{Passwords: map[string]string{}, Errors: map[string]string{}}
	for i, r := range Passwords(ctx, reqs) {
		purpose := string(reqs[i].Purpose)
		if r.Err != nil {
			resp.Errors[purpose] = r.Err.Error()
			continue
		}
		resp.Passwords[purpose] = string(r.Secret)
		clear(r.Secret)
	}
	if len(resp.Errors) == 0 {
		resp.Errors = nil
	}
	b, err := json.Marshal(resp)
	if err != nil {
		return errors.New("encode the answer")
	}
	defer clear(b)
	for p := range resp.Passwords {
		resp.Passwords[p] = ""
	}
	if _, err := out.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("write the answer: %w", err)
	}
	return nil
}
