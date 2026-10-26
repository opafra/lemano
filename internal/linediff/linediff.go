// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package linediff compares two texts line by line and writes the
// differences as unified hunks, the form diff -u and git diff print:
//
//	@@ -1,3 +1,4 @@
//	 127.0.0.1 localhost
//	-::1 localhost
//	+::1 localhost ip6-localhost
//
// The comparison is the shortest edit script of two sequences (Myers,
// "An O(ND) Difference Algorithm and Its Variations", 1986), after the
// lines the two texts share at both ends are set aside. Its cost grows
// with the number of lines that differ, not with the size of the texts,
// and it is bounded: past [MaxEdits] differing lines the middle of the
// texts is reported as removed and added in full, a correct diff that is
// not the shortest.
//
// The package works on the bytes it is given and keeps no copy of them
// beyond the text it returns: the lines it compares are slices of its
// inputs, which the caller can clear when it is done.
package linediff

import (
	"bytes"
	"hash/maphash"
	"strconv"
)

// MaxEdits bounds the search for the shortest edit script, which keeps
// about MaxEdits squared integers: past it, the lines between the common
// start and the common end are all reported as changed.
const MaxEdits = 1000

// Options say how much of a diff to write.
type Options struct {
	// Context is the number of unchanged lines written around each
	// change; 3 when zero or negative.
	Context int
	// MaxLines stops the text after this many lines (hunk headers
	// included); the rest is only counted. Zero means no limit.
	MaxLines int
}

// Result is a unified diff.
type Result struct {
	// Text holds the hunks, each line ending in a line break. It is empty
	// when the two texts are the same.
	Text string
	// Added and Removed count the lines that differ, in the whole diff,
	// not only in Text.
	Added, Removed int
	// Omitted counts the lines of the diff left out of Text because of
	// MaxLines.
	Omitted int
}

type opKind uint8

const (
	opEqual opKind = iota
	opDelete
	opInsert
)

// op is one step of an edit script: a line both texts share, a line of
// the first text only, or a line of the second only. i and j number the
// lines of the first and second text before the step, so that a step
// reads line i of the first text, or line j of the second for an insert.
type op struct {
	kind opKind
	i, j int
}

// Unified compares a and b and returns the lines that differ as unified
// hunks. A line is the bytes up to and including a line feed; a last line
// without one differs from the same line with one, and is written with
// the marker "\ No newline at end of file".
func Unified(a, b []byte, o Options) Result {
	if o.Context <= 0 {
		o.Context = 3
	}
	la, lb := splitLines(a), splitLines(b)
	ops := script(la, lb)
	var r Result
	for _, p := range ops {
		switch p.kind {
		case opDelete:
			r.Removed++
		case opInsert:
			r.Added++
		}
	}
	if r.Added+r.Removed == 0 {
		return r
	}
	w := writer{max: o.MaxLines}
	defer w.clear()
	for _, h := range hunks(ops, o.Context) {
		w.hunk(h, la, lb)
	}
	r.Text = string(w.buf)
	r.Omitted = w.omitted
	return r
}

// splitLines cuts text into lines that keep their line feed; the slices
// point into text.
func splitLines(text []byte) [][]byte {
	var lines [][]byte
	for len(text) > 0 {
		n := bytes.IndexByte(text, '\n') + 1
		if n == 0 {
			n = len(text)
		}
		lines = append(lines, text[:n:n])
		text = text[n:]
	}
	return lines
}

// script returns the edit script that turns a into b, in order.
func script(a, b [][]byte) []op {
	seed := maphash.MakeSeed()
	hash := func(lines [][]byte) []uint64 {
		h := make([]uint64, len(lines))
		for i, l := range lines {
			h[i] = maphash.Bytes(seed, l)
		}
		return h
	}
	// Lines both texts share at the start and the end need no search.
	start := 0
	for start < len(a) && start < len(b) && bytes.Equal(a[start], b[start]) {
		start++
	}
	endA, endB := len(a), len(b)
	for endA > start && endB > start && bytes.Equal(a[endA-1], b[endB-1]) {
		endA--
		endB--
	}
	ma, mb := a[start:endA], b[start:endB]
	ha, hb := hash(ma), hash(mb)
	eq := func(i, j int) bool { return ha[i] == hb[j] && bytes.Equal(ma[i], mb[j]) }

	ops := make([]op, 0, len(a)+len(b))
	for range start {
		ops = append(ops, op{kind: opEqual})
	}
	middle, ok := shortestScript(len(ma), len(mb), eq)
	if !ok {
		middle = middle[:0]
		for range ma {
			middle = append(middle, op{kind: opDelete})
		}
		for range mb {
			middle = append(middle, op{kind: opInsert})
		}
	}
	ops = append(ops, middle...)
	for range len(a) - endA {
		ops = append(ops, op{kind: opEqual})
	}
	// Number the steps.
	var i, j int
	for k := range ops {
		ops[k].i, ops[k].j = i, j
		if ops[k].kind != opInsert {
			i++
		}
		if ops[k].kind != opDelete {
			j++
		}
	}
	return ops
}

// shortestScript is Myers' greedy algorithm: for each number of edits d,
// it finds how far along each diagonal k = x - y a path of d edits goes,
// and keeps each round's furthest points to walk the path back. ok is
// false when more than MaxEdits edits are needed.
func shortestScript(n, m int, eq func(i, j int) bool) (ops []op, ok bool) {
	if n == 0 || m == 0 {
		for range n {
			ops = append(ops, op{kind: opDelete})
		}
		for range m {
			ops = append(ops, op{kind: opInsert})
		}
		return ops, true
	}
	limit := min(n+m, MaxEdits)
	off := limit + 1
	v := make([]int, 2*limit+3)
	var trace [][]int
	found := false
	for d := 0; d <= limit && !found; d++ {
		trace = append(trace, append([]int(nil), v[off-d:off+d+1]...))
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
				x = v[off+k+1]
			} else {
				x = v[off+k-1] + 1
			}
			y := x - k
			for x < n && y < m && eq(x, y) {
				x++
				y++
			}
			v[off+k] = x
			if x >= n && y >= m {
				found = true
				break
			}
		}
	}
	if !found {
		return nil, false
	}
	// Walk back from the end, collecting the steps in reverse.
	x, y := n, m
	for d := len(trace) - 1; d >= 0; d-- {
		if d == 0 {
			for range x {
				ops = append(ops, op{kind: opEqual})
			}
			break
		}
		prev := trace[d]
		k := x - y
		prevK := k - 1
		if k == -d || (k != d && prev[k-1+d] < prev[k+1+d]) {
			prevK = k + 1
		}
		prevX := prev[prevK+d]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			x--
			y--
			ops = append(ops, op{kind: opEqual})
		}
		if x == prevX {
			y--
			ops = append(ops, op{kind: opInsert})
		} else {
			x--
			ops = append(ops, op{kind: opDelete})
		}
	}
	for l, r := 0, len(ops)-1; l < r; l, r = l+1, r-1 {
		ops[l], ops[r] = ops[r], ops[l]
	}
	return ops, true
}

// hunk is a run of steps with its context.
type hunk struct {
	ops []op
}

// hunks groups the changes of a script with ctx lines of context around
// each; changes whose contexts touch share a hunk.
func hunks(ops []op, ctx int) []hunk {
	var out []hunk
	i := 0
	for i < len(ops) {
		for i < len(ops) && ops[i].kind == opEqual {
			i++
		}
		if i == len(ops) {
			break
		}
		from := max(i-ctx, 0)
		// Extend while another change follows within 2*ctx unchanged
		// lines: their contexts would meet.
		end := i
		for end < len(ops) {
			if ops[end].kind != opEqual {
				end++
				continue
			}
			run := 0
			for end+run < len(ops) && ops[end+run].kind == opEqual {
				run++
			}
			if end+run == len(ops) || run > 2*ctx {
				end += min(run, ctx)
				break
			}
			end += run
		}
		out = append(out, hunk{ops: ops[from:end]})
		i = end
	}
	return out
}

// writer writes hunks, up to max lines.
type writer struct {
	buf     []byte
	max     int
	written int
	omitted int
}

// full reports whether the text has reached its line limit; the line
// that would follow is counted as omitted.
func (w *writer) full() bool {
	if w.max > 0 && w.written >= w.max {
		w.omitted++
		return true
	}
	w.written++
	return false
}

// line writes one line of the diff, or counts it when the text is full.
func (w *writer) line(prefix byte, text []byte) {
	if w.full() {
		return
	}
	w.buf = append(w.buf, prefix)
	w.buf = append(w.buf, text...)
	if text[len(text)-1] != '\n' {
		w.buf = append(w.buf, "\n\\ No newline at end of file\n"...)
	}
}

func (w *writer) hunk(h hunk, a, b [][]byte) {
	startA, startB := h.ops[0].i, h.ops[0].j
	var countA, countB int
	for _, p := range h.ops {
		if p.kind != opInsert {
			countA++
		}
		if p.kind != opDelete {
			countB++
		}
	}
	if !w.full() {
		w.buf = append(w.buf, "@@ -"+rangeText(startA, countA)+" +"+rangeText(startB, countB)+" @@\n"...)
	}
	for _, p := range h.ops {
		switch p.kind {
		case opEqual:
			w.line(' ', a[p.i])
		case opDelete:
			w.line('-', a[p.i])
		case opInsert:
			w.line('+', b[p.j])
		}
	}
}

// rangeText writes the start and length of a hunk's side as the header
// does: "3,4", "3" for one line, and "2,0" for none, the start then being
// the line before the hunk.
func rangeText(start, count int) string {
	switch count {
	case 0:
		return strconv.Itoa(start) + ",0"
	case 1:
		return strconv.Itoa(start + 1)
	}
	return strconv.Itoa(start+1) + "," + strconv.Itoa(count)
}

func (w *writer) clear() {
	clear(w.buf)
}
