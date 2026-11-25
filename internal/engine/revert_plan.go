// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/crypto"
	"github.com/opafra/lemano/internal/files"
	"github.com/opafra/lemano/internal/linediff"
	"github.com/opafra/lemano/internal/store"
)

// The kinds a revert writes in this version.
const (
	fileKind    = "File"
	sysctlKind  = "Sysctl"
	serviceKind = "Service"
)

// revertPlan is a plan with what the write step needs for each change
// it attempts, in the order of plan.Changes.
type revertPlan struct {
	api   *v1alpha1.RevertPlan
	steps []revertStep
	// files is, for each file the revert sends to the host, what the plan
	// digest holds of it, by the change's ID.
	files map[string]*digestFile
}

// revertStep is one change sent to the host. index is its place in the
// plan's changes.
type revertStep struct {
	index int
	// op is the record type: stepWrite, stepDelete, stepSysctl or
	// stepReload.
	op byte
	// path, key or unit: the object written.
	name string
	// For a write: the file's metadata as generation N recorded it, the
	// content's blob, and the validator. expected is the SHA-256 the
	// live file must still have, or expectAbsent.
	mode, owner, group string
	blob               crypto.KeyedHash
	validator          string
	expected           string
	// value is a kernel parameter's value.
	value string
}

// planInput is what a plan is made from.
type planInput struct {
	req v1alpha1.RevertRequest
	// n is generation N; live the objects the fresh pass observed and
	// sums the SHA-256 of each regular file it read.
	n      store.Generation
	live   map[string]canonical.Digest
	sums   map[string]string
	liveAt int64
	// notRead are the objects the pass kept without reading them.
	notRead map[string]bool
	// userOnly is set when the writes run as the login user, login.
	userOnly bool
	login    string
	excluded func(path string) bool
	// excludes are the target's content exclusions.
	excludes []string
	// skipSysctl leaves the kernel parameters out of a whole revert: the
	// pass did not read them.
	skipSysctl bool
}

// planRevert compares generation N with the live state, object by
// object, and returns the changes that put back N's files and kernel
// parameters.
func (e *Engine) planRevert(ctx context.Context, in planInput) (*revertPlan, error) {
	p := &revertPlan{api: &v1alpha1.RevertPlan{
		Target: in.n.Target, To: in.n.Seq, Live: in.liveAt, Privilege: "root", Changes: []v1alpha1.RevertChange{},
	}, files: map[string]*digestFile{}}
	if in.userOnly {
		p.api.Privilege = "user"
	}
	pl := &planner{e: e, in: in, plan: p, records: map[string]map[string]any{}}
	whole := len(in.req.Paths) == 0 && len(in.req.SysctlKeys) == 0
	p.api.Filtered = !whole

	var paths, keys []string
	if whole {
		paths = pl.differing(fileKind)
		if in.skipSysctl {
			p.api.KindsNotRead = []string{sysctlKind}
		} else {
			keys = pl.differing(sysctlKind)
		}
	} else {
		for _, raw := range in.req.Paths {
			if _, inN := in.n.Objects[objectKey(fileKind, raw)]; !inN {
				if _, inLive := in.live[objectKey(fileKind, raw)]; !inLive {
					return nil, notRevertableErr(in, raw, "a file")
				}
			}
			paths = append(paths, raw)
		}
		for _, key := range in.req.SysctlKeys {
			_, inN := in.n.Objects[objectKey(sysctlKind, key)]
			_, inLive := in.live[objectKey(sysctlKind, key)]
			if !inN && !inLive {
				return nil, notRevertableErr(in, key, "the kernel parameter")
			}
			keys = append(keys, key)
		}
	}

	// Kernel parameters first: the files that set them at boot are
	// reverted as files.
	var sysctls []v1alpha1.RevertChange
	sets := map[string][]string{}
	for _, key := range dedupe(keys) {
		c, sources, err := pl.sysctl(ctx, key)
		if err != nil {
			return nil, err
		}
		if c == nil {
			continue
		}
		sysctls = append(sysctls, *c)
		for _, s := range sources {
			sets[s] = append(sets[s], key)
			if !slices.Contains(paths, s) {
				paths = append(paths, s)
			}
		}
	}
	slices.Sort(paths)
	for _, fp := range dedupe(paths) {
		c, step, err := pl.file(ctx, fp)
		if err != nil {
			return nil, err
		}
		if c == nil {
			continue
		}
		c.SetsSysctl = sets[fp]
		pl.add(*c, step)
	}
	for _, c := range sysctls {
		var step *revertStep
		if c.Live != nil && c.Skip == "" {
			step = &revertStep{op: stepSysctl, name: strings.TrimPrefix(c.ID, sysctlKind+"/"), value: c.Live.To}
		}
		pl.add(c, step)
	}
	if err := pl.reloads(ctx); err != nil {
		return nil, err
	}
	pl.listenRestart()
	if err := pl.ufwReload(ctx); err != nil {
		return nil, err
	}
	if err := pl.usedBy(ctx); err != nil {
		return nil, err
	}
	nr, err := pl.notReverted()
	if err != nil {
		return nil, err
	}
	p.api.NotReverted = nr
	return p, nil
}

// notRevertableErr explains why a path or key named in a request cannot be
// reverted. This command reverts files and kernel parameters only: when
// the name is that of an object of another kind, the answer names the
// kind; in every case it says what the command covers.
func notRevertableErr(in planInput, name, what string) error {
	var kinds []string
	for _, objs := range []map[string]canonical.Digest{in.n.Objects, in.live} {
		for key := range objs {
			kind, id, _ := strings.Cut(key, "/")
			if id == name && kind != fileKind && kind != sysctlKind && !slices.Contains(kinds, kind) {
				kinds = append(kinds, kind)
			}
		}
	}
	slices.Sort(kinds)
	const covers = "this command reverts files and kernel parameters only; " +
		"packages, users, groups, services, firewall rules and mounts are not reverted"
	if len(kinds) > 0 {
		return invalidf("%s is a %s object, not %s: %s", name, strings.Join(kinds, " or "), what, covers)
	}
	return invalidf("neither generation %d nor the live host has %s %s that Lemano reads; %s",
		in.n.Seq, what, name, covers)
}

// planner holds what planning reads, records by object hash included.
type planner struct {
	e       *Engine
	in      planInput
	plan    *revertPlan
	records map[string]map[string]any
}

func (pl *planner) add(c v1alpha1.RevertChange, step *revertStep) {
	pl.plan.api.Changes = append(pl.plan.api.Changes, c)
	if step != nil {
		step.index = len(pl.plan.api.Changes) - 1
		pl.plan.steps = append(pl.plan.steps, *step)
	}
}

// status returns the status of an object in a generation's objects, nil
// when it has none.
func (pl *planner) status(ctx context.Context, objs map[string]canonical.Digest, key string) (map[string]any, error) {
	h, ok := objs[key]
	if !ok {
		return nil, nil
	}
	if rec, ok := pl.records[h.String()]; ok {
		return statusOf(rec), nil
	}
	rec, err := pl.e.readRecord(ctx, key, h)
	if err != nil {
		return nil, err
	}
	pl.records[h.String()] = rec
	return statusOf(rec), nil
}

// differing lists the identities of kind's objects whose records differ
// between generation N and the live state, sorted.
func (pl *planner) differing(kind string) []string {
	prefix := kind + "/"
	var out []string
	for key := range joinKeys(pl.in.n.Objects, pl.in.live) {
		id, ok := strings.CutPrefix(key, prefix)
		if ok && pl.in.n.Objects[key] != pl.in.live[key] {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

func joinKeys(a, b map[string]canonical.Digest) map[string]bool {
	out := map[string]bool{}
	for k := range a {
		out[k] = true
	}
	for k := range b {
		out[k] = true
	}
	return out
}

func dedupe(s []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, v := range s {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// regular returns the status of a regular file, nil for an absent file
// (none, or one a package lists that is missing). notRegular is set for
// a directory or a link.
func regular(st map[string]any) (out map[string]any, notRegular bool) {
	if st == nil {
		return nil, false
	}
	switch st[files.TypeField] {
	case "file":
		return st, false
	case "missing":
		return nil, false
	}
	return nil, true
}

func str(st map[string]any, field string) string {
	s, _ := st[field].(string)
	return s
}

// sameFile reports whether two regular files have the same content,
// owner, group and mode: what a revert writes.
func sameFile(a, b map[string]any) bool {
	for _, f := range []string{files.SHA256MacField, "owner", "group", "mode"} {
		if str(a, f) != str(b, f) {
			return false
		}
	}
	return true
}

// file plans the revert of one file; nil when there is nothing to do.
func (pl *planner) file(ctx context.Context, fp string) (*v1alpha1.RevertChange, *revertStep, error) {
	key := objectKey(fileKind, fp)
	nRaw, err := pl.status(ctx, pl.in.n.Objects, key)
	if err != nil {
		return nil, nil, err
	}
	lRaw, err := pl.status(ctx, pl.in.live, key)
	if err != nil {
		return nil, nil, err
	}
	nSt, nOther := regular(nRaw)
	lSt, lOther := regular(lRaw)
	c := &v1alpha1.RevertChange{ID: key, Validator: validatorFor(fp), Access: accessFile(fp)}
	switch {
	case nSt == nil && lSt == nil && !nOther && !lOther:
		return nil, nil, nil
	case nSt == nil && !nOther:
		c.Op = v1alpha1.OpDelete
	case lSt == nil && !lOther:
		c.Op = v1alpha1.OpCreate
	default:
		c.Op = v1alpha1.OpUpdate
	}
	if c.Op == v1alpha1.OpDelete {
		c.Validator = ""
	}
	sum, read := pl.in.sums[fp]
	skip := func(reason string) (*v1alpha1.RevertChange, *revertStep, error) {
		c.Skip = reason
		return c, nil, nil
	}
	switch {
	case nOther || lOther:
		if nRaw != nil && lRaw != nil && pl.in.n.Objects[key] == pl.in.live[key] {
			return nil, nil, nil
		}
		return skip(v1alpha1.SkipNotRegular)
	case c.Op == v1alpha1.OpUpdate && sameFile(nSt, lSt):
		return nil, nil, nil
	case pl.in.excluded(fp):
		return skip(v1alpha1.SkipExcluded)
	}
	if c.Op != v1alpha1.OpDelete {
		c.ContentChanged = lSt == nil || str(nSt, files.SHA256MacField) != str(lSt, files.SHA256MacField)
		c.Fields = metadataChanges(lSt, nSt)
		if pl.in.req.Content != v1alpha1.ContentNone && c.ContentChanged {
			cc, err := pl.e.revertContent(ctx, pl.in.req.Content, fp, lSt, nSt, pl.in.excludes)
			if err != nil {
				return nil, nil, fmt.Errorf("content of %s: %w", fp, err)
			}
			c.Content = &cc
		}
	}
	if c.Op != v1alpha1.OpCreate && (!read || pl.in.notRead[key]) {
		return skip(v1alpha1.SkipNotRead)
	}
	if c.Op == v1alpha1.OpDelete && !pl.in.req.DeleteAdded {
		return skip(v1alpha1.SkipAdded)
	}
	if pl.in.userOnly {
		for _, st := range []map[string]any{nSt, lSt} {
			if st != nil && str(st, "owner") != pl.in.login {
				return skip(v1alpha1.SkipNeedsRoot)
			}
		}
	}
	step := &revertStep{name: fp, expected: expectAbsent}
	if c.Op != v1alpha1.OpCreate {
		step.expected = sum
	}
	if c.Op == v1alpha1.OpDelete {
		step.op = stepDelete
		pl.plan.files[key] = &digestFile{Before: digestStateOf(lSt)}
		return c, step, nil
	}
	blob, ok, err := pl.contentOf(ctx, nSt, lSt)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return skip(v1alpha1.SkipNotStored)
	}
	step.op = stepWrite
	step.blob = blob
	step.mode, step.owner, step.group = str(nSt, "mode"), str(nSt, "owner"), str(nSt, "group")
	step.validator = c.Validator
	if !validMode(step.mode) || !validAccount(step.owner) || !validAccount(step.group) {
		return skip(v1alpha1.SkipNotStored)
	}
	pl.plan.files[key] = &digestFile{Before: digestStateOf(lSt), After: digestStateOf(nSt), Blob: blob.String()}
	return c, step, nil
}

// contentOf returns the blob that holds generation N's content of a
// file: N's own, or the live one when the content is the same.
func (pl *planner) contentOf(ctx context.Context, nSt, lSt map[string]any) (crypto.KeyedHash, bool, error) {
	if nSt[files.ContentExcludedField] == true || nSt[files.OversizeField] == true {
		return crypto.KeyedHash{}, false, nil
	}
	candidates := []map[string]any{nSt}
	if lSt != nil && str(lSt, files.SHA256MacField) == str(nSt, files.SHA256MacField) {
		candidates = append(candidates, lSt)
	}
	for _, st := range candidates {
		id, ok, err := contentRef(st)
		if err != nil {
			return crypto.KeyedHash{}, false, err
		}
		if !ok {
			continue
		}
		has, err := pl.e.store.HasBlob(ctx, id)
		if err != nil {
			return crypto.KeyedHash{}, false, err
		}
		if has {
			return id, true, nil
		}
	}
	return crypto.KeyedHash{}, false, nil
}

// metadataChanges lists the owner, group and mode that a revert changes,
// from the live file's to generation N's; for a file to create, N's as
// added fields.
func metadataChanges(live, n map[string]any) []v1alpha1.FieldChange {
	var out []v1alpha1.FieldChange
	for _, f := range []string{"owner", "group", "mode"} {
		to := str(n, f)
		switch {
		case live == nil:
			out = append(out, v1alpha1.FieldChange{Path: "/status/" + f, Op: v1alpha1.FieldAdd, To: jsonString(to)})
		case str(live, f) != to:
			out = append(out, v1alpha1.FieldChange{Path: "/status/" + f, Op: v1alpha1.FieldReplace, From: jsonString(str(live, f)), To: jsonString(to)})
		}
	}
	return out
}

func jsonString(s string) []byte {
	b, _ := canonical.Marshal(s)
	return b
}

// revertContent is the change of a file's content in the revert's
// direction, from the live content (nil for a file to create) to
// generation N's, under the rules of a diff (contentChange).
func (e *Engine) revertContent(ctx context.Context, mode v1alpha1.ContentMode, fp string, live, n map[string]any, excludes []string) (v1alpha1.ContentChange, error) {
	if live != nil {
		return e.contentChange(ctx, mode, fp, live, n, excludes)
	}
	notShown := func(reason string) (v1alpha1.ContentChange, error) {
		return v1alpha1.ContentChange{Reason: reason}, nil
	}
	if n[files.ContentExcludedField] == true || files.MatchPaths(excludes, fp) {
		return notShown(v1alpha1.ContentNotShownExcluded)
	}
	if n[files.BinaryField] == true {
		return notShown(v1alpha1.ContentNotShownBinary)
	}
	id, ok, err := contentRef(n)
	if err != nil {
		return v1alpha1.ContentChange{}, err
	}
	if !ok {
		return notShown(v1alpha1.ContentNotShownNotStored)
	}
	if mode != v1alpha1.ContentAll {
		if !worldReadable(n) {
			return notShown(v1alpha1.ContentNotShownRestricted)
		}
		if files.HoldsSecrets(fp) {
			return notShown(v1alpha1.ContentNotShownSensitive)
		}
		if r := files.SecretName(fp); r != "" {
			return secretChange(r), nil
		}
	}
	content, err := e.store.Blob(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return notShown(v1alpha1.ContentNotShownNotStored)
	}
	if err != nil {
		return v1alpha1.ContentChange{}, err
	}
	defer clear(content)
	if files.Binary(content) {
		return notShown(v1alpha1.ContentNotShownBinary)
	}
	if mode != v1alpha1.ContentAll {
		if r := secretInContent(content); r != "" {
			return secretChange(r), nil
		}
	}
	r := linediff.Unified(nil, content, linediff.Options{MaxLines: contentDiffLines})
	return v1alpha1.ContentChange{Unified: r.Text, Added: r.Added, Removed: r.Removed, OmittedLines: r.Omitted}, nil
}

// sysctl plans the revert of one kernel parameter's live value, and
// returns the files that set it at boot in generation N or now, which
// are reverted as files. The change is nil when nothing differs.
func (pl *planner) sysctl(ctx context.Context, key string) (*v1alpha1.RevertChange, []string, error) {
	id := objectKey(sysctlKind, key)
	nSt, err := pl.status(ctx, pl.in.n.Objects, id)
	if err != nil {
		return nil, nil, err
	}
	lSt, err := pl.status(ctx, pl.in.live, id)
	if err != nil {
		return nil, nil, err
	}
	c := &v1alpha1.RevertChange{ID: id, Op: v1alpha1.OpUpdate}
	nLive, nHas := nSt["live"].(string)
	lLive, lHas := lSt["live"].(string)
	if nLive != lLive || nHas != lHas {
		c.Live = &v1alpha1.ValueChange{From: lLive, To: nLive}
		switch {
		case !nHas || !lHas || strings.TrimSpace(nLive) == "" || strings.ContainsAny(nLive, "\n\r\x00"):
			c.Skip = v1alpha1.SkipNoValue
		case !validSysctlKey(key):
			// A glob written in a file, not a parameter.
			c.Skip = v1alpha1.SkipNoValue
		case pl.in.userOnly:
			c.Skip = v1alpha1.SkipNeedsRoot
		}
		// The kernel prints the numbers of one value separated by tabs;
		// sysctl -w takes them separated by spaces.
		c.Live.To = strings.ReplaceAll(c.Live.To, "\t", " ")
	}
	if p, l := str(nSt, "persisted"), str(lSt, "persisted"); p != l {
		c.Persisted = &v1alpha1.ValueChange{From: l, To: p}
	}
	var sources []string
	for _, st := range []map[string]any{nSt, lSt} {
		list, _ := st["sources"].([]any)
		for _, s := range list {
			m, _ := s.(map[string]any)
			if f := str(m, "file"); f != "" && !slices.Contains(sources, f) {
				sources = append(sources, f)
			}
		}
	}
	slices.Sort(sources)
	var tracked []string
	for _, s := range sources {
		key := objectKey(fileKind, s)
		_, inN := pl.in.n.Objects[key]
		_, inLive := pl.in.live[key]
		if inN || inLive {
			tracked = append(tracked, s)
		} else {
			c.SourcesNotKept = append(c.SourcesNotKept, s)
		}
	}
	c.Sources = tracked
	if c.Live == nil && c.Persisted == nil {
		return nil, tracked, nil
	}
	return c, tracked, nil
}

// reloads adds the services to reload, each resolved to the unit the
// host has, from the Service objects the fresh pass read.
func (pl *planner) reloads(ctx context.Context) error {
	if len(pl.in.req.Reloads) == 0 {
		return nil
	}
	known := false
	for key := range pl.in.live {
		if strings.HasPrefix(key, serviceKind+"/") {
			known = true
			break
		}
	}
	if !known {
		return invalidf("--reload needs the host's services, and the fresh pass read none (no systemd, or the Service kind failed)")
	}
	for _, raw := range pl.in.req.Reloads {
		name, err := pl.unit(raw)
		if err != nil {
			return err
		}
		id := objectKey(serviceKind, name)
		if slices.ContainsFunc(pl.plan.api.Changes, func(c v1alpha1.RevertChange) bool { return c.ID == id }) {
			continue
		}
		c := v1alpha1.RevertChange{ID: id, Op: v1alpha1.OpReload}
		if pl.in.userOnly {
			c.Skip = v1alpha1.SkipNeedsRoot
			pl.add(c, nil)
			continue
		}
		pl.add(c, &revertStep{op: stepReload, name: name + ".service"})
	}
	_ = ctx
	return nil
}

// unit resolves a service name given to --reload: the unit itself when
// the host has it, else sshd's other name (ssh on the Debian family,
// sshd on the RHEL family).
func (pl *planner) unit(raw string) (string, error) {
	name := strings.TrimSuffix(raw, ".service")
	if name == "" || strings.ContainsFunc(name, func(r rune) bool {
		return !nameRune(r, "@._:-")
	}) {
		return "", invalidf("--reload %q is not a service name", raw)
	}
	has := func(n string) bool {
		_, ok := pl.in.live[objectKey(serviceKind, n)]
		return ok
	}
	if has(name) {
		return name, nil
	}
	alias := map[string]string{"sshd": "ssh", "ssh": "sshd"}[name]
	if alias != "" && has(alias) {
		return alias, nil
	}
	return "", invalidf("--reload %s: the host has no such service (none was read by the fresh pass)", raw)
}

// usedBy names, for each file, the services that probably read it: a
// unit file or drop-in, and sshd's configuration.
func (pl *planner) usedBy(ctx context.Context) error {
	var services []string
	for key := range pl.in.live {
		if name, ok := strings.CutPrefix(key, serviceKind+"/"); ok {
			services = append(services, name)
		}
	}
	slices.Sort(services)
	for i := range pl.plan.api.Changes {
		c := &pl.plan.api.Changes[i]
		fp, ok := strings.CutPrefix(c.ID, fileKind+"/")
		if !ok {
			continue
		}
		var users []string
		for _, s := range services {
			st, err := pl.status(ctx, pl.in.live, objectKey(serviceKind, s))
			if err != nil {
				return err
			}
			drop, _ := st["dropIns"].([]any)
			uses := str(st, "fragmentPath") == fp || slices.ContainsFunc(drop, func(d any) bool { return d == fp })
			if !uses && sshdConfig(fp) && (s == "ssh" || s == "sshd") {
				uses = true
			}
			if uses {
				users = append(users, s)
			}
		}
		c.UsedBy = users
	}
	return nil
}

// notReverted counts the objects of the other kinds that differ.
func (pl *planner) notReverted() ([]v1alpha1.KindNotReverted, error) {
	byKind := map[string]*v1alpha1.KindNotReverted{}
	for key := range joinKeys(pl.in.n.Objects, pl.in.live) {
		kind, _, _ := strings.Cut(key, "/")
		if kind == fileKind || kind == sysctlKind || slices.Contains(pl.plan.api.KindsNotRead, kind) {
			continue
		}
		a, inN := pl.in.n.Objects[key]
		b, inLive := pl.in.live[key]
		if inN && inLive && a == b {
			continue
		}
		k := byKind[kind]
		if k == nil {
			k = &v1alpha1.KindNotReverted{Kind: kind}
			byKind[kind] = k
		}
		switch {
		case !inN:
			k.Added++
		case !inLive:
			k.Removed++
		default:
			k.Changed++
		}
	}
	var out []v1alpha1.KindNotReverted
	for _, kind := range slices.Sorted(maps.Keys(byKind)) {
		out = append(out, *byKind[kind])
	}
	return out, nil
}

// validMode reports whether m is a mode as the File kind records it:
// four octal digits.
func validMode(m string) bool {
	if len(m) != 4 {
		return false
	}
	for _, r := range m {
		if r < '0' || r > '7' {
			return false
		}
	}
	return true
}

// validAccount reports whether s is an owner or group the write step
// accepts: a plain name or number.
func validAccount(s string) bool {
	if s == "" || len(s) > 64 || s[0] == '-' {
		return false
	}
	for _, r := range s {
		if !nameRune(r, "_.-") {
			return false
		}
	}
	return true
}

// nameRune reports whether r is an ASCII letter or digit, or one of extra.
func nameRune(r rune, extra string) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(extra, r)
}

// validSysctlKey reports whether key names one kernel parameter: letters,
// digits, '_', '.', '/' and '-', not starting with a separator.
func validSysctlKey(key string) bool {
	if key == "" || len(key) > 256 || strings.ContainsRune("./-", rune(key[0])) {
		return false
	}
	for _, r := range key {
		if !nameRune(r, "_./-") {
			return false
		}
	}
	return true
}

// sshdConfig reports whether p is sshd's configuration or one of its
// drop-ins.
func sshdConfig(p string) bool {
	return p == "/etc/ssh/sshd_config" || strings.HasPrefix(p, "/etc/ssh/sshd_config.d/")
}

// validatorFor names the check the host runs on a new file before it
// replaces the live one, "" for none.
func validatorFor(p string) string {
	switch {
	case sshdConfig(p):
		return validatorSSHD
	case p == "/etc/sudoers" || strings.HasPrefix(p, "/etc/sudoers.d/"):
		return validatorSudoers
	}
	return ""
}

// accessFile reports whether p controls who can reach the host or what
// they may do there: a mistake in it can lock the operator out, so a
// revert that writes it runs as a trial unless told otherwise.
func accessFile(p string) bool {
	dirs := []string{
		"/etc/ssh/sshd_config.d/", "/etc/sudoers.d/", "/etc/pam.d/", "/etc/security/",
		"/etc/ufw/", "/etc/firewalld/", "/etc/iptables/", "/etc/nftables/", "/etc/nftables.d/",
	}
	for _, d := range dirs {
		if strings.HasPrefix(p, d) {
			return true
		}
	}
	switch p {
	case "/etc/ssh/sshd_config", "/etc/sudoers", "/etc/nftables.conf", "/etc/sysconfig/nftables.conf",
		"/etc/sysconfig/iptables", "/etc/sysconfig/ip6tables", "/etc/default/ufw",
		"/etc/passwd", "/etc/shadow", "/etc/group", "/etc/gshadow", "/etc/nsswitch.conf",
		"/etc/hosts.allow", "/etc/hosts.deny":
		return true
	}
	if files.SSHListenFile(p) {
		return true
	}
	base := path.Base(p)
	return base == "authorized_keys" || base == "authorized_keys2"
}

// sshListenNote is said in the plan for the restart of the SSH server.
const sshListenNote = "restarts the SSH server because a file that decides where it listens is reverted; if the port changes, the fresh login on the target's port fails and the change is undone, otherwise change the target's port afterwards"

// listenRestart adds (for the socket and unit files; the configuration
// is reloaded only when asked) the restart of the SSH server when
// the plan writes or deletes a file that decides where it listens
// (its socket, its unit): a plain reload does not move a socket. It
// runs as part of the same write step, so a trial covers it.
func (pl *planner) listenRestart() {
	touched := false
	for _, st := range pl.plan.steps {
		if (st.op == stepWrite || st.op == stepDelete) && files.SSHListenFile(st.name) && !files.SSHConfigFile(st.name) {
			touched = true
		}
	}
	if !touched {
		return
	}
	name := ""
	for _, n := range []string{"ssh", "sshd"} {
		if _, ok := pl.in.live[objectKey(serviceKind, n)]; ok {
			name = n
			break
		}
	}
	if name == "" {
		return
	}
	id := objectKey(serviceKind, name)
	for i, c := range pl.plan.api.Changes {
		if c.ID == id {
			pl.plan.api.Changes[i].Note = sshListenNote
			return
		}
	}
	c := v1alpha1.RevertChange{ID: id, Op: v1alpha1.OpReload, Note: sshListenNote}
	if pl.in.userOnly {
		c.Skip = v1alpha1.SkipNeedsRoot
		pl.add(c, nil)
		return
	}
	pl.add(c, &revertStep{op: stepReload, name: name + ".service"})
}
