// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/opafra/lemano/internal/wire"
)

// ContentKind is the kind whose objects carry file content: their
// identity is the file's path.
const ContentKind = "File"

// Content is what the content script of a pass returned.
type Content struct {
	// Files holds the content received for each requested path. A path
	// missing from it was not received whole.
	Files map[string][]byte
	// Errors lists the files that could not be read and any problem with
	// the stream. They name paths, never content.
	Errors []Error
	// Whole reports that the stream ended with its footer.
	Whole bool
}

// ReadContent reads the stream of a content script. want maps each
// requested path to the most bytes accepted for it; chunks for any other
// path, chunks out of order, or content over its limit are refused. A
// cut-off stream keeps the files that were complete before the cut: a
// file is complete when the next file's chunks begin or the footer
// arrives, so the caller must still check each file against the hash
// phase 1 reported.
func ReadContent(ctx context.Context, r io.Reader, passID string, want map[string]int64, limits wire.Limits) (*Content, error) {
	out := &Content{Files: map[string][]byte{}}
	wr := wire.NewReader(r, limits)
	var (
		header  bool
		current string
		buf     bytes.Buffer
		next    int
		broken  map[string]bool
	)
	broken = map[string]bool{}
	addErr := func(kind, scope, msg string) {
		out.Errors = append(out.Errors, Error{Kind: kind, Scope: scope, Message: msg})
	}
	flush := func() {
		if current != "" && !broken[current] {
			out.Files[current] = bytes.Clone(buf.Bytes())
		}
		current = ""
		buf.Reset()
		next = 0
	}
	for {
		if err := ctx.Err(); err != nil {
			addErr("wire", "stream", "stopped before the end: "+err.Error())
			return out, nil
		}
		rec, err := wr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		var le *wire.LineError
		if errors.As(err, &le) {
			addErr("wire", "line "+strconv.Itoa(le.Line), le.Err.Error())
			continue
		}
		if err != nil {
			if !header {
				return nil, fmt.Errorf("read content stream: %w", err)
			}
			addErr("wire", "stream", err.Error())
			// The file being received when the stream broke is not whole.
			current = ""
			return out, nil
		}
		switch r := rec.(type) {
		case *wire.Header:
			header = true
			if r.PassID != passID {
				addErr("wire", "header", "the stream names another pass")
			}
		case *wire.Chunk:
			limit, ok := want[r.Identity]
			if !ok {
				addErr(ContentKind, r.Identity, "content that was not asked for")
				continue
			}
			if r.Identity != current {
				flush()
				if _, done := out.Files[r.Identity]; done {
					broken[r.Identity] = true
					delete(out.Files, r.Identity)
					addErr(ContentKind, r.Identity, "content sent twice")
				}
				current = r.Identity
			}
			if broken[current] {
				continue
			}
			if r.Number != next {
				broken[current] = true
				addErr(ContentKind, current, "content chunks out of order")
				continue
			}
			next++
			if int64(buf.Len()+len(r.Data)) > limit {
				broken[current] = true
				addErr(ContentKind, current, "content larger than the limit")
				continue
			}
			buf.Write(r.Data)
		case *wire.ErrorRecord:
			flush()
			addErr(r.Kind, r.Scope, r.Message)
		case *wire.Footer:
			flush()
			out.Whole = true
		default:
			flush()
		}
	}
	// An empty file has no chunk, so it is not in Files: the caller knows
	// from phase 1 that the file is empty.
	return out, nil
}
