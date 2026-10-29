// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/targets"
)

// The package check of a pass. The package manager's full check reads
// every file of every package: it runs on a target's first ordinary
// pass, then once per spec.discovery.packageCheckInterval, and when the
// request asks for it, never in a pass taken around another tool's run.
// Every other pass compares the metadata of the package files (size,
// modification and change times, inode, mode, owner, group) with the
// table the previous pass kept in the store, and checks against the
// package database only the files that differ, those that appeared or
// disappeared, those it found changed before, and those that changed so
// close to the previous listing that a later change could have kept the
// same times (racy entries).
const (
	// packageFilesLimit bounds the listing a host sends, uncompressed.
	packageFilesLimit = 128 << 20
	// racyWindow is how close to the listing a time must be for its entry
	// to be checked again: file times are taken from a clock coarser than
	// their nanoseconds, so a change right after the listing may leave
	// them as they were.
	racyWindow = time.Second
)

// packageTable is the metadata of the files a target's packages own.
type packageTable struct {
	// scanned is the host's time when the listing started, in seconds
	// with their fraction, as the host printed it.
	scanned string
	adapter string
	// entries holds each path's metadata: type, size, modification and
	// change times, inode, mode, owner and group, separated by spaces;
	// "-" for a path a package owns that does not exist.
	entries map[string]string
	// flagged are the paths the latest check found changed or missing.
	flagged map[string]bool
}

const absentEntry = "-"

// parsePackageListing reads the package files script's listing.
func parsePackageListing(b []byte) (*packageTable, error) {
	t := &packageTable{entries: map[string]string{}, flagged: map[string]bool{}}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		tag, rest, _ := strings.Cut(line, "\t")
		switch tag {
		case "T":
			t.scanned = rest
		case "A":
			t.adapter = rest
		case "S":
			f := strings.SplitN(rest, "\t", 9)
			if len(f) != 9 || !discovery.ValidPath(f[8]) {
				continue
			}
			t.entries[f[8]] = strings.Join(f[:8], " ")
		case "X":
			if discovery.ValidPath(rest) {
				t.entries[rest] = absentEntry
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if t.adapter == "" || t.scanned == "" {
		return nil, errors.New("the package files listing has no header")
	}
	return t, nil
}

// encode returns the table as the store keeps it, compressed.
func (t *packageTable) encode() ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	// A bufio.Writer keeps its first error, which Flush returns.
	w := bufio.NewWriter(zw)
	_, _ = fmt.Fprintf(w, "T\t%s\nA\t%s\n", t.scanned, t.adapter)
	for _, p := range slices.Sorted(maps.Keys(t.flagged)) {
		_, _ = fmt.Fprintf(w, "F\t%s\n", p)
	}
	for _, p := range slices.Sorted(maps.Keys(t.entries)) {
		_, _ = fmt.Fprintf(w, "E\t%s\t%s\n", t.entries[p], p)
	}
	if err := w.Flush(); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// decodePackageTable reads a table encode wrote.
func decodePackageTable(b []byte) (*packageTable, error) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("package files table: %w: %w", store.ErrCorrupt, err)
	}
	plain, err := io.ReadAll(io.LimitReader(zr, packageFilesLimit+1))
	if err != nil || len(plain) > packageFilesLimit {
		return nil, fmt.Errorf("package files table: %w", store.ErrCorrupt)
	}
	t := &packageTable{entries: map[string]string{}, flagged: map[string]bool{}}
	for line := range strings.SplitSeq(string(plain), "\n") {
		tag, rest, _ := strings.Cut(line, "\t")
		switch tag {
		case "T":
			t.scanned = rest
		case "A":
			t.adapter = rest
		case "F":
			t.flagged[rest] = true
		case "E":
			meta, path, ok := strings.Cut(rest, "\t")
			if ok {
				t.entries[path] = meta
			}
		}
	}
	return t, nil
}

// parseHostTime reads seconds with their fraction ("1700000000.123456789")
// as nanoseconds since the epoch.
func parseHostTime(s string) (int64, bool) {
	sec, frac, _ := strings.Cut(s, ".")
	n, err := strconv.ParseInt(sec, 10, 64)
	if err != nil {
		return 0, false
	}
	frac = (frac + "000000000")[:9]
	f, err := strconv.ParseInt(frac, 10, 64)
	if err != nil {
		return 0, false
	}
	return n*1e9 + f, true
}

// racy reports whether an entry's modification or change time is so close
// to the listing (or after it) that a change made just after could have
// left the entry as it was.
func racy(entry string, scanned int64) bool {
	if entry == absentEntry {
		return false
	}
	f := strings.Fields(entry)
	if len(f) < 4 {
		return true
	}
	for _, s := range f[2:4] {
		t, ok := parseHostTime(s)
		if !ok || t >= scanned-int64(racyWindow) {
			return true
		}
	}
	return false
}

// packageSuspects returns the paths of cur to check against the package
// database: those whose metadata differs from prev's, those that are new,
// those prev found changed or missing, and prev's racy entries. With no
// prev, it returns the package files under the places the File kind
// walks, whose objects say whether they differ from their package.
func packageSuspects(prev, cur *packageTable, places []string) []string {
	var out []string
	if prev == nil {
		for p, meta := range cur.entries {
			if meta != absentEntry && underAny(p, places) {
				out = append(out, p)
			}
		}
		slices.Sort(out)
		return out
	}
	scanned, ok := parseHostTime(prev.scanned)
	for p, meta := range cur.entries {
		old, had := prev.entries[p]
		switch {
		case !had, old != meta, prev.flagged[p]:
			out = append(out, p)
		case !ok || racy(old, scanned):
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// filePlaces are the places the File kind walks, whatever the target.
var filePlaces = []string{"/etc", "/usr/local/etc", "/var/spool/cron"}

func underAny(p string, places []string) bool {
	for _, d := range places {
		if p == d || strings.HasPrefix(p, strings.TrimSuffix(d, "/")+"/") {
			return true
		}
	}
	return false
}

// packageCheck is what a pass decided about its package check.
type packageCheck struct {
	mode store.PackageCheck
	// paths are the files the fast check checks.
	paths []string
	// prev is the stored table, cur the one listed in this pass; prevFull
	// when the full check last ran whole.
	prev, cur *packageTable
	prevFull  time.Time
	// off is set when the files could not be listed: no file says
	// whether it differs from its package in this pass.
	off bool
}

// fullCheckDue reports whether a pass should run the full check: never in
// a pass around another tool's run; else when asked, when it never ran
// whole, or when its interval has passed.
func fullCheckDue(outside, asked bool, last, now time.Time, interval time.Duration) bool {
	switch {
	case outside:
		return false
	case asked, last.IsZero():
		return true
	}
	return now.Sub(last) >= interval
}

// planPackageCheck lists the package files and decides the pass's check.
// A failure to list them is an error of the pass, never its end.
func (p *pass) planPackageCheck(ctx context.Context, sess connector.Session) (*packageCheck, error) {
	pc := &packageCheck{mode: store.PackageCheckFast}
	stored, err := p.e.store.PackageFiles(ctx, p.target.Name)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return nil, err
	default:
		pc.prevFull = stored.FullCheckAt
		if pc.prev, err = decodePackageTable(stored.Table); err != nil {
			return nil, err
		}
	}
	interval := p.target.Discovery.PackageCheckInterval
	if interval <= 0 {
		interval = targets.DefaultPackageCheckInterval
	}
	if fullCheckDue(p.outside != nil || p.fastOnly, p.fullPackageCheck, pc.prevFull, p.e.now(), interval) {
		pc.mode = store.PackageCheckFull
	}
	cur, err := p.listPackageFiles(ctx, sess)
	if err != nil {
		p.addError(discovery.ContentKind, "packages", "the package files could not be listed: "+err.Error())
		if pc.mode == store.PackageCheckFast {
			pc.off = true
		}
		return pc, nil
	}
	pc.cur = cur
	if cur.adapter == "none" {
		pc.mode = ""
		return pc, nil
	}
	if pc.mode == store.PackageCheckFast {
		places := append(slices.Clone(filePlaces), p.target.Discovery.IncludePaths...)
		pc.paths = packageSuspects(pc.prev, cur, places)
	}
	return pc, nil
}

// listPackageFiles runs the package files script.
func (p *pass) listPackageFiles(ctx context.Context, sess connector.Session) (*packageTable, error) {
	script, err := discovery.PackageFilesScript(p.rec.ID, p.e.kinds.Helpers(), p.target.Connector.Timeouts.Command)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	res, err := sess.Run(ctx, connector.Request{
		Script: script, Sudo: p.sudo(), Stdout: &out,
		Timeout: p.target.Connector.Timeouts.WithDefaults().Pass,
	})
	if err != nil {
		return nil, err
	}
	got, err := discovery.ReadPackageFiles(ctx, &out, p.rec.ID, packageFilesLimit)
	if err != nil {
		return nil, err
	}
	if len(got.Errors) > 0 {
		return nil, errors.New(got.Errors[0].Message)
	}
	if !got.Whole || res.ExitStatus != 0 || got.List == nil {
		return nil, errors.New("the script did not finish")
	}
	return parsePackageListing(got.List)
}

// inventoryEnv returns the File kind's settings for the check.
func (pc *packageCheck) inventoryEnv() (mode string, paths []string) {
	switch {
	case pc == nil:
		return "full", nil
	case pc.off:
		return "off", nil
	case pc.mode == store.PackageCheckFast:
		return "fast", pc.paths
	}
	return "full", nil
}

// keepPackageFiles writes the table listed in this pass, once the File
// kind read the host and its check ran whole: the paths whose objects
// say they differ from their package are the next pass's flagged ones.
// Otherwise the stored table stays as it was, so that the files this
// pass did not check are checked by the next.
func (p *pass) keepPackageFiles(ctx context.Context, pc *packageCheck, doc *discovery.Document) error {
	if pc == nil || pc.cur == nil || pc.mode == "" {
		return nil
	}
	if doc.Coverage.Failed(discovery.ContentKind) {
		return nil
	}
	for _, e := range doc.Errors {
		if e.Kind == discovery.ContentKind && e.Scope == "verify" {
			return nil
		}
	}
	for _, o := range doc.Objects {
		if o.Kind != discovery.ContentKind {
			continue
		}
		if v, _ := o.Status[packageModifiedField].(bool); v {
			pc.cur.flagged[o.ID] = true
		}
	}
	table, err := pc.cur.encode()
	if err != nil {
		return err
	}
	full := pc.prevFull
	if pc.mode == store.PackageCheckFull {
		full = p.start
	}
	if err := p.e.store.PutPackageFiles(ctx, store.PackageFiles{Target: p.target.Name, Table: table, FullCheckAt: full}); err != nil {
		return err
	}
	pc.prevFull = full
	return nil
}

// packageModifiedField is the File field that says a file differs from
// its package's copy.
const packageModifiedField = "packageModified"
