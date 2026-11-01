// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"strings"
	"testing"
)

func TestMergeStreams(t *testing.T) {
	facts := "H\t1\t0.4.0\tpass-1\t2026-10-31T10:00:00Z\nF\thostname\taG9zdA==\nZ\tF=1,H=1\t2026-10-31T10:00:01Z\n"
	sysctl := "H\t1\t0.4.0\tpass-1\t2026-10-31T10:00:00Z\nO\tSysctl\ta2V5\tdmFsdWU=\tMQ==\nE\tSysctl\t\tZmFpbGVk\nZ\tE=1,H=1,O=1\t2026-10-31T10:00:03Z\n"
	empty := "H\t1\t0.4.0\tpass-1\t2026-10-31T10:00:00Z\nZ\tH=1\t2026-10-31T10:00:02Z\n"
	got := string(MergeStreams([][]byte{[]byte(facts), []byte(sysctl), []byte(empty)}))
	want := "H\t1\t0.4.0\tpass-1\t2026-10-31T10:00:00Z\nF\thostname\taG9zdA==\nO\tSysctl\ta2V5\tdmFsdWU=\tMQ==\nE\tSysctl\t\tZmFpbGVk\nZ\tH=1,E=1,F=1,O=1\t2026-10-31T10:00:03Z\n"
	if got != want {
		t.Fatalf("merged:\n%s\nwant:\n%s", got, want)
	}
}

// A stream cut short, or whose footer does not count its records, leaves
// the merged stream without a footer: the pass reads it as cut short.
func TestMergeStreamsNotWhole(t *testing.T) {
	facts := "H\t1\t0.4.0\tpass-1\t2026-10-31T10:00:00Z\nF\thostname\taG9zdA==\nZ\tF=1,H=1\t2026-10-31T10:00:01Z\n"
	for name, s := range map[string]string{
		"cut":        "H\t1\t0.4.0\tpass-1\t2026-10-31T10:00:00Z\nO\tSysctl\ta2V5\tdmFsdWU=\tMQ==\n",
		"miscounted": "H\t1\t0.4.0\tpass-1\t2026-10-31T10:00:00Z\nO\tSysctl\ta2V5\tdmFsdWU=\tMQ==\nZ\tH=1,O=2\t2026-10-31T10:00:03Z\n",
		"uncounted":  "H\t1\t0.4.0\tpass-1\t2026-10-31T10:00:00Z\nO\tSysctl\ta2V5\tdmFsdWU=\tMQ==\nZ\tH=1\t2026-10-31T10:00:03Z\n",
		"empty":      "",
	} {
		got := string(MergeStreams([][]byte{[]byte(facts), []byte(s)}))
		if strings.Contains(got, "\nZ\t") {
			t.Errorf("%s: merged stream has a footer:\n%s", name, got)
		}
		if !strings.HasPrefix(got, "H\t") || strings.Count(got, "H\t") != 1 {
			t.Errorf("%s: merged stream has not one header:\n%s", name, got)
		}
	}
}

// A footer must count exactly the records its stream holds. Each direction
// is checked on its own: a count the records do not reach (including a type
// with no record at all) and records the footer does not count (including
// a type it counts fewer of). Either one means lines were lost or added
// after the footer was written, so the merged stream gets no footer.
func TestMergeStreamsCountMismatch(t *testing.T) {
	const (
		facts  = "H\t1\t0.4.0\tpass-1\t2026-10-31T10:00:00Z\nF\thostname\taG9zdA==\nZ\tF=1,H=1\t2026-10-31T10:00:01Z\n"
		header = "H\t1\t0.4.0\tpass-1\t2026-10-31T10:00:00Z\n"
		record = "O\tSysctl\ta2V5\tdmFsdWU=\tMQ==\n"
	)
	for name, s := range map[string]string{
		// The footer counts more than the stream holds.
		"footer counts a type with no record": header + "Z\tH=1,O=1\t2026-10-31T10:00:03Z\n",
		"footer counts more of a type":        header + record + "Z\tH=1,O=3\t2026-10-31T10:00:03Z\n",
		"footer counts an unseen type too":    header + record + "Z\tE=1,H=1,O=1\t2026-10-31T10:00:03Z\n",
		// The stream holds more than the footer counts.
		"records of a type the footer omits": header + record + "Z\tH=1\t2026-10-31T10:00:03Z\n",
		"footer counts fewer of a type":      header + record + record + "Z\tH=1,O=1\t2026-10-31T10:00:03Z\n",
		"records of an omitted type besides": header + record + "E\tSysctl\t\tZmFpbGVk\nZ\tH=1,O=1\t2026-10-31T10:00:03Z\n",
	} {
		got := string(MergeStreams([][]byte{[]byte(facts), []byte(s)}))
		if strings.Contains(got, "\nZ\t") {
			t.Errorf("%s: merged stream has a footer:\n%s", name, got)
		}
		if !strings.HasPrefix(got, "H\t") || strings.Count(got, "H\t") != 1 {
			t.Errorf("%s: merged stream has not one header:\n%s", name, got)
		}
	}
}
