// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/internal/canonical"
)

func TestGenerationNotRead(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	putTestTarget(t, s, "web-07")
	h, err := s.PutObject(ctx, map[string]any{"kind": "Cron", "id": "/etc/crontab/abc"})
	if err != nil {
		t.Fatal(err)
	}
	objects := map[string]canonical.Digest{"Cron//etc/crontab/abc": h}
	notRead := []NotRead{{Kind: "Cron", Source: "/etc/crontab", PassID: "pass-1", Objects: []string{"Cron//etc/crontab/abc"}}}

	g := testGeneration("web-07", "web-07", objects)
	g.Observation.NotRead = notRead
	written := mustAppend(t, s, g)
	read, err := s.Generation(ctx, "web-07", written.Seq)
	if err != nil {
		t.Fatalf("Generation: %v", err)
	}
	if diff := cmp.Diff(notRead, read.Observation.NotRead); diff != "" {
		t.Errorf("notRead read back (-want +got):\n%s", diff)
	}

	for _, tc := range []struct {
		name string
		n    NotRead
	}{
		{"an object the generation lacks", NotRead{Kind: "Cron", Source: "/etc/crontab", PassID: "p", Objects: []string{"Cron//etc/crontab/zzz"}}},
		{"an object of another kind", NotRead{Kind: "File", Source: "/etc/crontab", PassID: "p", Objects: []string{"Cron//etc/crontab/abc"}}},
		{"a relative source", NotRead{Kind: "Cron", Source: "crontab", PassID: "p", Objects: []string{"Cron//etc/crontab/abc"}}},
		{"no pass", NotRead{Kind: "Cron", Source: "/etc/crontab", Objects: []string{"Cron//etc/crontab/abc"}}},
		{"no objects", NotRead{Kind: "Cron", Source: "/etc/crontab", PassID: "p"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := testGeneration("web-07", "web-07", objects)
			g.Observation.NotRead = []NotRead{tc.n}
			if _, err := s.AppendGeneration(ctx, g, nil); !errors.Is(err, ErrInvalid) {
				t.Errorf("AppendGeneration: err = %v, want ErrInvalid", err)
			}
		})
	}
}
