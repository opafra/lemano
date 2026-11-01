// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"fmt"
	"slices"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/files"
)

// planDigestLabel separates a plan digest from the keyed hash of a file's
// content, which uses the same key.
const planDigestLabel = "lemano revert plan 1\n"

// digestFile is what a revert does to one file, for the plan digest: the
// file as the host has it now and as generation N recorded it. Contents
// are their keyed hashes (sha256Mac), never the bytes or a plain hash.
type digestFile struct {
	// Before is nil for a file the host does not have, After for a file
	// to delete.
	Before *digestState `json:"before,omitempty"`
	After  *digestState `json:"after,omitempty"`
	// Blob is the stored content the write step sends.
	Blob string `json:"blob,omitempty"`
}

type digestState struct {
	Content string `json:"content"`
	Owner   string `json:"owner"`
	Group   string `json:"group"`
	Mode    string `json:"mode"`
}

func digestStateOf(st map[string]any) *digestState {
	if st == nil {
		return nil
	}
	return &digestState{
		Content: str(st, files.SHA256MacField), Owner: str(st, "owner"), Group: str(st, "group"), Mode: str(st, "mode"),
	}
}

// digestChange is one change the revert sends to the host. A change it
// lists but does not send (skipped, or a kernel parameter whose live value
// already matches) does nothing, so it is not in the digest: an object
// that appears on the host and is kept as it is leaves the digest alone.
type digestChange struct {
	ID string `json:"id"`
	Op string `json:"op"`
	// File changes.
	File      *digestFile `json:"file,omitempty"`
	Validator string      `json:"validator,omitempty"`
	// Kernel parameters: the live value set, and the files that set it at
	// boot, which are File changes of their own.
	Live      *v1alpha1.ValueChange `json:"live,omitempty"`
	Persisted *v1alpha1.ValueChange `json:"persisted,omitempty"`
	Sources   []string              `json:"sources,omitempty"`
}

// digestTrial is the trial the revert runs.
type digestTrial struct {
	Window string `json:"window"`
	Asked  bool   `json:"asked"`
}

// digestDoc is the canonical form of what a revert does. It leaves out
// everything that moves when something else changes on the host: times,
// pass IDs, the live generation number, the kinds that are not reverted,
// the services that read a file, the text of a content diff (a function
// of the hashes it holds), and how much content the request asked to see.
type digestDoc struct {
	Target      string         `json:"target"`
	TargetUID   string         `json:"targetUid"`
	To          int64          `json:"to"`
	Privilege   string         `json:"privilege"`
	DeleteAdded bool           `json:"deleteAdded"`
	Trial       *digestTrial   `json:"trial,omitempty"`
	Changes     []digestChange `json:"changes"`
}

// planDigestInput returns the canonical bytes of the plan's digest.
func planDigestInput(p *revertPlan, targetUID string, deleteAdded bool) ([]byte, error) {
	d := digestDoc{
		Target: p.api.Target, TargetUID: targetUID, To: p.api.To, Privilege: p.api.Privilege,
		DeleteAdded: deleteAdded, Changes: []digestChange{},
	}
	if t := p.api.Trial; t != nil {
		d.Trial = &digestTrial{Window: t.Window, Asked: t.Asked}
	}
	for _, c := range p.api.Changes {
		if !c.Attempted() {
			continue
		}
		d.Changes = append(d.Changes, digestChange{
			ID: c.ID, Op: c.Op, Validator: c.Validator, File: p.files[c.ID],
			Live: c.Live, Persisted: c.Persisted, Sources: c.Sources,
		})
	}
	// Request order of paths and keys must not matter.
	slices.SortFunc(d.Changes, func(a, b digestChange) int {
		switch {
		case a.ID < b.ID:
			return -1
		case a.ID > b.ID:
			return 1
		}
		return 0
	})
	raw, err := canonical.Marshal(d)
	if err != nil {
		return nil, fmt.Errorf("plan digest: %w", err)
	}
	return append([]byte(planDigestLabel), raw...), nil
}

// planDigest is the plan's digest: the keyed hash of its canonical form
// under the store's hash key.
func (e *Engine) planDigest(p *revertPlan, targetUID string, deleteAdded bool) (string, error) {
	in, err := planDigestInput(p, targetUID, deleteAdded)
	if err != nil {
		return "", err
	}
	return e.store.BlobHash(in).String(), nil
}
