// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/opafra/lemano/internal/wire"
)

// DataKind is the kind of the errors of a data script: a file the engine
// reads but never stores could not be sent.
const DataKind = "data"

// DataNotFound is the message of a data error for a file that does not
// exist on the host.
const DataNotFound = "not found"

// dataIDs returns the stream identities of a data file: as it is, and
// compressed with gzip.
func dataIDs(path string) (plain, gzipped string) {
	return "data:" + path, "data+gzip:" + path
}

// DataScript returns a script that sends the content of each listed file
// for the engine to read without storing it, compressed with gzip when
// the host has it. It runs on the session of a pass, like the content
// script.
func DataScript(passID, helpers string, stepTimeout time.Duration, paths []string) ([]byte, error) {
	if !validPassID(passID) {
		return nil, errors.New("pass ID must be 1 to 128 ASCII letters, digits, '.', '_' or '-'")
	}
	var b strings.Builder
	if err := writePreamble(&b, passID, helpers, stepTimeout); err != nil {
		return nil, err
	}
	b.WriteString(frame)
	b.WriteString("\nlemano_header\n{\n")
	for _, p := range paths {
		if !ValidPath(p) {
			return nil, fmt.Errorf("data path %q is not an absolute path without control characters", p)
		}
		plain, gz := dataIDs(p)
		b.WriteString("lemano_data " + b64(p) + " " + b64(plain) + " " + b64(gz) + "\n")
	}
	b.WriteString("} </dev/null | lemano_footer\n")
	return []byte(b.String()), nil
}

// Data is what a data script returned.
type Data struct {
	// Files holds the content of each file received whole, by path,
	// uncompressed.
	Files map[string][]byte
	// Errors lists what could not be sent: a file's errors have the kind
	// DataKind and the file's path as scope.
	Errors []Error
	// Whole reports that the stream ended with its footer.
	Whole bool
}

// ReadData reads the stream of a data script that asked for paths, each
// accepted up to limit bytes once uncompressed. A file that is empty on
// the host sends nothing: it is neither in Files nor in Errors, and the
// caller takes it as empty.
func ReadData(ctx context.Context, r io.Reader, passID string, paths []string, limit int64) (*Data, error) {
	want := map[string]int64{}
	byID := map[string]string{}
	for _, p := range paths {
		plain, gz := dataIDs(p)
		// Compressed data is bounded by the same limit: what compresses
		// worse than that is refused.
		want[plain], want[gz] = limit, limit
		byID[plain], byID[gz] = p, p
	}
	got, err := ReadContent(ctx, r, passID, want, wire.Limits{})
	if err != nil {
		return nil, err
	}
	out := &Data{Files: map[string][]byte{}, Whole: got.Whole}
	// A file with an error was not read whole: what came before the
	// error is never taken as its content.
	failed := map[string]bool{}
	for _, e := range got.Errors {
		if p, ok := byID[e.Scope]; ok {
			kind := e.Kind
			if kind == ContentKind {
				kind = DataKind
			}
			failed[p] = true
			out.Errors = append(out.Errors, Error{Kind: kind, Scope: p, Message: e.Message})
			continue
		}
		out.Errors = append(out.Errors, e)
	}
	for id, content := range got.Files {
		p := byID[id]
		if failed[p] {
			clear(content)
			continue
		}
		if !strings.HasPrefix(id, "data+gzip:") {
			out.Files[p] = content
			continue
		}
		plain, err := gunzip(content, limit)
		if err != nil {
			out.Errors = append(out.Errors, Error{Kind: DataKind, Scope: p, Message: err.Error()})
			continue
		}
		out.Files[p] = plain
	}
	return out, nil
}

// gunzip uncompresses b, refusing more than limit bytes.
func gunzip(b []byte, limit int64) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, errors.New("the compressed data is not valid")
	}
	out, err := io.ReadAll(io.LimitReader(zr, limit+1))
	if err != nil {
		return nil, errors.New("the compressed data is not valid")
	}
	if int64(len(out)) > limit {
		return nil, errors.New("content larger than the limit")
	}
	return out, nil
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
