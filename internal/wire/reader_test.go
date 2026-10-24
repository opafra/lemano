// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package wire

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// result is everything a stream produced.
type result struct {
	records []Record
	lineErr []*LineError
	final   error
}

func readAll(t *testing.T, r *Reader) result {
	t.Helper()
	var res result
	for i := 0; ; i++ {
		if i > 100000 {
			t.Fatal("reader does not stop")
		}
		rec, err := r.Read()
		if err == nil {
			if rec == nil {
				t.Fatal("Read returned neither a record nor an error")
			}
			res.records = append(res.records, rec)
			continue
		}
		if rec != nil {
			t.Fatalf("Read returned a record and an error %v", err)
		}
		var le *LineError
		if errors.As(err, &le) {
			res.lineErr = append(res.lineErr, le)
			continue
		}
		res.final = err
		return res
	}
}

func openFixture(t *testing.T, name string) io.Reader {
	t.Helper()
	b, err := fs.ReadFile(os.DirFS("testdata"), name)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(b)
}

func TestReaderFixtures(t *testing.T) {
	tests := []struct {
		file        string
		limits      Limits
		wantRecords int
		wantLineErr []error // line errors in order, by sentinel
		wantLines   []int   // their line numbers
		wantFinal   error
	}{
		{file: "valid.wire", wantRecords: 12, wantFinal: io.EOF},
		{file: "all_types.wire", wantRecords: 6, wantFinal: io.EOF},
		{file: "truncated.wire", wantRecords: 11, wantFinal: ErrTruncated},
		{file: "unknown_type.wire", wantRecords: 12, wantFinal: io.EOF},
		{
			file: "bad_base64.wire", wantRecords: 12, wantFinal: io.EOF,
			wantLineErr: []error{ErrSyntax}, wantLines: []int{12},
		},
		{
			file: "count_mismatch.wire", wantRecords: 12, wantFinal: io.EOF,
			wantLineErr: []error{ErrCountMismatch}, wantLines: []int{12},
		},
		{
			file: "long_line.wire", limits: Limits{MaxLineBytes: 256},
			wantRecords: 11, wantFinal: ErrLineTooLong,
		},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			res := readAll(t, NewReader(openFixture(t, tt.file), tt.limits))
			if got := len(res.records); got != tt.wantRecords {
				t.Errorf("got %d records, want %d", got, tt.wantRecords)
			}
			if !errors.Is(res.final, tt.wantFinal) {
				t.Errorf("final error: got %v, want %v", res.final, tt.wantFinal)
			}
			if len(res.lineErr) != len(tt.wantLineErr) {
				t.Fatalf("got line errors %v, want %v", res.lineErr, tt.wantLineErr)
			}
			for i, le := range res.lineErr {
				if !errors.Is(le, tt.wantLineErr[i]) || le.Line != tt.wantLines[i] {
					t.Errorf("line error %d: got %v, want %v at line %d", i, le, tt.wantLineErr[i], tt.wantLines[i])
				}
			}
		})
	}
}

func TestReaderDecodesEveryType(t *testing.T) {
	res := readAll(t, NewReader(openFixture(t, "all_types.wire"), Limits{}))
	if !errors.Is(res.final, io.EOF) || len(res.lineErr) != 0 {
		t.Fatalf("got final %v and line errors %v", res.final, res.lineErr)
	}
	start := time.Date(2026, 11, 4, 9, 12, 20, 0, time.UTC)
	want := []Record{
		&Header{Line: 1, Wire: 1, ScriptVersion: "0.1.0", PassID: "pass-00000000-0000-7000-8000-000000000001", StartedAt: start},
		&Fact{Line: 2, Name: "hostname", Value: []byte("web-07")},
		&Object{Line: 3, Kind: "File", Identity: "/etc/hosts", Field: "mode", Value: []byte("0644")},
		&Chunk{Line: 4, Identity: "/etc/hosts", Number: 0, Data: []byte("127.0.0.1 localhost")},
		&ErrorRecord{Line: 5, Kind: "fact", Scope: "machineAppId", Message: "cannot read the machine ID"},
		&Footer{Line: 6, Counts: Counts{'C': 1, 'E': 1, 'F': 1, 'H': 1, 'O': 1}, EndedAt: start.Add(time.Second)},
	}
	if diff := cmp.Diff(want, res.records); diff != "" {
		t.Errorf("records mismatch (-want +got):\n%s", diff)
	}
}

func TestReaderEmptyFactValue(t *testing.T) {
	res := readAll(t, NewReader(openFixture(t, "valid.wire"), Limits{}))
	for _, rec := range res.records {
		if f, ok := rec.(*Fact); ok && f.Name == "os.idLike" {
			if len(f.Value) != 0 {
				t.Errorf("os.idLike: got %q, want empty", f.Value)
			}
			return
		}
	}
	t.Error("os.idLike not found")
}

const testHeader = "H\t1\t0.1.0\tpass-1\t2026-11-04T09:12:20Z\n"

func TestReaderLineProblems(t *testing.T) {
	tests := []struct {
		name      string
		body      string // lines after testHeader, footer included if wanted
		wantErr   error  // the line error, or nil
		wantFinal error
	}{
		{"wrong field count", "F\tname\n", ErrSyntax, ErrTruncated},
		{"extra field", "F\tname\tdmFs\textra\n", ErrSyntax, ErrTruncated},
		{"two-letter type", "FF\tname\tdmFs\n", ErrSyntax, ErrTruncated},
		{"lowercase type", "f\tname\tdmFs\n", ErrSyntax, ErrTruncated},
		{"empty line", "\n", ErrSyntax, ErrTruncated},
		{"space in name", "F\tna me\tdmFs\n", ErrSyntax, ErrTruncated},
		{"empty name", "F\t\tdmFs\n", ErrSyntax, ErrTruncated},
		{"carriage return in base64", "F\tname\tdmFs\r\n", ErrSyntax, ErrTruncated},
		{"missing padding", "F\tname\tdmF\n", ErrSyntax, ErrTruncated},
		{"non-canonical base64", "F\tname\tdmF=\n", ErrSyntax, ErrTruncated},
		{"chunk number with sign", "C\tL2E=\t+1\tdmFs\n", ErrSyntax, ErrTruncated},
		{"chunk number with leading zero", "C\tL2E=\t01\tdmFs\n", ErrSyntax, ErrTruncated},
		{"bad end time", "Z\tH=1\tyesterday\n", ErrSyntax, ErrTruncated},
		{"counts not pairs", "Z\tH1\t2026-11-04T09:12:21Z\n", ErrSyntax, ErrTruncated},
		{"counts repeat a type", "Z\tH=1,H=1\t2026-11-04T09:12:21Z\n", ErrSyntax, ErrTruncated},
		{"counts include the footer", "Z\tH=1,Z=1\t2026-11-04T09:12:21Z\n", ErrSyntax, ErrTruncated},
		{"second header", testHeader + "Z\tH=2\t2026-11-04T09:12:21Z\n", ErrDuplicateHeader, io.EOF},
		{"count mismatch", "Z\tH=1,F=1\t2026-11-04T09:12:21Z\n", ErrCountMismatch, io.EOF},
		{"line after footer", "Z\tH=1\t2026-11-04T09:12:21Z\nF\tname\tdmFs\n", ErrAfterFooter, io.EOF},
		{"incomplete last line", "F\tname\tdm", ErrIncompleteLine, ErrTruncated},
		{"footer without newline", "Z\tH=1\t2026-11-04T09:12:21Z", ErrIncompleteLine, ErrTruncated},
		{"clean", "Z\tH=1\t2026-11-04T09:12:21Z\n", nil, io.EOF},
		{"empty counts are zero", "Z\t\t2026-11-04T09:12:21Z\n", ErrCountMismatch, io.EOF},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := readAll(t, NewReader(strings.NewReader(testHeader+tt.body), Limits{}))
			if !errors.Is(res.final, tt.wantFinal) {
				t.Errorf("final: got %v, want %v", res.final, tt.wantFinal)
			}
			if tt.wantErr == nil {
				if len(res.lineErr) != 0 {
					t.Errorf("got line errors %v, want none", res.lineErr)
				}
				return
			}
			if len(res.lineErr) == 0 || !errors.Is(res.lineErr[0], tt.wantErr) {
				t.Fatalf("got line errors %v, want %v", res.lineErr, tt.wantErr)
			}
			if res.lineErr[0].Line < 2 {
				t.Errorf("line error at line %d, want 2 or later", res.lineErr[0].Line)
			}
		})
	}
}

func TestReaderStreamProblems(t *testing.T) {
	tests := []struct {
		name        string
		input       string
		limits      Limits
		wantRecords int
		wantLineErr int
		wantFinal   error
	}{
		{name: "empty stream", input: "", wantFinal: ErrNoHeader},
		{name: "only junk", input: "motd\n", wantLineErr: 1, wantFinal: ErrNoHeader},
		{
			name:        "junk before header is skipped",
			input:       "Welcome!\nF\tname\tdmFs\n" + testHeader + "Z\tH=1\t2026-11-04T09:12:21Z\n",
			wantRecords: 2, wantLineErr: 2, wantFinal: io.EOF,
		},
		{
			name:      "unsupported version",
			input:     "H\t2\t0.1.0\tpass-1\t2026-11-04T09:12:20Z\nZ\tH=1\t2026-11-04T09:12:21Z\n",
			wantFinal: ErrUnsupportedVersion,
		},
		{
			name:        "malformed header, then a good one",
			input:       "H\t1\t0.1.0\tpass-1\n" + testHeader + "Z\tH=1\t2026-11-04T09:12:21Z\n",
			wantRecords: 2, wantLineErr: 1, wantFinal: io.EOF,
		},
		{
			name:        "stream too large",
			input:       testHeader + strings.Repeat("F\tname\tdmFs\n", 100),
			limits:      Limits{MaxStreamBytes: 200},
			wantRecords: 14, wantFinal: ErrStreamTooLarge,
		},
		{
			name:        "line at the limit is accepted",
			input:       testHeader + "F\tname\t" + strings.Repeat("A", 40) + "\n",
			limits:      Limits{MaxLineBytes: len("F\tname\t") + 40},
			wantRecords: 2, wantFinal: ErrTruncated,
		},
		{
			name:        "line one byte over the limit",
			input:       testHeader + "F\tname\t" + strings.Repeat("A", 40) + "\n",
			limits:      Limits{MaxLineBytes: len("F\tname\t") + 39},
			wantRecords: 1, wantFinal: ErrLineTooLong,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := readAll(t, NewReader(strings.NewReader(tt.input), tt.limits))
			if !errors.Is(res.final, tt.wantFinal) {
				t.Errorf("final: got %v, want %v", res.final, tt.wantFinal)
			}
			if len(res.records) != tt.wantRecords {
				t.Errorf("got %d records, want %d", len(res.records), tt.wantRecords)
			}
			if len(res.lineErr) != tt.wantLineErr {
				t.Errorf("got line errors %v, want %d", res.lineErr, tt.wantLineErr)
			}
		})
	}
}

func TestReaderStopsForGood(t *testing.T) {
	for _, input := range []string{"", testHeader, testHeader + "Z\tH=1\t2026-11-04T09:12:21Z\n"} {
		r := NewReader(strings.NewReader(input), Limits{})
		first := readAll(t, r).final
		for i := 0; i < 3; i++ {
			if _, err := r.Read(); !errors.Is(err, first) {
				t.Errorf("input %q: call %d after the end returned %v, want %v", input, i, err, first)
			}
		}
	}
}

func TestReaderErrorsNeverQuoteContent(t *testing.T) {
	const marker = "c2VjcmV0LXZhbHVl" // content that must not leak into messages
	bodies := []string{
		"F\tname\t" + marker + "*\n",
		"F\t" + marker + " x\tdmFs\n",
		"F\tname\t" + marker + "\textra\n",
		"C\t" + marker + "\t1x\tdmFs\n",
		"Z\t" + marker + "\t2026-11-04T09:12:21Z\n",
		"F\tname\t" + marker,
	}
	for _, body := range bodies {
		r := NewReader(strings.NewReader(testHeader+body), Limits{})
		res := readAll(t, r)
		errs := []error{res.final}
		for _, le := range res.lineErr {
			errs = append(errs, le)
		}
		for _, err := range errs {
			if strings.Contains(err.Error(), marker) {
				t.Errorf("error %q quotes the line", err)
			}
		}
	}
}

func TestReaderReceived(t *testing.T) {
	r := NewReader(openFixture(t, "unknown_type.wire"), Limits{})
	readAll(t, r)
	want := Counts{'H': 1, 'F': 10, 'X': 1}
	if diff := cmp.Diff(want, r.Received()); diff != "" {
		t.Errorf("received mismatch (-want +got):\n%s", diff)
	}
}

func TestCountsString(t *testing.T) {
	tests := []struct {
		counts Counts
		want   string
	}{
		{Counts{}, ""},
		{Counts{'H': 1}, "H=1"},
		{Counts{'H': 1, 'F': 11, 'E': 0, 'C': 3}, "C=3,E=0,F=11,H=1"},
	}
	for _, tt := range tests {
		if got := tt.counts.String(); got != tt.want {
			t.Errorf("Counts.String() = %q, want %q", got, tt.want)
		}
	}
}
