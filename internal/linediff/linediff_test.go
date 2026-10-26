// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package linediff

import (
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestUnified(t *testing.T) {
	tests := []struct {
		name string
		a, b string
		want string
	}{
		{"same", "a\nb\n", "a\nb\n", ""},
		{"replace a line", "a\nb\nc\n", "a\nB\nc\n",
			"@@ -1,3 +1,3 @@\n a\n-b\n+B\n c\n"},
		{"add at the end", "a\nb\n", "a\nb\nc\n",
			"@@ -1,2 +1,3 @@\n a\n b\n+c\n"},
		{"add at the start", "b\n", "a\nb\n",
			"@@ -1 +1,2 @@\n+a\n b\n"},
		{"remove everything", "a\nb\n", "",
			"@@ -1,2 +0,0 @@\n-a\n-b\n"},
		{"from nothing", "", "a\n",
			"@@ -0,0 +1 @@\n+a\n"},
		{"no newline at the end", "a\nb", "a\nb\n",
			"@@ -1,2 +1,2 @@\n a\n-b\n\\ No newline at end of file\n+b\n"},
		{"two hunks", "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n", "1\nX\n3\n4\n5\n6\n7\n8\n9\n10\nY\n12\n",
			"@@ -1,5 +1,5 @@\n 1\n-2\n+X\n 3\n 4\n 5\n@@ -8,5 +8,5 @@\n 8\n 9\n 10\n-11\n+Y\n 12\n"},
		{"one hunk when the contexts meet", "1\n2\n3\n4\n5\n6\n7\n8\n", "1\nX\n3\n4\n5\n6\nY\n8\n",
			"@@ -1,8 +1,8 @@\n 1\n-2\n+X\n 3\n 4\n 5\n 6\n-7\n+Y\n 8\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Unified([]byte(tt.a), []byte(tt.b), Options{})
			if diff := cmp.Diff(tt.want, got.Text); diff != "" {
				t.Errorf("Unified (-want +got):\n%s", diff)
			}
		})
	}
}

func TestCounts(t *testing.T) {
	got := Unified([]byte("a\nb\nc\n"), []byte("a\nx\ny\nc\nd\n"), Options{})
	if got.Removed != 1 || got.Added != 3 {
		t.Errorf("removed %d, added %d, want 1 and 3", got.Removed, got.Added)
	}
}

func TestMaxLines(t *testing.T) {
	var a, b strings.Builder
	for i := range 100 {
		a.WriteString("old " + string(rune('a'+i%26)) + "\n")
		b.WriteString("new " + string(rune('a'+i%26)) + "\n")
	}
	got := Unified([]byte(a.String()), []byte(b.String()), Options{MaxLines: 10})
	if lines := strings.Count(got.Text, "\n"); lines != 10 {
		t.Errorf("text has %d lines, want 10", lines)
	}
	// 100 removed and 100 added lines and one header, 10 written.
	if got.Omitted != 191 {
		t.Errorf("omitted = %d, want 191", got.Omitted)
	}
	if got.Removed != 100 || got.Added != 100 {
		t.Errorf("removed %d added %d, want 100 each: the counts are those of the whole diff", got.Removed, got.Added)
	}
}

// apply reads a unified diff written with enough context to cover both
// texts and returns the two texts it describes.
func apply(t *testing.T, text string) (a, b string) {
	t.Helper()
	var sa, sb strings.Builder
	for line := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		if line == "" {
			continue
		}
		switch line[0] {
		case '@', '\\':
		case ' ':
			sa.WriteString(line[1:] + "\n")
			sb.WriteString(line[1:] + "\n")
		case '-':
			sa.WriteString(line[1:] + "\n")
		case '+':
			sb.WriteString(line[1:] + "\n")
		default:
			t.Fatalf("unexpected line %q", line)
		}
	}
	return sa.String(), sb.String()
}

// lcs is the length of the longest common subsequence of two line lists,
// from which the fewest edits follow.
func lcs(a, b []string) int {
	prev := make([]int, len(b)+1)
	for i := range a {
		cur := make([]int, len(b)+1)
		for j := range b {
			if a[i] == b[j] {
				cur[j+1] = prev[j] + 1
			} else {
				cur[j+1] = max(prev[j+1], cur[j])
			}
		}
		prev = cur
	}
	return prev[len(b)]
}

func TestRandomTexts(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // a seeded generator: the same texts every run
	words := []string{"alpha", "beta", "gamma", "delta", "epsilon", ""}
	text := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = words[rng.IntN(len(words))]
		}
		return out
	}
	for range 400 {
		la, lb := text(rng.IntN(40)), text(rng.IntN(40))
		a := strings.Join(la, "\n")
		b := strings.Join(lb, "\n")
		if len(la) > 0 {
			a += "\n"
		}
		if len(lb) > 0 {
			b += "\n"
		}
		got := Unified([]byte(a), []byte(b), Options{Context: 1000})
		gotA, gotB := apply(t, got.Text)
		if a != b && (gotA != a || gotB != b) {
			t.Fatalf("the diff does not describe the texts\na = %q\nb = %q\ndiff:\n%s", a, b, got.Text)
		}
		if want := len(la) + len(lb) - 2*lcs(la, lb); got.Added+got.Removed != want {
			t.Fatalf("%d lines differ, the fewest is %d\na = %q\nb = %q", got.Added+got.Removed, want, a, b)
		}
	}
}

func TestTooManyChanges(t *testing.T) {
	var a, b strings.Builder
	a.WriteString("top\n")
	b.WriteString("top\n")
	for i := range 3000 {
		a.WriteString("old " + string(rune('a'+i%26)) + strings.Repeat("x", i%7) + "\n")
		b.WriteString("new " + string(rune('a'+i%26)) + strings.Repeat("y", i%5) + "\n")
	}
	a.WriteString("bottom\n")
	b.WriteString("bottom\n")
	got := Unified([]byte(a.String()), []byte(b.String()), Options{Context: 1})
	if got.Removed != 3000 || got.Added != 3000 {
		t.Errorf("removed %d added %d, want 3000 each", got.Removed, got.Added)
	}
	if !strings.HasPrefix(got.Text, "@@ -1,") || !strings.Contains(got.Text, "\n top\n-old") {
		t.Errorf("the text starts with %q, want the common first line as context", got.Text[:40])
	}
}
