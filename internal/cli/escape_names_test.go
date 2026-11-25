// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/cli/style"
)

// hostile are names a user of the host can give a file: a screen clear, a
// window title, and a line break.
var hostile = []string{"/srv/a\x1b[2J", "/srv/b\x1b]0;x\x07", "/srv/c\nFile /etc/shadow"}

// assertPlainNames fails when out holds a control character a terminal
// would act on, or lacks the escaped form of a hostile name. A colour
// code of the CLI's own is allowed.
func assertPlainNames(t *testing.T, out string) {
	t.Helper()
	plain := style.New(true)
	// What the CLI writes itself is known: take its codes out first.
	for _, s := range []string{plain.Green("\x00"), plain.Red("\x00"), plain.Yellow("\x00"), plain.Bold("\x00")} {
		prefix, suffix, _ := strings.Cut(s, "\x00")
		out = strings.ReplaceAll(strings.ReplaceAll(out, prefix, ""), suffix, "")
	}
	for _, bad := range []string{"\x1b", "\x07", "\r"} {
		if strings.Contains(out, bad) {
			t.Errorf("output holds the control character %q:\n%q", bad, out)
		}
	}
	for _, want := range []string{`/srv/a\x1b[2J`, `/srv/b\x1b]0;x\x07`, `/srv/c\x0aFile /etc/shadow`} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks the escaped name %q:\n%s", want, out)
		}
	}
}

func TestStateListEscapesNames(t *testing.T) {
	items := make([]v1alpha1.ObjectItem, 0, len(hostile))
	for _, id := range hostile {
		items = append(items, v1alpha1.ObjectItem{Kind: "File", ID: id, Notes: []string{"n" + id},
			Conditions: []v1alpha1.ObjectCondition{{Type: "Odd", Status: v1alpha1.ConditionUnknown, Reason: "EvaluationError", Message: "m" + id}}})
	}
	fc := &fakeClient{t: t, objects: func(v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error) {
		return &v1alpha1.ObjectList{Target: "web-07", Generation: 1, Items: items}, nil
	}}
	code, out, stderr := run(t, fc, "state", "list", "web-07")
	if code != ExitOK {
		t.Fatalf("exit code %d; stderr: %s", code, stderr)
	}
	assertPlainNames(t, out)
	// A line break in a name does not make a row of its own.
	for line := range strings.SplitSeq(out, "\n") {
		if strings.HasPrefix(line, "File /etc/shadow") {
			t.Errorf("a name made a line of its own: %q", line)
		}
	}
}

func TestDiffEscapesNamesAndKeepsColour(t *testing.T) {
	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(styled{&buf, style.New(true)})
	d := &v1alpha1.Diff{Target: "web1", From: 1, To: 2, Objects: v1alpha1.ObjectDiff{
		Added: hostile[:1], Removed: hostile[1:2], Changed: hostile[2:], Fields: map[string][]v1alpha1.FieldChange{},
	}}
	if err := printDiff(cmd, d); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	assertPlainNames(t, out)
	if !strings.Contains(out, "\x1b[32m  + /srv/a") {
		t.Errorf("the colour of an added line is gone:\n%q", out)
	}
}

func TestSummaryEscapesNames(t *testing.T) {
	g := v1alpha1.ChangeGroup{Kind: "File", Change: "changed", Count: 3, Objects: []string{"File/" + hostile[0], "File/" + hostile[1], "File/" + hostile[2]}}
	assertPlainNames(t, groupText(g))
}
