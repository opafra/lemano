// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"errors"
	"fmt"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/files"
	"github.com/opafra/lemano/internal/store"
)

// Contents returns the stored content of files of one generation of a
// target. The rules of a diff's content apply (see contentChanges): in
// the mode ContentSafe, only text files every user can read and that hold
// nothing other kinds keep sealed; in the mode ContentAll, every stored
// text file. Excluded, binary and unstored content is never given.
func (e *Engine) Contents(ctx context.Context, req v1alpha1.ContentsRequest) (*v1alpha1.Contents, error) {
	if req.Content != v1alpha1.ContentSafe && req.Content != v1alpha1.ContentAll {
		return nil, invalidf("unknown content mode %q: want safe or all", req.Content)
	}
	if err := e.requireTarget(ctx, req.Name); err != nil {
		return nil, err
	}
	var (
		g   store.Generation
		err error
	)
	if req.Generation == nil {
		g, err = e.store.LatestGeneration(ctx, req.Name)
	} else {
		g, err = e.store.Generation(ctx, req.Name, *req.Generation)
	}
	if err != nil {
		return nil, err
	}
	excludes, err := e.contentExcludes(ctx, req.Name)
	if err != nil {
		return nil, err
	}
	out := &v1alpha1.Contents{Target: req.Name, Generation: g.Seq, Files: map[string]v1alpha1.FileContent{}}
	for _, path := range req.Paths {
		key := "File/" + path
		h, ok := g.Objects[key]
		if !ok {
			out.Files[path] = v1alpha1.FileContent{Reason: v1alpha1.ContentNotAFile}
			continue
		}
		rec, err := e.readRecord(ctx, key, h)
		if err != nil {
			return nil, err
		}
		fc, err := e.fileContent(ctx, req.Content, path, statusOf(rec), excludes)
		if err != nil {
			return nil, fmt.Errorf("content of %s: %w", path, err)
		}
		out.Files[path] = fc
	}
	return out, nil
}

// fileContent reads one file's content from its record.
func (e *Engine) fileContent(ctx context.Context, mode v1alpha1.ContentMode, path string, st map[string]any, excludes []string) (v1alpha1.FileContent, error) {
	notShown := func(reason string) (v1alpha1.FileContent, error) {
		return v1alpha1.FileContent{Reason: reason}, nil
	}
	if st[files.TypeField] != "file" {
		return notShown(v1alpha1.ContentNotAFile)
	}
	if st[files.CredentialsField] == true {
		return notShown(v1alpha1.ContentNotShownCredentials)
	}
	if st[files.ContentExcludedField] == true || files.MatchPaths(excludes, path) {
		return notShown(v1alpha1.ContentNotShownExcluded)
	}
	// A signing key is binary by design: its content is checked below.
	if st[files.BinaryField] == true && !files.KeyringPath(path) {
		return notShown(v1alpha1.ContentNotShownBinary)
	}
	id, ok, err := contentRef(st)
	if err != nil {
		return v1alpha1.FileContent{}, err
	}
	if !ok {
		return notShown(v1alpha1.ContentNotShownNotStored)
	}
	if mode != v1alpha1.ContentAll {
		if !worldReadable(st) {
			return notShown(v1alpha1.ContentNotShownRestricted)
		}
		if files.HoldsSecrets(path) {
			return notShown(v1alpha1.ContentNotShownSensitive)
		}
		if r := files.SecretName(path); r != "" {
			return v1alpha1.FileContent{Reason: v1alpha1.ContentNotShownSecret, SecretRule: r}, nil
		}
	}
	data, err := e.store.Blob(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return notShown(v1alpha1.ContentNotShownNotStored)
	}
	if err != nil {
		return v1alpha1.FileContent{}, err
	}
	if files.Binary(data) {
		// Public signing keys are the one binary content given: a keyring
		// holds only public keys (a secret key is never given), and the
		// other rules of a content still apply to its path.
		if !files.KeyringPath(path) || !files.PublicKeyring(data) {
			clear(data)
			return notShown(v1alpha1.ContentNotShownBinary)
		}
		return v1alpha1.FileContent{Data: data}, nil
	}
	// Given every content, the rule is still named, for a caller that
	// writes it out to encrypt it.
	if r := files.Secret(path, data); r != "" {
		if mode != v1alpha1.ContentAll {
			clear(data)
			return v1alpha1.FileContent{Reason: v1alpha1.ContentNotShownSecret, SecretRule: r}, nil
		}
		return v1alpha1.FileContent{Data: data, SecretRule: r}, nil
	}
	return v1alpha1.FileContent{Data: data}, nil
}
