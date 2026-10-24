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

func TestWriterRoundTrip(t *testing.T) {
	start := time.Date(2026, 11, 4, 9, 12, 20, 0, time.UTC)
	var buf bytes.Buffer
	w := NewWriter(&buf)
	steps := []error{
		w.Header(Header{ScriptVersion: "0.1.0", PassID: "pass-1", StartedAt: start}),
		w.Fact("hostname", []byte("web-07")),
		w.Fact("empty", nil),
		w.Object("File", "/etc/a file\twith tab", "mode", []byte("0644")),
		w.Chunk("/etc/a file\twith tab", 0, bytes.Repeat([]byte{0, 1, 2, '\n'}, 100)),
		w.Error("fact", "machineAppId", "cannot read: permission denied\n"),
		w.Footer(start.Add(2 * time.Second)),
	}
	for i, err := range steps {
		if err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	res := readAll(t, NewReader(&buf, Limits{}))
	if !errors.Is(res.final, io.EOF) || len(res.lineErr) != 0 {
		t.Fatalf("got final %v and line errors %v", res.final, res.lineErr)
	}
	want := []Record{
		&Header{Line: 1, Wire: Version, ScriptVersion: "0.1.0", PassID: "pass-1", StartedAt: start},
		&Fact{Line: 2, Name: "hostname", Value: []byte("web-07")},
		&Fact{Line: 3, Name: "empty", Value: []byte{}},
		&Object{Line: 4, Kind: "File", Identity: "/etc/a file\twith tab", Field: "mode", Value: []byte("0644")},
		&Chunk{Line: 5, Identity: "/etc/a file\twith tab", Number: 0, Data: bytes.Repeat([]byte{0, 1, 2, '\n'}, 100)},
		&ErrorRecord{Line: 6, Kind: "fact", Scope: "machineAppId", Message: "cannot read: permission denied\n"},
		&Footer{Line: 7, Counts: Counts{'C': 1, 'E': 1, 'F': 2, 'H': 1, 'O': 1}, EndedAt: start.Add(2 * time.Second)},
	}
	if diff := cmp.Diff(want, res.records); diff != "" {
		t.Errorf("records mismatch (-want +got):\n%s", diff)
	}
}

func TestWriterRejects(t *testing.T) {
	start := time.Date(2026, 11, 4, 9, 12, 20, 0, time.UTC)
	header := func(w *Writer) error {
		return w.Header(Header{ScriptVersion: "0.1.0", PassID: "pass-1", StartedAt: start})
	}
	tests := []struct {
		name string
		do   func(w *Writer) error
	}{
		{"record before header", func(w *Writer) error { return w.Fact("a", nil) }},
		{"footer before header", func(w *Writer) error { return w.Footer(start) }},
		{"second header", func(w *Writer) error { _ = header(w); return header(w) }},
		{"space in a name", func(w *Writer) error { _ = header(w); return w.Fact("a b", nil) }},
		{"empty kind", func(w *Writer) error { _ = header(w); return w.Error("", "s", "m") }},
		{"oversize chunk", func(w *Writer) error {
			_ = header(w)
			return w.Chunk("f", 0, make([]byte, MaxChunkBytes+1))
		}},
		{"record after footer", func(w *Writer) error {
			_ = header(w)
			_ = w.Footer(start)
			return w.Fact("a", nil)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := NewWriter(io.Discard)
			if err := tt.do(w); err == nil {
				t.Fatal("got no error")
			}
			if err := w.Fact("later", nil); err == nil {
				t.Error("error is not sticky")
			}
		})
	}
}

// TestWriterMatchesFixture checks that the writer and the recorded
// fixture agree byte for byte, so the fixture stays a valid stream.
func TestWriterMatchesFixture(t *testing.T) {
	want, err := fs.ReadFile(os.DirFS("testdata"), "all_types.wire")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 4, 9, 12, 20, 0, time.UTC)
	var buf bytes.Buffer
	w := NewWriter(&buf)
	_ = w.Header(Header{ScriptVersion: "0.1.0", PassID: "pass-00000000-0000-7000-8000-000000000001", StartedAt: start})
	_ = w.Fact("hostname", []byte("web-07"))
	_ = w.Object("File", "/etc/hosts", "mode", []byte("0644"))
	_ = w.Chunk("/etc/hosts", 0, []byte("127.0.0.1 localhost"))
	_ = w.Error("fact", "machineAppId", "cannot read the machine ID")
	if err := w.Footer(start.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(string(want), buf.String()); diff != "" {
		t.Errorf("stream mismatch (-fixture +writer):\n%s", diff)
	}
}
