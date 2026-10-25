// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/internal/wire"
)

// objectStream is a Debian stream followed by records written by write.
func objectStream(t *testing.T, footer bool, write func(w *wire.Writer)) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := wire.NewWriter(&buf)
	if err := w.Header(wire.Header{ScriptVersion: ScriptVersion, PassID: testPass, StartedAt: testStart}); err != nil {
		t.Fatal(err)
	}
	for _, f := range debianFacts() {
		if err := w.Fact(f.name, []byte(f.value)); err != nil {
			t.Fatal(err)
		}
	}
	write(w)
	if footer {
		if err := w.Footer(testEnd); err != nil {
			t.Fatal(err)
		}
	}
	return buf.Bytes()
}

func objectInput(t *testing.T) Input {
	in := testInput()
	in.Kinds = builtinKinds(t)
	in.Ran = []string{"Sysctl"}
	return in
}

func TestBuildObjects(t *testing.T) {
	sch := compileSchema(t)
	stream := objectStream(t, true, func(w *wire.Writer) {
		_ = w.Object("Sysctl", "vm.swappiness", "live", []byte("60"))
		_ = w.Object("Sysctl", "net.ipv4.ip_forward", "live", []byte("1"))
		_ = w.Object("Sysctl", "net.ipv4.ip_forward", "persisted", []byte("1"))
		// Fields of one object need not be next to each other.
		_ = w.Object("Sysctl", "vm.swappiness", "persisted", []byte("10"))
		_ = w.Object("Sysctl", "net.ipv4.ip_forward", "source", []byte("/etc/sysctl.conf"))
		_ = w.Object("Sysctl", "net.ipv4.ip_forward", "sources.0.file", []byte("/etc/sysctl.conf"))
		_ = w.Object("Sysctl", "net.ipv4.ip_forward", "sources.0.value", []byte("1"))
		_ = w.Error("Sysctl", "sysctl -a", "2 parameter(s) could not be read: permission denied")
	})
	d := buildFrom(t, stream, objectInput(t))
	want := []Object{
		{Kind: "Sysctl", ID: "net.ipv4.ip_forward", Status: map[string]any{
			"live": "1", "persisted": "1", "source": "/etc/sysctl.conf",
			"sources": []any{map[string]any{"file": "/etc/sysctl.conf", "value": "1"}},
		}},
	}
	if diff := cmp.Diff(want, d.Objects); diff != "" {
		t.Errorf("objects (-want +got):\n%s", diff)
	}
	// vm.swappiness sets persisted without its source: the kind's script
	// is wrong, so the kind is failed rather than half recorded.
	if d.Coverage == nil || !cmp.Equal(d.Coverage.KindsFailed, []string{"Sysctl"}) {
		t.Errorf("coverage = %+v, want Sysctl failed", d.Coverage)
	}
	if d.Result != ResultPartial {
		t.Errorf("result = %s, want partial", d.Result)
	}
	if err := validateDocument(t, sch, d); err != nil {
		t.Errorf("document does not match the schema: %v", err)
	}
}

func TestBuildCoverage(t *testing.T) {
	tests := []struct {
		name       string
		write      func(w *wire.Writer)
		read, fail []string
	}{
		{
			name: "objects and a path error: read",
			write: func(w *wire.Writer) {
				_ = w.Object("Sysctl", "a.b", "live", []byte("1"))
				_ = w.Error("Sysctl", "/etc/sysctl.d/x.conf", "permission denied")
			},
			read: []string{"Sysctl"}, fail: []string{},
		},
		{
			name:  "no object and no error: read, empty",
			write: func(*wire.Writer) {},
			read:  []string{"Sysctl"}, fail: []string{},
		},
		{
			name:  "missing tool: failed",
			write: func(w *wire.Writer) { _ = w.Error("Sysctl", "sysctl", "sysctl: command not found") },
			read:  []string{}, fail: []string{"Sysctl"},
		},
		{
			name: "stopped by its time limit: failed even with objects",
			write: func(w *wire.Writer) {
				_ = w.Object("Sysctl", "a.b", "live", []byte("1"))
				_ = w.Error("Sysctl", "", "stopped after 60s, the time limit per step")
			},
			read: []string{}, fail: []string{"Sysctl"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := buildFrom(t, objectStream(t, true, tt.write), objectInput(t))
			want := &Coverage{KindsRead: tt.read, KindsFailed: tt.fail}
			if diff := cmp.Diff(want, d.Coverage); diff != "" {
				t.Errorf("coverage (-want +got):\n%s", diff)
			}
		})
	}
}

func TestBuildRefusesObjects(t *testing.T) {
	stream := objectStream(t, true, func(w *wire.Writer) {
		_ = w.Object("Widget", "nginx", "version", []byte("1.22"))
		_ = w.Object("Sysctl", "bad\xff", "live", []byte("1"))
	})
	d := buildFrom(t, stream, objectInput(t))
	if len(d.Objects) != 0 {
		t.Errorf("objects = %+v, want none", d.Objects)
	}
	var msgs []string
	for _, e := range d.Errors {
		msgs = append(msgs, e.Kind+": "+e.Message)
	}
	joined := strings.Join(msgs, "\n")
	if !strings.Contains(joined, "Widget: objects of a kind this engine does not know") ||
		!strings.Contains(joined, "Sysctl: an object without a valid identity") {
		t.Errorf("errors:\n%s", joined)
	}
	if _, err := Build(context.Background(), bytes.NewReader(stream), Input{
		Target: "t", PassID: testPass, Privilege: PrivilegeRoot, HostKeySHA256: testFingerprint(), Ran: []string{"Sysctl"}, Seal: testSeal,
	}); err == nil {
		t.Error("Build accepted kinds that ran without a kind set")
	}
}

// TestBuildSealsSensitiveFields checks that the document holds the keyed
// hash of each sensitive field, never the value the host sent, and that
// the other fields stay as sent.
func TestBuildSealsSensitiveFields(t *testing.T) {
	const command = "mysqldump -uroot -phunter2-secret --all-databases"
	stream := objectStream(t, true, func(w *wire.Writer) {
		for _, f := range [][2]string{
			{"source", "usercrontab"}, {"user", "root"}, {"file", "/var/spool/cron/crontabs/root"},
			{"schedule", "30 2 * * *"}, {"command", command},
		} {
			_ = w.Object("Cron", "root/0123456789ab", f[0], []byte(f[1]))
		}
	})
	in := testInput()
	in.Kinds = builtinKinds(t)
	in.Ran = []string{"Cron"}
	d := buildFrom(t, stream, in)
	want := []Object{{Kind: "Cron", ID: "root/0123456789ab", Status: map[string]any{
		"source": "usercrontab", "user": "root", "file": "/var/spool/cron/crontabs/root",
		"schedule": "30 2 * * *", "command": testSeal([]byte(command)),
	}}}
	if diff := cmp.Diff(want, d.Objects); diff != "" {
		t.Errorf("objects (-want +got):\n%s", diff)
	}
	if d.Result != ResultComplete {
		t.Errorf("result = %s, errors %+v", d.Result, d.Errors)
	}
	if err := validateDocument(t, compileSchema(t), d); err != nil {
		t.Errorf("document does not match the schema: %v", err)
	}
}

func TestBuildNeedsSeal(t *testing.T) {
	in := testInput()
	in.Seal = nil
	if _, err := Build(context.Background(), bytes.NewReader(nil), in); err == nil || !strings.Contains(err.Error(), "no seal") {
		t.Errorf("Build without a seal: error = %v, want one", err)
	}
}

func contentStream(t *testing.T, footer bool, write func(w *wire.Writer)) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := wire.NewWriter(&buf)
	if err := w.Header(wire.Header{ScriptVersion: ScriptVersion, PassID: testPass, StartedAt: testStart}); err != nil {
		t.Fatal(err)
	}
	write(w)
	if footer {
		if err := w.Footer(testEnd); err != nil {
			t.Fatal(err)
		}
	}
	return buf.Bytes()
}

func TestReadContent(t *testing.T) {
	want := map[string]int64{"/etc/a": 100, "/etc/b": 100, "/etc/c": 4, "/etc/d": 100}
	stream := contentStream(t, true, func(w *wire.Writer) {
		_ = w.Chunk("/etc/a", 0, []byte("first "))
		_ = w.Chunk("/etc/a", 1, []byte("second"))
		_ = w.Chunk("/etc/b", 1, []byte("out of order"))
		_ = w.Chunk("/etc/c", 0, []byte("too long"))
		_ = w.Error("File", "/etc/d", "permission denied")
		_ = w.Chunk("/etc/x", 0, []byte("not asked for"))
	})
	got, err := ReadContent(context.Background(), bytes.NewReader(stream), testPass, want, wire.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Whole {
		t.Error("stream not whole")
	}
	if diff := cmp.Diff(map[string][]byte{"/etc/a": []byte("first second")}, got.Files); diff != "" {
		t.Errorf("files (-want +got):\n%s", diff)
	}
	wantErrs := []Error{
		{Kind: "File", Scope: "/etc/b", Message: "content chunks out of order"},
		{Kind: "File", Scope: "/etc/c", Message: "content larger than the limit"},
		{Kind: "File", Scope: "/etc/d", Message: "permission denied"},
		{Kind: "File", Scope: "/etc/x", Message: "content that was not asked for"},
	}
	if diff := cmp.Diff(wantErrs, got.Errors); diff != "" {
		t.Errorf("errors (-want +got):\n%s", diff)
	}
}

func TestReadContentCutOff(t *testing.T) {
	want := map[string]int64{"/etc/a": 100, "/etc/b": 100}
	stream := contentStream(t, false, func(w *wire.Writer) {
		_ = w.Chunk("/etc/a", 0, []byte("whole"))
		_ = w.Chunk("/etc/b", 0, []byte("cut"))
	})
	got, err := ReadContent(context.Background(), bytes.NewReader(stream), testPass, want, wire.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Whole {
		t.Error("a stream without footer reported whole")
	}
	if _, ok := got.Files["/etc/b"]; ok {
		t.Error("the file being received when the stream broke was kept")
	}
	if string(got.Files["/etc/a"]) != "whole" {
		t.Errorf("files = %v, want /etc/a kept", got.Files)
	}
}
