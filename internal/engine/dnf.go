// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"context"
	"errors"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/dnfhistory"
)

// dnfHistoryLimit bounds each of the history database's two files: a
// history of many years stays well below it, and the engine holds the
// files in memory while it reads them.
const dnfHistoryLimit = 256 << 20

// readDnfHistory fills in the manual field of the Package objects that
// the kind could not read without dnf (the RHEL family): it fetches dnf's
// history database and its log over the session, as data that is never
// stored, and reads each package's reason from them engine-side, so dnf
// never runs on the host. It returns the history read, for attribution,
// or nil.
//
// A database that cannot be sent or read is an error of the pass; the
// packages then say why their field is unavailable.
func (p *pass) readDnfHistory(ctx context.Context, sess connector.Session, doc *discovery.Document) *dnfhistory.History {
	if !discovery.NeedsDnfHistory(doc) {
		return nil
	}
	h, reason := p.fetchDnfHistory(ctx, sess)
	discovery.ApplyDnfHistory(doc, h, reason)
	return h
}

// fetchDnfHistory fetches and opens the history database, or returns the
// reason it could not.
func (p *pass) fetchDnfHistory(ctx context.Context, sess connector.Session) (*dnfhistory.History, string) {
	const kind, path = discovery.PackageKind, discovery.DnfHistoryPath
	paths := discovery.DnfHistoryPaths
	script, err := discovery.DataScript(p.rec.ID, p.e.kinds.Helpers(), p.target.Connector.Timeouts.Command, paths)
	if err != nil {
		p.addError(kind, path, err.Error())
		return nil, discovery.ReasonDnfHistoryNotRead
	}
	var out bytes.Buffer
	res, err := sess.Run(ctx, connector.Request{
		Script: script, Sudo: p.sudo(), Stdout: &out,
		Timeout: p.target.Connector.Timeouts.WithDefaults().Pass,
	})
	var got *discovery.Data
	if err == nil {
		got, err = discovery.ReadData(ctx, &out, p.rec.ID, paths, dnfHistoryLimit)
	}
	if err == nil && (!got.Whole || res.ExitStatus != 0) {
		err = errors.New("the data script did not finish")
	}
	if err != nil {
		p.addError(kind, path, "the history database was not received: "+err.Error())
		return nil, discovery.ReasonDnfHistoryNotRead
	}
	defer func() {
		for _, b := range got.Files {
			clear(b)
		}
	}()
	failed := false
	for _, e := range got.Errors {
		switch {
		case e.Scope == discovery.DnfHistoryWAL && e.Message == discovery.DataNotFound:
			// No log: everything is in the main file.
		case e.Scope == path && e.Message == discovery.DataNotFound:
			return nil, discovery.ReasonNoDnfHistory
		default:
			failed = true
			p.addError(kind, e.Scope, e.Message)
		}
	}
	if failed {
		return nil, discovery.ReasonDnfHistoryNotRead
	}
	h, err := dnfhistory.Open(ctx, got.Files[path], got.Files[discovery.DnfHistoryWAL])
	if err != nil {
		p.addError(kind, path, err.Error())
		return nil, discovery.ReasonDnfHistoryNotRead
	}
	return h, ""
}
