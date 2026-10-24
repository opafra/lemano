// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package wire

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// countingReader records how many bytes were taken from the source.
type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func addFixtureSeeds(f *testing.F) {
	f.Helper()
	fsys := os.DirFS("testdata")
	paths, err := fs.Glob(fsys, "*.wire")
	if err != nil {
		f.Fatal(err)
	}
	for _, p := range paths {
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Add([]byte(""))
	f.Add([]byte("H\t1\t0.1.0\tp\t2026-11-04T09:12:20Z\nZ\tH=1\t2026-11-04T09:12:21Z\n"))
	f.Add([]byte("H\t1\t0.1.0\tp\t2026-11-04T09:12:20Z\nC\tL2E=\t0\t\nZ\tC=1,H=1\t2026-11-04T09:12:21Z\nX"))
}

// FuzzReader checks that any input ends the stream in bounded time and
// memory, without a panic, and that the reader keeps its contract.
func FuzzReader(f *testing.F) {
	addFixtureSeeds(f)
	limits := Limits{MaxLineBytes: 512, MaxStreamBytes: 4096}
	f.Fuzz(func(t *testing.T, data []byte) {
		src := &countingReader{r: bytes.NewReader(data)}
		r := NewReader(src, limits)
		// Every call consumes a line or ends the stream, and a footer adds
		// at most one pending error, so this many calls must suffice.
		maxCalls := bytes.Count(data, []byte{'\n'}) + 4
		for i := 0; ; i++ {
			if i > maxCalls {
				t.Fatalf("no end after %d calls", i)
			}
			rec, err := r.Read()
			if (rec == nil) == (err == nil) {
				t.Fatalf("Read returned record %v and error %v", rec, err)
			}
			if err == nil {
				checkRecordBounds(t, rec, limits)
				continue
			}
			var le *LineError
			if errors.As(err, &le) {
				continue
			}
			break
		}
		if src.n > limits.MaxStreamBytes+1 {
			t.Fatalf("read %d bytes from the source, limit %d", src.n, limits.MaxStreamBytes)
		}
	})
}

func checkRecordBounds(t *testing.T, rec Record, l Limits) {
	t.Helper()
	size := 0
	switch r := rec.(type) {
	case *Fact:
		size = len(r.Name) + len(r.Value)
	case *Object:
		size = len(r.Kind) + len(r.Identity) + len(r.Field) + len(r.Value)
	case *Chunk:
		size = len(r.Identity) + len(r.Data)
		if len(r.Data) > MaxChunkBytes {
			t.Fatalf("chunk of %d bytes", len(r.Data))
		}
	case *ErrorRecord:
		size = len(r.Kind) + len(r.Scope) + len(r.Message)
	case *Header, *Footer:
	default:
		t.Fatalf("unexpected record type %T", rec)
	}
	if size > l.MaxLineBytes {
		t.Fatalf("record carries %d bytes, more than a line may hold", size)
	}
}

// FuzzRoundTrip checks that what the writer produces, the reader reads
// back unchanged.
func FuzzRoundTrip(f *testing.F) {
	f.Add("hostname", []byte("web-07"), "/etc/hosts", "permission denied")
	f.Add("os.idLike", []byte{}, "", "")
	f.Add("x", []byte{0, '\t', '\n', 0xff}, "a\tb\nc", "\r\n")
	f.Fuzz(func(t *testing.T, name string, value []byte, scope, message string) {
		if checkTokens(name) != nil {
			t.Skip()
		}
		start := time.Date(2026, 11, 4, 9, 12, 20, 0, time.UTC)
		var buf bytes.Buffer
		w := NewWriter(&buf)
		_ = w.Header(Header{ScriptVersion: "1", PassID: "p", StartedAt: start})
		_ = w.Fact(name, value)
		_ = w.Error("fact", scope, message)
		if err := w.Footer(start); err != nil {
			t.Fatal(err)
		}
		res := readAll(t, NewReader(&buf, Limits{}))
		if !errors.Is(res.final, io.EOF) || len(res.lineErr) != 0 {
			t.Fatalf("got final %v and line errors %v", res.final, res.lineErr)
		}
		if value == nil {
			value = []byte{}
		}
		want := []Record{
			&Header{Line: 1, Wire: Version, ScriptVersion: "1", PassID: "p", StartedAt: start},
			&Fact{Line: 2, Name: name, Value: value},
			&ErrorRecord{Line: 3, Kind: "fact", Scope: scope, Message: message},
			&Footer{Line: 4, Counts: Counts{'E': 1, 'F': 1, 'H': 1}, EndedAt: start},
		}
		if diff := cmp.Diff(want, res.records); diff != "" {
			t.Errorf("round trip mismatch (-want +got):\n%s", diff)
		}
	})
}
