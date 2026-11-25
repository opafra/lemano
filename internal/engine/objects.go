// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/crypto"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/files"
	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/wire"
)

// objectRecord is the stored form of one object: what was observed, with
// the version of the kind that read it. Records are content-addressed:
// the generation's objects map holds the hash of each.
type objectRecord struct {
	Kind        string         `json:"kind"`
	ID          string         `json:"id"`
	KindVersion string         `json:"kindVersion"`
	Status      map[string]any `json:"status"`
}

// seal returns what a sensitive value is stored as: the keyed hash of its
// SHA-256 under the store's hash key, the form a file's content has in its
// record (sha256Mac). It is deterministic, so an unchanged value leaves
// its record unchanged, and without the store's key it cannot be checked
// against a guess.
func (e *Engine) seal(value []byte) string {
	sum := sha256.Sum256(value)
	return e.store.BlobHash(sum[:]).String()
}

// keep stores the text of a sensitive field its kind keeps, under the keyed
// hash a record holds in its place. A text too long to keep, or one that
// looks like a secret, is not kept: a reader then says it was not.
func (e *Engine) keep(ctx context.Context, sealed string, text []byte) error {
	if files.SecretCommand(string(text)) != "" {
		return nil
	}
	if err := e.store.PutKept(ctx, sealed, text); err != nil && !errors.Is(err, store.ErrInvalid) {
		return err
	}
	return nil
}

// objectKey is an object's identity in a generation: "Kind/identity".
func objectKey(kind, id string) string { return kind + "/" + id }

// observation is what a whole pass recorded besides its facts.
type observation struct {
	objects  map[string]canonical.Digest
	volatile map[string]map[string]any
	coverage *discovery.Coverage
	content  v1alpha1.ContentStats
	// notRead lists the sources a kind could not read, whose objects are
	// kept from the latest generation.
	notRead []store.NotRead
}

// observe turns the objects of a discovery document into stored object
// records. For File objects it leaves out excluded paths, attaches parked
// copies to their files, and stores each file's content as an encrypted
// blob: content the store already holds is reused, and only the rest is
// fetched by a second script on the same session. Objects of a kind that
// failed in this pass are taken from the latest generation, so a failed
// read never looks like resources removed; so are the objects of a file
// or directory a kind that was read could not read (keepNotRead); a file
// that was listed and not read keeps the fields of its earlier record that
// describe its content (keepContent). A kind skipped because it
// needs root (a target that runs without root on purpose, where the kind
// could read nothing) keeps none: the host is never read for it in this
// mode, so objects carried over would be stale forever; the generation's
// coverage says the kind was skipped. A kind not supported on the host has
// none either, by definition.
//
// whole is false when the content could not be fetched; the caller then
// writes no generation.
func (p *pass) observe(ctx context.Context, sess connector.Session, doc *discovery.Document, latest *store.Generation) (obs *observation, whole bool, err error) {
	obs = &observation{
		objects:  map[string]canonical.Digest{},
		volatile: map[string]map[string]any{},
		coverage: doc.Coverage,
	}
	p.addedList = p.addedPaths(doc)
	p.noteMissingUsers(doc)
	objs := p.limitAdded(p.prepareFiles(doc.Objects))
	p.markAdded(objs)

	fetch, err := p.planContent(ctx, objs, latest)
	if err != nil {
		return nil, false, err
	}
	if len(fetch) > 0 {
		ok, err := p.fetchContent(ctx, sess, objs, fetch, &obs.content)
		if err != nil || !ok {
			return nil, false, err
		}
	}
	obs.content.Files += p.prefetchStats.Files
	obs.content.Bytes += p.prefetchStats.Bytes
	contentKept, err := p.keepContent(ctx, doc, objs, latest)
	if err != nil {
		return nil, false, err
	}
	flagsKept, err := p.keepPackageModified(ctx, doc, objs, latest)
	if err != nil {
		return nil, false, err
	}

	var (
		keys    []string
		records []any
	)
	for _, o := range objs {
		if doc.Coverage.Failed(o.Kind) {
			continue
		}
		k, ok := p.e.kinds.Get(o.Kind)
		if !ok {
			continue
		}
		stored, vol := k.SplitVolatile(o.Status)
		key := objectKey(o.Kind, o.ID)
		keys = append(keys, key)
		records = append(records, objectRecord{Kind: o.Kind, ID: o.ID, KindVersion: k.Version, Status: stored})
		if len(vol) > 0 {
			obs.volatile[key] = vol
		}
	}
	hashes, err := p.e.store.PutObjects(ctx, records)
	if err != nil {
		return nil, false, fmt.Errorf("store objects: %w", err)
	}
	for i, key := range keys {
		obs.objects[key] = hashes[i]
	}
	if latest != nil && doc.Coverage != nil {
		for key, h := range latest.Objects {
			kind, _, _ := strings.Cut(key, "/")
			if doc.Coverage.Failed(kind) {
				obs.objects[key] = h
			}
		}
	}
	if obs.notRead, err = p.keepNotRead(ctx, doc, latest, obs.objects); err != nil {
		return nil, false, err
	}
	unchecked, err := p.keepUnchecked(ctx, doc, latest, obs.objects)
	if err != nil {
		return nil, false, err
	}
	obs.notRead = mergeNotRead(mergeNotRead(obs.notRead, contentKept), mergeNotRead(flagsKept, unchecked))
	return obs, true, nil
}

// prepareFiles applies the target's exclusions and the shipped list to
// File objects, and attaches parked copies to the files they belong to.
// Other objects pass unchanged. Statuses are copied, never changed in
// place.
func (p *pass) prepareFiles(in []discovery.Object) []discovery.Object {
	ex := files.NewExcluder(p.target.Discovery.ExcludePaths)
	var paths []string
	kept := make([]discovery.Object, 0, len(in))
	for _, o := range in {
		if o.Kind == discovery.ContentKind {
			if ex.Excluded(o.ID) {
				continue
			}
			paths = append(paths, o.ID)
		}
		o.Status = maps.Clone(o.Status)
		if o.Kind == discovery.ContentKind {
			// What describes the stored content is the engine's to say,
			// never the host's.
			for _, f := range files.EngineFields {
				delete(o.Status, f)
			}
			// A file that holds credentials by its name is never read:
			// the host reports no hash for it, and none is kept if it
			// did.
			if o.Status[files.TypeField] == "file" && files.RefusedName(o.ID) != "" {
				delete(o.Status, files.SHA256Field)
				o.Status[files.CredentialsField] = true
			}
		}
		kept = append(kept, o)
	}
	drop, parked := files.FoldParked(paths)
	out := kept[:0]
	for _, o := range kept {
		if o.Kind == discovery.ContentKind {
			if drop[o.ID] {
				continue
			}
			if list := parked[o.ID]; len(list) > 0 {
				o.Status[files.ParkedCopiesField] = toAny(list)
			}
		}
		out = append(out, o)
	}
	return out
}

func toAny(list []string) []any {
	out := make([]any, len(list))
	for i, s := range list {
		out[i] = s
	}
	return out
}

// wantContent is a file whose content phase 2 fetches.
type wantContent struct {
	index  int
	digest [sha256.Size]byte
}

// planContent replaces the plain SHA-256 of each regular file with a
// keyed hash of it, marks files over the content limit, reuses content
// the latest generation already holds, and returns the files whose
// content must be fetched, by path.
func (p *pass) planContent(ctx context.Context, objs []discovery.Object, latest *store.Generation) (map[string]wantContent, error) {
	limit := p.target.Discovery.ContentLimit
	if limit <= 0 {
		limit = files.DefaultContentLimit
	}
	var known map[crypto.KeyedHash]map[string]any
	fetch := map[string]wantContent{}
	for i := range objs {
		o := &objs[i]
		if o.Kind != discovery.ContentKind {
			continue
		}
		hexSum, ok := o.Status[files.SHA256Field].(string)
		delete(o.Status, files.SHA256Field)
		if !ok || o.Status[files.TypeField] != "file" {
			continue
		}
		var digest [sha256.Size]byte
		if n, err := hex.Decode(digest[:], []byte(hexSum)); err != nil || n != sha256.Size || strings.ToLower(hexSum) != hexSum {
			p.addError(o.Kind, o.ID, "the reported SHA-256 is not 64 lowercase hexadecimal digits")
			continue
		}
		if p.sums == nil {
			p.sums = map[string]string{}
		}
		p.sums[o.ID] = hexSum
		mac := p.e.store.BlobHash(digest[:])
		o.Status[files.SHA256MacField] = mac.String()
		if files.MatchPaths(p.target.Discovery.ContentExcludePaths, o.ID) {
			// The target keeps this file's content out of the store: the
			// keyed hash still shows when it changes.
			o.Status[files.ContentExcludedField] = true
			continue
		}
		size, _ := o.Status[files.SizeField].(int64)
		if size > limit {
			o.Status[files.OversizeField] = true
			continue
		}
		if addedLimit := cmp.Or(p.target.Discovery.AddedFileLimit, files.DefaultAddedFileLimit); size > addedLimit && p.added(o.ID) && !defaultPlace(o.ID) {
			o.Status[files.OversizeField] = true
			p.addError(o.Kind, o.ID, fmt.Sprintf("%s of %d bytes for an added file", discovery.MessageOverLimit, addedLimit))
			continue
		}
		if known == nil {
			var err error
			if known, err = p.knownContent(ctx, latest); err != nil {
				return nil, err
			}
		}
		if c, ok := known[mac]; ok {
			maps.Copy(o.Status, c)
			continue
		}
		if c, ok := p.fetched[mac]; ok {
			maps.Copy(o.Status, c)
			continue
		}
		fetch[o.ID] = wantContent{index: i, digest: digest}
	}
	return fetch, nil
}

// knownContent maps the keyed SHA-256 of each file content the latest
// generation stores to the record fields that point to it.
func (p *pass) knownContent(ctx context.Context, latest *store.Generation) (map[crypto.KeyedHash]map[string]any, error) {
	out := map[crypto.KeyedHash]map[string]any{}
	if latest == nil {
		return out, nil
	}
	prefix := discovery.ContentKind + "/"
	for key, h := range latest.Objects {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		doc, err := p.e.store.Object(ctx, h)
		if err != nil {
			return nil, err
		}
		var rec struct {
			Status map[string]json.RawMessage `json:"status"`
		}
		if err := json.Unmarshal(doc, &rec); err != nil {
			return nil, fmt.Errorf("object %s: %w: %w", key, store.ErrCorrupt, err)
		}
		var macText string
		if json.Unmarshal(rec.Status[files.SHA256MacField], &macText) != nil {
			continue
		}
		mac, err := crypto.ParseKeyedHash(macText)
		if err != nil || rec.Status[files.ContentField] == nil {
			continue
		}
		var hash string
		var content map[string]any
		if json.Unmarshal(rec.Status[files.ContentHashField], &hash) != nil ||
			json.Unmarshal(rec.Status[files.ContentField], &content) != nil {
			continue
		}
		fields := map[string]any{files.ContentHashField: hash, files.ContentField: content}
		var binary bool
		if json.Unmarshal(rec.Status[files.BinaryField], &binary) == nil && binary {
			fields[files.BinaryField] = true
		}
		out[mac] = fields
	}
	return out, nil
}

// fetchContent runs the content script for the planned files, checks each
// file against the hash phase 1 reported, and stores it encrypted. ok is
// false when the script did not run to its end.
func (p *pass) fetchContent(ctx context.Context, sess connector.Session, objs []discovery.Object, fetch map[string]wantContent, stats *v1alpha1.ContentStats) (ok bool, err error) {
	paths := slices.Sorted(maps.Keys(fetch))
	limit := p.target.Discovery.ContentLimit
	if limit <= 0 {
		limit = files.DefaultContentLimit
	}
	script, err := discovery.ContentScript(p.rec.ID, p.e.kinds.Helpers(), p.target.Connector.Timeouts.Command, paths)
	if err != nil {
		return false, err
	}
	var out bytes.Buffer
	res, runErr := sess.Run(ctx, connector.Request{
		Script: script, Sudo: p.sudo(), Stdout: &out,
		Timeout: p.target.Connector.Timeouts.WithDefaults().Pass,
	})
	// When the pass time limit stops the script, the files received
	// whole until then are kept and the others are not read: the next
	// pass fetches only those.
	cut := runErr != nil && passTimedOut(runErr)
	if runErr != nil && !cut {
		p.addError("connector", "content", runErr.Error())
		return false, nil
	}
	want := make(map[string]int64, len(paths))
	for _, path := range paths {
		want[path] = limit
	}
	got := &discovery.Content{Files: map[string][]byte{}}
	if out.Len() > 0 || !cut {
		if got, err = discovery.ReadContent(ctx, &out, p.rec.ID, want, wire.Limits{}); err != nil {
			p.addError("wire", "content", err.Error())
			return false, nil
		}
	}
	for _, e := range got.Errors {
		if cut && (e.Kind == "wire" || e.Kind == "script") {
			continue
		}
		p.addError(e.Kind, e.Scope, e.Message)
	}
	if !cut && (!got.Whole || res.ExitStatus != 0) {
		p.addError("wire", "content", "the content script did not finish")
		return false, nil
	}
	failed := map[string]bool{}
	for _, e := range got.Errors {
		if e.Kind == discovery.ContentKind {
			failed[e.Scope] = true
		}
	}
	if cut {
		for _, path := range paths {
			if _, ok := got.Files[path]; !ok && !failed[path] {
				failed[path] = true
				p.addError(discovery.ContentKind, path, discovery.MessagePassTimeLimit)
				p.contentNotRead++
			}
		}
	}
	for _, path := range paths {
		w := fetch[path]
		o := &objs[w.index]
		content, received := got.Files[path]
		if received && failed[path] {
			// The host said the read failed or ran out of time after some
			// chunks: what arrived is cut short and is never stored.
			clear(content)
			continue
		}
		if !received && !failed[path] && w.digest == sha256.Sum256(nil) {
			// An empty file sends no chunk.
			content, received = []byte{}, true
		}
		if !received {
			if !failed[path] {
				p.addError(o.Kind, path, "content not received")
			}
			continue
		}
		if sum := sha256.Sum256(content); sum != w.digest {
			// Changed between the two scripts: the content just read is
			// the newer state, and the record follows it.
			p.addError(o.Kind, path, "the content changed during the pass")
			o.Status[files.SHA256MacField] = p.e.store.BlobHash(sum[:]).String()
			o.Status[files.SizeField] = int64(len(content))
			p.sums[path] = hex.EncodeToString(sum[:])
		}
		if r := files.RefusedContent(content); r != "" {
			// Credentials are never kept, nor a hash of them: the file
			// keeps its metadata alone.
			clear(content)
			delete(o.Status, files.SHA256MacField)
			delete(p.sums, path)
			o.Status[files.CredentialsField] = true
			p.addError(o.Kind, path, discovery.MessageCredentialContent)
			continue
		}
		if files.Binary(content) {
			o.Status[files.BinaryField] = true
		}
		id, err := p.e.store.PutBlob(ctx, content)
		clear(content)
		if err != nil {
			return false, fmt.Errorf("store the content of %s: %w", path, err)
		}
		o.Status[files.ContentHashField] = id.String()
		o.Status[files.ContentField] = map[string]any{"ref": "blob:" + id.String()}
		macText, _ := o.Status[files.SHA256MacField].(string)
		if mac, err := crypto.ParseKeyedHash(macText); err == nil {
			if p.fetched == nil {
				p.fetched = map[crypto.KeyedHash]map[string]any{}
			}
			c := map[string]any{files.ContentHashField: id.String(), files.ContentField: map[string]any{"ref": "blob:" + id.String()}}
			if o.Status[files.BinaryField] == true {
				c[files.BinaryField] = true
			}
			p.fetched[mac] = c
		}
		stats.Files++
		stats.Bytes += int64(len(content))
	}
	return true, nil
}
