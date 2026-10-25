// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"bytes"
	"context"
	"testing"

	"github.com/opafra/lemano/internal/wire"
)

// FuzzReadContent reads arbitrary content streams: it must never panic,
// never keep content that was not asked for, and never keep more than a
// file's limit.
func FuzzReadContent(f *testing.F) {
	f.Add([]byte("H\t1\t0.2.0\t" + testPass + "\t2026-11-04T09:12:20Z\nC\tL2V0Yy9h\t0\taGVsbG8=\nZ\tC=1,H=1\t2026-11-04T09:12:21Z\n"))
	f.Add([]byte("H\t1\t0.2.0\t" + testPass + "\t2026-11-04T09:12:20Z\nC\tL2V0Yy9h\t1\taGVsbG8=\n"))
	f.Add([]byte("garbage"))
	want := map[string]int64{"/etc/a": 8}
	f.Fuzz(func(t *testing.T, stream []byte) {
		got, err := ReadContent(context.Background(), bytes.NewReader(stream), testPass, want, wire.Limits{MaxLineBytes: 1 << 16, MaxStreamBytes: 1 << 20})
		if err != nil {
			return
		}
		for path, content := range got.Files {
			limit, ok := want[path]
			if !ok || int64(len(content)) > limit {
				t.Errorf("kept %d bytes for %q", len(content), path)
			}
		}
	})
}
