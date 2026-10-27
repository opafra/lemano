// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package client

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/ansibleinv"
)

// ImportAnsible runs the import of an Ansible inventory. It reads the
// environment of the process (the home directory and the current directory,
// which paths in the inventory are read against) and opens no store.
func (l *local) ImportAnsible(ctx context.Context, req v1alpha1.ImportAnsibleRequest) (*v1alpha1.ImportAnsibleResponse, error) {
	if req.Out == "" && req.Prune {
		return nil, &v1alpha1.Error{Reason: v1alpha1.ReasonInvalid, Message: "a preview writes nothing, so there is nothing to prune: give the file to write"}
	}
	if req.FromJSON != "" && (len(req.Inventories) > 0 || req.Limit != "") {
		return nil, &v1alpha1.Error{Reason: v1alpha1.ReasonInvalid, Message: "a saved inventory is read as it is: give it without inventories and a limit"}
	}
	home, _ := os.UserHomeDir() // empty when unknown: ~ paths are then skipped, with a reason
	cwd, err := os.Getwd()
	if err != nil {
		return nil, &v1alpha1.Error{Reason: v1alpha1.ReasonImportFailed, Message: fmt.Sprintf("find the current directory: %v", err)}
	}
	rep, err := ansibleinv.Import(ctx, ansibleinv.ImportOptions{
		Query:    ansibleinv.Query{Inventories: req.Inventories, Limit: req.Limit},
		FromJSON: req.FromJSON,
		Out:      req.Out,
		Prune:    req.Prune,
		Options:  ansibleinv.Options{Home: home, Cwd: cwd},
		Now:      time.Now(),
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, &v1alpha1.Error{Reason: v1alpha1.ReasonCanceled, Message: "import interrupted: nothing was written"}
		}
		return nil, &v1alpha1.Error{Reason: v1alpha1.ReasonImportFailed, Message: err.Error()}
	}
	return importResponse(rep), nil
}

func importResponse(r *ansibleinv.Report) *v1alpha1.ImportAnsibleResponse {
	resp := &v1alpha1.ImportAnsibleResponse{
		Out: r.Out, Source: r.Source, Written: r.Written, Content: r.Content, Hosts: r.Hosts,
		Added: r.Added, Updated: r.Updated, Unchanged: r.Unchanged, Removed: r.Removed, Pruned: r.Pruned,
		Retained:  r.Retained,
		Renamed:   make([]v1alpha1.ImportRename, len(r.Renamed)),
		Skipped:   make([]v1alpha1.ImportSkip, len(r.Skipped)),
		Warnings:  make([]v1alpha1.ImportWarning, len(r.Warnings)),
		BadGroups: make([]v1alpha1.ImportBadGroup, len(r.BadGroups)),
		Unchecked: r.Unchecked,
	}
	resp.Referenced = make([]v1alpha1.ImportReference, len(r.Referenced))
	for i, w := range r.Referenced {
		resp.Referenced[i] = v1alpha1.ImportReference{Host: w.Host, Variable: w.Variable, Message: w.Message}
	}
	for i, n := range r.Renamed {
		resp.Renamed[i] = v1alpha1.ImportRename{Inventory: n.Inventory, Name: n.Name, Reason: n.Reason, Label: n.Label}
	}
	for i, s := range r.Skipped {
		resp.Skipped[i] = v1alpha1.ImportSkip{Host: s.Host, Name: s.Name, Reason: s.Reason, Kind: s.Kind}
	}
	for i, w := range r.Warnings {
		resp.Warnings[i] = v1alpha1.ImportWarning{Host: w.Host, Variable: w.Variable, Message: w.Message}
	}
	for i, g := range r.BadGroups {
		resp.BadGroups[i] = v1alpha1.ImportBadGroup{Group: g.Group, Reason: g.Reason, Hosts: g.Hosts}
	}
	return resp
}
