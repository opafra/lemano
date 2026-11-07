// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/opafra/lemano/internal/integrations/ansible"
)

// RunImport runs the import of an Ansible inventory. It reads the
// environment of the process (the home directory and the current directory,
// which paths in the inventory are read against) and opens no store.
func RunImport(ctx context.Context, req ImportRequest) (*ImportResponse, error) {
	if req.Out == "" && req.Prune {
		return nil, usagef("a preview writes nothing, so there is nothing to prune: give the file to write")
	}
	if req.FromJSON != "" && (len(req.Inventories) > 0 || req.Limit != "" || len(req.VaultIDs)+len(req.VaultPasswordFiles) > 0) {
		return nil, usagef("a saved inventory is read as it is: give it without inventories, a limit and vault options")
	}
	home, _ := os.UserHomeDir() // empty when unknown: ~ paths are then skipped, with a reason
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("find the current directory: %w", err)
	}
	rep, err := ansible.Import(ctx, ansible.ImportOptions{
		Query: ansible.Query{Inventories: req.Inventories, Limit: req.Limit,
			VaultIDs: req.VaultIDs, VaultPasswordFiles: req.VaultPasswordFiles},
		FromJSON: req.FromJSON,
		Out:      req.Out,
		Prune:    req.Prune,
		Options:  ansible.Options{Home: home, Cwd: cwd},
		Now:      time.Now(),
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, &exitError{code: ExitInterrupted, msg: "import interrupted: nothing was written"}
		}
		return nil, err
	}
	return importResponse(rep), nil
}

func importResponse(r *ansible.Report) *ImportResponse {
	resp := &ImportResponse{
		Out: r.Out, Source: r.Source, Written: r.Written, Content: r.Content, Hosts: r.Hosts,
		Added: r.Added, Updated: r.Updated, Unchanged: r.Unchanged, Removed: r.Removed, Pruned: r.Pruned,
		Retained:  r.Retained,
		Renamed:   make([]ImportRename, len(r.Renamed)),
		Skipped:   make([]ImportSkip, len(r.Skipped)),
		Warnings:  make([]ImportWarning, len(r.Warnings)),
		BadGroups: make([]ImportBadGroup, len(r.BadGroups)),
		Unchecked: r.Unchecked,
	}
	resp.Referenced = make([]ImportReference, len(r.Referenced))
	for i, w := range r.Referenced {
		resp.Referenced[i] = ImportReference{Host: w.Host, Variable: w.Variable, Message: w.Message}
	}
	for i, n := range r.Renamed {
		resp.Renamed[i] = ImportRename{Inventory: n.Inventory, Name: n.Name, Reason: n.Reason, Label: n.Label}
	}
	for i, s := range r.Skipped {
		resp.Skipped[i] = ImportSkip{Host: s.Host, Name: s.Name, Reason: s.Reason, Kind: s.Kind}
	}
	for i, w := range r.Warnings {
		resp.Warnings[i] = ImportWarning{Host: w.Host, Variable: w.Variable, Message: w.Message}
	}
	for i, g := range r.BadGroups {
		resp.BadGroups[i] = ImportBadGroup{Group: g.Group, Reason: g.Reason, Hosts: g.Hosts}
	}
	return resp
}
