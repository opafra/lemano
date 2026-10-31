// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/crypto"
	"github.com/opafra/lemano/internal/files"
	"github.com/opafra/lemano/internal/linediff"
	"github.com/opafra/lemano/internal/store"
)

// contentDiffLines is how many lines of one file's diff a result carries;
// a longer diff is cut, and says how many lines it left out.
const contentDiffLines = 200

// contentChanges fills d.Content with the change of each changed file's
// content: the lines that differ, when the content is safe to show in the
// mode asked for, or the reason it is not. Only files whose content
// changed have an entry.
//
// The content is read from the blobs the store keeps encrypted, decrypted
// for the comparison and cleared when it is done; it goes nowhere but into
// the result, and the result carries it only for a file that mode allows
// (see [v1alpha1.ContentSafe]). A file is shown when
//
//   - it is readable by every user (the "other read" permission) in both
//     generations, in the mode ContentSafe, since a file only some users can
//     read is where passwords and keys are kept; the mode ContentAll drops
//     this rule alone;
//   - it is not a file whose content holds what other kinds keep sealed
//     (the commands of crontabs and sudo rules, mount options, authorized
//     keys): those kinds show a hash in place of the text, and the file
//     would give it away; the mode ContentAll drops this rule too;
//   - the target does not exclude its content, now or when the generations
//     were read: the content of an excluded file is not stored, and when
//     the exclusion is newer than the generation that stored it, the target
//     still means it;
//   - it is text, and both contents are stored.
func (e *Engine) contentChanges(ctx context.Context, name string, mode v1alpha1.ContentMode, d *v1alpha1.ObjectDiff, a, b map[string]canonical.Digest) error {
	var excludes []string
	loaded := false
	for _, key := range d.Changed {
		path, ok := strings.CutPrefix(key, "File/")
		if !ok {
			continue
		}
		ra, err := e.readRecord(ctx, key, a[key])
		if err != nil {
			return err
		}
		rb, err := e.readRecord(ctx, key, b[key])
		if err != nil {
			return err
		}
		sa, sb := statusOf(ra), statusOf(rb)
		if sa[files.TypeField] != "file" || sb[files.TypeField] != "file" {
			continue
		}
		macA, okA := sa[files.SHA256MacField].(string)
		macB, okB := sb[files.SHA256MacField].(string)
		if !okA || !okB || macA == macB {
			// The content did not change, or one side has no content
			// to compare: the fields say what happened.
			continue
		}
		if !loaded {
			if excludes, err = e.contentExcludes(ctx, name); err != nil {
				return err
			}
			loaded = true
		}
		c, err := e.contentChange(ctx, mode, path, sa, sb, excludes)
		if err != nil {
			return fmt.Errorf("content of %s: %w", path, err)
		}
		if d.Content == nil {
			d.Content = map[string]v1alpha1.ContentChange{}
		}
		d.Content[key] = c
	}
	return nil
}

// contentExcludes returns the target's content exclusions as stored with
// its latest discover.
func (e *Engine) contentExcludes(ctx context.Context, name string) ([]string, error) {
	st, err := e.store.Target(ctx, name)
	if err != nil {
		return nil, err
	}
	spec, err := storedSpec(st)
	if err != nil {
		return nil, err
	}
	if spec.Spec.Discovery == nil {
		return nil, nil
	}
	return spec.Spec.Discovery.ContentExcludePaths, nil
}

// contentChange compares the content of one file in two records.
func (e *Engine) contentChange(ctx context.Context, mode v1alpha1.ContentMode, path string, sa, sb map[string]any, excludes []string) (v1alpha1.ContentChange, error) {
	notShown := func(reason string) (v1alpha1.ContentChange, error) {
		return v1alpha1.ContentChange{Reason: reason}, nil
	}
	if sa[files.ContentExcludedField] == true || sb[files.ContentExcludedField] == true || files.MatchPaths(excludes, path) {
		return notShown(v1alpha1.ContentNotShownExcluded)
	}
	if sa[files.BinaryField] == true || sb[files.BinaryField] == true {
		return notShown(v1alpha1.ContentNotShownBinary)
	}
	idA, okA, err := contentRef(sa)
	if err != nil {
		return v1alpha1.ContentChange{}, err
	}
	idB, okB, err := contentRef(sb)
	if err != nil {
		return v1alpha1.ContentChange{}, err
	}
	if !okA || !okB {
		return notShown(v1alpha1.ContentNotShownNotStored)
	}
	if mode != v1alpha1.ContentAll {
		if !worldReadable(sa) || !worldReadable(sb) {
			return notShown(v1alpha1.ContentNotShownRestricted)
		}
		if files.HoldsSecrets(path) {
			return notShown(v1alpha1.ContentNotShownSensitive)
		}
		if r := files.SecretName(path); r != "" {
			return secretChange(r), nil
		}
	}
	oldContent, err := e.store.Blob(ctx, idA)
	if errors.Is(err, store.ErrNotFound) {
		return notShown(v1alpha1.ContentNotShownNotStored)
	}
	if err != nil {
		return v1alpha1.ContentChange{}, err
	}
	defer clear(oldContent)
	newContent, err := e.store.Blob(ctx, idB)
	if errors.Is(err, store.ErrNotFound) {
		return notShown(v1alpha1.ContentNotShownNotStored)
	}
	if err != nil {
		return v1alpha1.ContentChange{}, err
	}
	defer clear(newContent)
	// The record says whether the content is text; the content itself has
	// the last word.
	if files.Binary(oldContent) || files.Binary(newContent) {
		return notShown(v1alpha1.ContentNotShownBinary)
	}
	if mode != v1alpha1.ContentAll {
		if r := secretInContent(oldContent, newContent); r != "" {
			return secretChange(r), nil
		}
	}
	r := linediff.Unified(oldContent, newContent, linediff.Options{MaxLines: contentDiffLines})
	return v1alpha1.ContentChange{Unified: r.Text, Added: r.Added, Removed: r.Removed, OmittedLines: r.Omitted}, nil
}

// secretChange is a content change not shown because the file looks like
// it holds secrets, by the rule named.
func secretChange(rule string) v1alpha1.ContentChange {
	return v1alpha1.ContentChange{Reason: v1alpha1.ContentNotShownSecret, SecretRule: rule}
}

// secretInContent returns the rule by which one of the contents looks
// like it holds secrets, or "": a secret removed is as secret as one
// added.
func secretInContent(contents ...[]byte) string {
	for _, c := range contents {
		if r := files.SecretContent(c); r != "" {
			return r
		}
	}
	return ""
}

// statusOf returns the status of a stored record.
func statusOf(rec map[string]any) map[string]any {
	st, _ := rec["status"].(map[string]any)
	return st
}

// contentRef returns the blob a File record's content is stored under;
// ok is false when the record has no stored content.
func contentRef(status map[string]any) (id crypto.KeyedHash, ok bool, err error) {
	c, _ := status[files.ContentField].(map[string]any)
	ref, _ := c["ref"].(string)
	text, found := strings.CutPrefix(ref, "blob:")
	if !found {
		return id, false, nil
	}
	id, err = crypto.ParseKeyedHash(text)
	if err != nil {
		return id, false, fmt.Errorf("%w: the content reference is not a blob hash: %w", store.ErrCorrupt, err)
	}
	return id, true, nil
}

// worldReadable reports whether the record's mode lets every user read
// the file. A record without a valid mode does not: nothing says anyone
// but its owner can.
func worldReadable(status map[string]any) bool {
	mode, _ := status["mode"].(string)
	bits, err := strconv.ParseUint(mode, 8, 32)
	return err == nil && bits&0o004 != 0
}
