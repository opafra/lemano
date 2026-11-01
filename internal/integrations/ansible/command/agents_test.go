// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/term"
)

type errorDoc struct {
	FormatVersion string `json:"formatVersion"`
	Error         struct {
		Reason   string `json:"reason"`
		ExitCode int    `json:"exitCode"`
		Message  string `json:"message"`
		Hint     string `json:"hint"`
	} `json:"error"`
}

func TestJSONErrorOfAUsageMistake(t *testing.T) {
	for _, args := range [][]string{
		{"import", "--nope", "-o", "json"},
		{"frobnicate", "--output=json"},
		{"credential", "-ojson"},
	} {
		code, stdout, stderr := run(t, &fakeClient{t: t}, args...)
		if code != ExitUsage || stdout != "" {
			t.Errorf("%v: exit %d, stdout %q", args, code, stdout)
			continue
		}
		if strings.Count(stderr, "\n") != 1 || strings.Contains(stderr, "error:") {
			t.Errorf("%v: stderr is not one JSON line:\n%s", args, stderr)
			continue
		}
		var d errorDoc
		if err := json.Unmarshal([]byte(stderr), &d); err != nil {
			t.Errorf("%v: %v\n%s", args, err, stderr)
			continue
		}
		if d.FormatVersion != "1.0" || d.Error.Reason != "Invalid" || d.Error.ExitCode != 2 || d.Error.Message == "" ||
			!strings.Contains(d.Error.Hint, "lemano ansible --help") {
			t.Errorf("%v: %+v", args, d)
		}
	}
	// Without -o json: the text.
	_, _, stderr := run(t, &fakeClient{t: t}, "frobnicate")
	if !strings.HasPrefix(stderr, "error: ") || !strings.Contains(stderr, "Run 'lemano ansible --help' for usage.") {
		t.Errorf("text: %q", stderr)
	}
}

func TestJSONErrorOfAFailureAndOfAPartialResult(t *testing.T) {
	// A failure with a message: its code and reason.
	code, _, stderr := run(t, &fakeClient{t: t, importAnsible: func(ImportRequest) (*ImportResponse, error) {
		return nil, &exitError{code: ExitInterrupted, msg: "import interrupted: nothing was written"}
	}}, "import", "-o", "json")
	var d errorDoc
	if err := json.Unmarshal([]byte(stderr), &d); err != nil || code != ExitInterrupted || d.Error.Reason != "Canceled" || d.Error.ExitCode != 130 {
		t.Errorf("exit %d, %v, %+v\n%s", code, err, d, stderr)
	}
	// An exit code the command reported in its output adds no error.
	code, _, stderr = run(t, &fakeClient{t: t, importAnsible: func(ImportRequest) (*ImportResponse, error) {
		return sampleResponse(), nil
	}}, "import", "--from-json", "inv.json", "--out", "x.yaml", "-o", "json")
	if code != ExitPartial || stderr != "" {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}

func TestDocumentsCarryFormatVersion(t *testing.T) {
	_, stdout, _ := run(t, &fakeClient{t: t, importAnsible: func(ImportRequest) (*ImportResponse, error) {
		return sampleResponse(), nil
	}}, "import", "--from-json", "inv.json", "--out", "x.yaml", "-o", "json")
	if !strings.HasPrefix(stdout, "{\n  \"formatVersion\": \"1.0\",") {
		t.Errorf("import:\n%.200s", stdout)
	}
	out, _ := endReport(t, testKey, "json")
	if !strings.HasPrefix(out, "{\n  \"formatVersion\": \"1.0\",") {
		t.Errorf("check:\n%.200s", out)
	}
}

// The command that approves a revert of a host of an inventory is the
// wrapper's own, with the user's arguments.
func TestWrappedRevertNamesItsOwnApprovingCommand(t *testing.T) {
	var limit string
	var core []string
	a := wrapApp(t, &limit, &core)
	if err := a.runWrapped(a.rootCommand(), "revert", []string{"-i", "h.yml", "web1", "--to", "3", "/etc/my file"}); err != nil {
		t.Fatal(err)
	}
	i := slices.Index(core, "--approve-command")
	if i < 0 || i+1 >= len(core) {
		t.Fatalf("core %v has no --approve-command", core)
	}
	want := "lemano ansible revert -i h.yml web1 --to 3 '/etc/my file'"
	if core[i+1] != want {
		t.Errorf("approve command %q, want %q", core[i+1], want)
	}
	// A digest the user gave is not repeated: the core adds the new one,
	// and takes the one given for the revert's own flag, not a host.
	core = nil
	digest := "hmac-sha256:" + strings.Repeat("a", 64)
	if err := a.runWrapped(a.rootCommand(), "revert", []string{"-i", "h.yml", "web1", "--to", "3", "--expect-plan", digest, "--no-trial"}); err != nil {
		t.Fatal(err)
	}
	i = slices.Index(core, "--approve-command")
	if i < 0 || core[i+1] != "lemano ansible revert -i h.yml web1 --to 3 --no-trial" {
		t.Errorf("core %v: the approve command still names the old digest", core)
	}
	if j := slices.Index(core, "--expect-plan"); j < 0 || core[j+1] != digest {
		t.Errorf("core %v lacks --expect-plan with its digest", core)
	}
	// Only a revert is asked to name one.
	if err := a.runWrapped(a.rootCommand(), "discover", []string{"-i", "h.yml"}); err != nil || slices.Contains(core, "--approve-command") {
		t.Errorf("discover: %v, core %v", err, core)
	}
}

// codify --write asks for approval on a terminal; without one it fails at
// once, before any work, instead of waiting on a pipe.
func TestCodifyWriteWithoutTerminalFailsAtOnce(t *testing.T) {
	a := &app{opts: Options{
		Stdin:           strings.NewReader("yes\n"),
		StdinIsTerminal: func() bool { return false },
	}}
	err := a.runCodify(t.Context(), []string{"site.yml", "--write"})
	if exitCode(err) != ExitUsage || err == nil || !strings.Contains(err.Error(), "no terminal") ||
		!strings.Contains(err.Error(), "--auto-approve") || !strings.Contains(err.Error(), "--out") {
		t.Errorf("err = %v", err)
	}
}

// export --with-secrets asks for the vault password without echo; with no
// terminal it says to give a file.
func TestVaultPasswordWithoutTerminal(t *testing.T) {
	a := &app{opts: Options{ReadPassword: func(string) ([]byte, error) { return nil, term.ErrNoTerminal }}}
	_, err := a.vaultPassword("")
	if exitCode(err) != ExitUsage || err == nil || !strings.Contains(err.Error(), "no terminal") || !strings.Contains(err.Error(), "--vault-password-file") {
		t.Errorf("err = %v", err)
	}
}
