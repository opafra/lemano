// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package client

import (
	"context"
	"fmt"
	"slices"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/sibling"
)

// credentialHelpers resolves the references of schemes Lemano does not
// know by asking the program lemano-SCHEME that was installed beside it.
type credentialHelpers struct {
	// folder is where the helpers are; empty means the folder of the
	// running executable.
	folder string
}

func (c credentialHelpers) dir() (string, error) {
	if c.folder != "" {
		return c.folder, nil
	}
	return sibling.Folder()
}

// batch is the [connector.PasswordBatchKind] of external references: the
// requests name the same reference, and one run of the helper answers all
// the purposes they ask for.
func (c credentialHelpers) batch(ctx context.Context, reqs []connector.PasswordRequest) []connector.PasswordResult {
	out := make([]connector.PasswordResult, len(reqs))
	if len(reqs) == 0 {
		return out
	}
	first := reqs[0]
	var purposes []string
	for _, r := range reqs {
		p := string(r.Purpose)
		if !slices.Contains(purposes, p) {
			purposes = append(purposes, p)
		}
	}
	fail := func(err error) []connector.PasswordResult {
		for i, r := range reqs {
			out[i] = connector.PasswordResult{Err: fmt.Errorf("%s password: %w", r.Purpose, err)}
		}
		return out
	}
	folder, err := c.dir()
	if err != nil {
		return fail(err)
	}
	answers := sibling.Credentials(ctx, folder, first.Ref.Scheme, sibling.CredentialRequest{
		Reference: first.Ref.Value,
		Target:    first.Target,
		Purposes:  purposes,
		Directory: first.Dir,
	})
	for i, r := range reqs {
		a := answers[string(r.Purpose)]
		if a.Err != nil {
			out[i] = connector.PasswordResult{Err: fmt.Errorf("%s password: %w", r.Purpose, a.Err)}
			continue
		}
		pw := make([]byte, len(a.Password))
		copy(pw, a.Password)
		out[i] = connector.PasswordResult{Secret: connector.NewSecret(pw)}
	}
	for _, a := range answers {
		clear(a.Password)
	}
	return out
}

// one is the [connector.PasswordKind] of external references.
func (c credentialHelpers) one(ctx context.Context, req connector.PasswordRequest) (*connector.Secret, error) {
	r := c.batch(ctx, []connector.PasswordRequest{req})[0]
	return r.Secret, r.Err
}
