// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"testing"

	"github.com/opafra/lemano/internal/kinds"
	"github.com/opafra/lemano/internal/testutil"
)

// newBuiltinHarness is a harness whose engine reads every built-in kind,
// whatever kind set the other tests use.
func newBuiltinHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	set, err := kinds.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	h.eng.kinds = set
	return h
}

// builtinFile is a File object as the built-in File kind reports it, with
// extra fields (name, value) after the usual ones.
func builtinFile(path string, content []byte, extra ...[2]string) testutil.Object {
	sum := sha256.Sum256(content)
	fields := [][2]string{
		{"type", "file"}, {"owner", "root"}, {"group", "root"}, {"mode", "0644"},
		{"mtime", "1700000000"}, {"atime", "1700000001"},
		{"size", strconv.Itoa(len(content))}, {"sha256", hex.EncodeToString(sum[:])},
		{"ownership", "none"},
	}
	return testutil.Object{Kind: "File", ID: path, Fields: append(fields, extra...)}
}

func TestContentExcludePaths(t *testing.T) {
	h := newBuiltinHarness(t)
	secret := []byte("token=s3cr3t-value\n")
	changed := []byte("token=an0ther-value\n")
	hosts := []byte("127.0.0.1 localhost\n")
	h.host("web-07",
		inventory(builtinFile("/etc/app/token", secret), builtinFile("/etc/hosts", hosts)),
		contentResponse(testutil.Content{Path: "/etc/hosts", Data: hosts}),
		inventory(builtinFile("/etc/app/token", changed), builtinFile("/etc/hosts", hosts)),
	)
	tg := target("web-07", nil)
	tg.Discovery.ContentExcludePaths = []string{"/etc/app"}

	first := h.discoverFull(t, tg)
	if first.Generation == nil || *first.Generation != 0 {
		t.Fatalf("first pass = %+v, want generation 0", first)
	}
	if n := len(h.fake.Calls()); n != 2 {
		t.Fatalf("%d scripts ran, want the inventory and one content script", n)
	}
	if bytes.Contains(h.fake.Calls()[1].Script, []byte("/etc/app/token")) || bytes.Contains(h.fake.Calls()[1].Script, []byte(b64("/etc/app/token"))) {
		t.Error("the content script asked for a file whose content the target excludes")
	}
	st := h.record(t, 0, "File//etc/app/token")["status"].(map[string]any)
	if st["contentExcluded"] != true || st["sha256Mac"] == nil || st["content"] != nil || st["contentHash"] != nil || st["sha256"] != nil {
		t.Errorf("status = %v, want contentExcluded with sha256Mac and no content", st)
	}
	if bytes.Contains(h.storeBytes(t), secret) {
		t.Error("the store holds the excluded content")
	}

	// A change of the excluded file is still seen, without its content.
	second := h.discoverFull(t, tg)
	if second.Generation == nil || *second.Generation != 1 || second.Objects == nil || len(second.Objects.Changed) != 1 || second.Objects.Changed[0] != "File//etc/app/token" {
		t.Fatalf("second pass = %+v, want generation 1 with the token file changed", second)
	}
	// The fourth script reads the host's logs, for the change's
	// attribution.
	if calls := h.fake.Calls(); len(calls) != 4 || !bytes.Contains(calls[3].Script, []byte("LEMANO_EVIDENCE_SINCE=")) {
		t.Errorf("%d scripts ran in all, want no content script on the second pass", len(calls))
	}
}

func TestEngineFieldsFromTheHostAreDropped(t *testing.T) {
	h := newBuiltinHarness(t)
	c := []byte("PermitRootLogin no\n")
	h.host("web-07",
		inventory(builtinFile("/etc/ssh/sshd_config", c,
			[2]string{"contentHash", "hmac-sha256:forged"},
			[2]string{"oversize", "true"},
			[2]string{"parkedCopies.0", "/etc/ssh/sshd_config.dpkg-dist"},
		)),
		contentResponse(testutil.Content{Path: "/etc/ssh/sshd_config", Data: c}),
	)
	res := h.discoverFull(t, target("web-07", nil))
	if res.Generation == nil {
		t.Fatalf("pass = %+v", res)
	}
	st := h.record(t, 0, "File//etc/ssh/sshd_config")["status"].(map[string]any)
	if st["oversize"] != nil || st["parkedCopies"] != nil || st["contentHash"] == "hmac-sha256:forged" || st["content"] == nil {
		t.Errorf("status = %v, want the host's engine fields dropped and the content stored", st)
	}
}

func TestBinaryContent(t *testing.T) {
	h := newBuiltinHarness(t)
	bin := []byte{0x7f, 'E', 'L', 'F', 0, 1, 2}
	text := []byte("plain text\n")
	inv := inventory(builtinFile("/etc/blob.bin", bin), builtinFile("/etc/plain", text))
	h.host("web-07",
		inv,
		contentResponse(testutil.Content{Path: "/etc/blob.bin", Data: bin}, testutil.Content{Path: "/etc/plain", Data: text}),
		inv,
	)
	tg := target("web-07", nil)
	h.discoverFull(t, tg)
	if st := h.record(t, 0, "File//etc/blob.bin")["status"].(map[string]any); st["binary"] != true {
		t.Errorf("binary file status = %v, want binary", st)
	}
	if st := h.record(t, 0, "File//etc/plain")["status"].(map[string]any); st["binary"] != nil {
		t.Errorf("text file status = %v, want no binary field", st)
	}
	// Content reused from the latest generation keeps its binary field,
	// so an unchanged file keeps its record.
	second := h.discoverFull(t, tg)
	if second.Result != "unchanged" || len(h.fake.Calls()) != 3 {
		t.Errorf("second pass = %+v after %d scripts, want unchanged without a content script", second, len(h.fake.Calls()))
	}
}
