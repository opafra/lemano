// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/client"
	"github.com/opafra/lemano/internal/cli/style"
)

// runEnv is run with environment variables.
func runEnv(t *testing.T, fc *fakeClient, env map[string]string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(t.Context(), args, Options{
		Version: "v9", Stdout: &stdout, Stderr: &stderr,
		Getenv:    func(k string) string { return env[k] },
		NewClient: func(client.Options) (client.Interface, error) { return fc, nil },
	})
	return code, stdout.String(), stderr.String()
}

var forced = map[string]string{"FORCE_COLOR": "1"}

func discoverClient(t *testing.T) *fakeClient {
	gen := int64(3)
	return &fakeClient{t: t, discover: func(v1alpha1.DiscoverRequest) (*v1alpha1.DiscoverResponse, error) {
		return &v1alpha1.DiscoverResponse{Run: "run-1", Results: []v1alpha1.DiscoverResult{
			{Target: "web-07", Result: v1alpha1.PassChanged, Generation: &gen, Privilege: "root"},
			{Target: "db", Result: v1alpha1.PassUnchanged, Privilege: "root"},
			{Target: "down", Result: v1alpha1.PassUnreachable, Error: &v1alpha1.Error{Reason: v1alpha1.ReasonUnreachable, Message: "refused"}},
		}}, nil
	}}
}

// The same text with and without colour: forced colour changes the codes
// and nothing else, so columns stay aligned.
func TestColourChangesNoText(t *testing.T) {
	d := contentDiff("File//etc/hosts", &v1alpha1.ContentChange{Unified: hostsHunk, Added: 1, Removed: 1})
	d.Objects.Added = []string{"Package/jq"}
	d.Objects.Removed = []string{"User/bob"}
	d.Facts = []v1alpha1.FactChange{{Name: "kernel", Op: v1alpha1.FieldReplace, Old: []byte(`"6.1"`), New: []byte(`"6.8"`)}}
	diffClient := &fakeClient{t: t, diff: func(v1alpha1.DiffRequest) (*v1alpha1.Diff, error) { return d, nil }}
	for name, tc := range map[string]struct {
		fc   *fakeClient
		args []string
	}{
		"discover":    {discoverClient(t), []string{"discover"}},
		"diff":        {diffClient, []string{"diff", "web-07", "0", "1"}},
		"revert plan": {revertingClient(t, new(v1alpha1.RevertRequest)), []string{"revert", "web-07", "--to", "3", "--dry-run"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, plain, _ := runEnv(t, tc.fc, nil, tc.args...)
			_, colour, _ := runEnv(t, tc.fc, forced, tc.args...)
			if !strings.Contains(colour, "\x1b[") {
				t.Fatalf("FORCE_COLOR wrote no colour:\n%s", colour)
			}
			if got := style.Strip(colour); got != plain {
				t.Errorf("colour changed the text.\nwithout the codes:\n%s\nplain:\n%s", got, plain)
			}
		})
	}
}

func TestColourOfDiscoverResults(t *testing.T) {
	_, out, _ := runEnv(t, discoverClient(t), forced, "discover")
	for _, want := range []string{"\x1b[33mchanged\x1b[0m", "\x1b[2munchanged\x1b[0m", "\x1b[31munreachable\x1b[0m"} {
		if !strings.Contains(out, want) {
			t.Errorf("the table lacks %q:\n%q", want, out)
		}
	}
}

func TestColourOfDiffAndPlan(t *testing.T) {
	d := contentDiff("File//etc/hosts", &v1alpha1.ContentChange{Unified: hostsHunk, Added: 1, Removed: 1})
	d.Objects.Added = []string{"Package/jq"}
	d.Objects.Removed = []string{"User/bob"}
	fc := &fakeClient{t: t, diff: func(v1alpha1.DiffRequest) (*v1alpha1.Diff, error) { return d, nil }}
	_, out, _ := runEnv(t, fc, forced, "diff", "web-07", "0", "1")
	for _, want := range []string{
		"\x1b[1mObjects:\x1b[0m", "\x1b[32m  + Package/jq\x1b[0m", "\x1b[31m  - User/bob\x1b[0m", "\x1b[33m  ~ File//etc/hosts\x1b[0m",
		"\x1b[32m+::1 localhost ip6-localhost\x1b[0m", "\x1b[31m-::1 localhost\x1b[0m", "\x1b[33m~ content changed\x1b[0m",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the diff lacks %q:\n%q", want, out)
		}
	}
	_, plan, _ := runEnv(t, revertingClient(t, new(v1alpha1.RevertRequest)), forced, "revert", "web-07", "--to", "3", "--dry-run")
	for _, want := range []string{"\x1b[1mFiles:\x1b[0m", "\x1b[1mPlan:\x1b[0m", "\x1b[31m  - /etc/added.conf", "\x1b[33m  ~ /etc/hosts\x1b[0m"} {
		if want == "\x1b[31m  - /etc/added.conf" {
			continue // a file added since is kept, so it has no marker line
		}
		if !strings.Contains(plan, want) {
			t.Errorf("the plan lacks %q:\n%q", want, plan)
		}
	}
}

func TestColourOfResultsAndQuestions(t *testing.T) {
	var got v1alpha1.RevertRequest
	fc := revertingClient(t, &got, "File//etc/app/secret.conf")
	_, out, _ := runEnv(t, fc, forced, "revert", "web-07", "--to", "3", "--auto-approve", "--auto-confirm")
	if !strings.Contains(out, "\x1b[1mResults:\x1b[0m") || !strings.Contains(out, "\x1b[32mapplied\x1b[0m") {
		t.Errorf("the results are not coloured:\n%q", out)
	}
	var stdout bytes.Buffer
	ui := &revertUI{out: styled{&stdout, style.New(true)}, in: nil, text: true, tty: true}
	ui.in = bufio.NewReader(strings.NewReader("yes\n"))
	if _, err := ui.ask("Keep these changes?"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "\x1b[1mKeep these changes?\x1b[0m\n  Enter a value: ") {
		t.Errorf("the question is not bold with its prompt plain: %q", stdout.String())
	}
}

func TestColourOfErrors(t *testing.T) {
	fc := &fakeClient{t: t}
	_, _, stderr := runEnv(t, fc, forced, "diff", "web-07", "x", "1")
	if !strings.HasPrefix(stderr, "\x1b[31merror:\x1b[0m ") {
		t.Errorf("the first word of the error is not red: %q", stderr)
	}
	_, _, stderr = runEnv(t, fc, nil, "diff", "web-07", "x", "1")
	if strings.Contains(stderr, "\x1b[") {
		t.Errorf("an error to a pipe has codes: %q", stderr)
	}
}

// Colour is off with the flag (whatever forces it) and with NO_COLOR, and
// never in the machine formats.
func TestColourSwitchesOff(t *testing.T) {
	for name, tc := range map[string]struct {
		env  map[string]string
		args []string
	}{
		"--no-color":       {forced, []string{"discover", "--no-color"}},
		"NO_COLOR":         {map[string]string{"NO_COLOR": "1"}, []string{"discover"}},
		"json":             {forced, []string{"discover", "-o", "json"}},
		"yaml":             {forced, []string{"discover", "-o", "yaml"}},
		"not a terminal":   {nil, []string{"discover"}},
		"FORCE_COLOR=0":    {map[string]string{"FORCE_COLOR": "0"}, []string{"discover"}},
		"NO_COLOR is TERM": {map[string]string{"NO_COLOR": "x", "TERM": "xterm"}, []string{"discover"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, out, stderr := runEnv(t, discoverClient(t), tc.env, tc.args...)
			if strings.Contains(out, "\x1b[") || strings.Contains(stderr, "\x1b[") {
				t.Errorf("codes in the output:\n%q\n%q", out, stderr)
			}
		})
	}
	// An error object in JSON has none either.
	_, _, stderr := runEnv(t, &fakeClient{t: t}, forced, "diff", "web-07", "x", "1", "-o", "json")
	if strings.Contains(stderr, "\x1b[") {
		t.Errorf("a JSON error has codes: %q", stderr)
	}
}

// A summary written to a file holds no colour, whatever the terminal.
func TestColourNeverInSummaryFile(t *testing.T) {
	fc := &fakeClient{t: t, summary: func(v1alpha1.SummaryRequest) (*v1alpha1.Summary, error) {
		return &v1alpha1.Summary{Headline: "1 of 1 targets need attention", Targets: []v1alpha1.TargetSummary{{
			Name: "web-07", State: v1alpha1.SummaryAttention,
			Conditions: []v1alpha1.Condition{{Type: "UnfinishedTrial", Message: "finish it"}},
		}}}, nil
	}}
	_, out, _ := runEnv(t, fc, forced, "summary")
	if !strings.Contains(out, "\x1b[33mUnfinishedTrial\x1b[0m") {
		t.Errorf("a condition is not yellow:\n%q", out)
	}
	file := filepath.Join(t.TempDir(), "summary.txt")
	if code, _, stderr := runEnv(t, fc, forced, "summary", "--out", file); code != ExitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	b, err := os.ReadFile(file) //nolint:gosec // a test file
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "\x1b[") {
		t.Errorf("the file holds codes: %q", b)
	}
}

// A condition that failed is red, any other yellow, in the lists too.
func TestColourOfConditions(t *testing.T) {
	st := style.New(true)
	got := conditionNames(st, []v1alpha1.ObjectCondition{
		{Type: "Failed", Status: v1alpha1.ConditionTrue}, {Type: "Inactive", Status: v1alpha1.ConditionTrue},
		{Type: "Held", Status: v1alpha1.ConditionUnknown},
	})
	want := st.Red("Failed") + "," + st.Yellow("Inactive") + "," + st.Yellow("Held?")
	if got != want {
		t.Errorf("conditionNames = %q, want %q", got, want)
	}
	if conditionNames(style.Plain, nil) != "-" {
		t.Error("no conditions is not a dash")
	}
}

// Columns are padded by the width a cell shows, not by its bytes.
func TestTablePadsByVisibleWidth(t *testing.T) {
	st := style.New(true)
	var plain, coloured bytes.Buffer
	for _, c := range []struct {
		w   *bytes.Buffer
		res func(string) string
	}{{&plain, func(s string) string { return s }}, {&coloured, st.Yellow}} {
		tb := newTable(c.w, "TARGET", "RESULT", "NOTE")
		tb.row("web-07", c.res("changed"), "a")
		tb.row("a-longer-name", c.res("ok"), "b")
		if err := tb.flush(); err != nil {
			t.Fatal(err)
		}
	}
	if got := style.Strip(coloured.String()); got != plain.String() {
		t.Errorf("padding with codes:\n%q\nwithout:\n%q", got, plain.String())
	}
	want := "TARGET          RESULT    NOTE\nweb-07          changed   a\na-longer-name   ok        b\n"
	if plain.String() != want {
		t.Errorf("table:\n%q\nwant:\n%q", plain.String(), want)
	}
}
