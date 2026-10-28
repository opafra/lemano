// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package client

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/connector"
)

func helperProgram(t *testing.T, dir, name, body string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the test programs are shell scripts")
	}
	if err := os.WriteFile(filepath.Join(dir, "lemano-"+name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil { //nolint:gosec // G306: a test program must be executable
		t.Fatal(err)
	}
}

// The login and the sudo password of a target come from one run of the
// helper, asked for before the connection: Prefetch groups the requests
// that name the same reference.
func TestExternalPasswordsAreFetchedOncePerTargetInOneRun(t *testing.T) {
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	helperProgram(t, dir, "demo", `echo run >> '`+runs+`'
cat > '`+runs+`.stdin'
printf '{"passwords":{"login":"login-pw","sudo":"sudo-pw"}}'`)
	h := credentialHelpers{folder: dir}
	p := connector.NewPasswords(nil, nil)
	p.Register(connector.SecretExternal, h.one)
	p.RegisterBatch(connector.SecretExternal, h.batch)

	ref, err := connector.ParseSecretRef("demo://web-01?x=1")
	if err != nil {
		t.Fatal(err)
	}
	res := p.Prefetch(t.Context(), []connector.PasswordRequest{
		{Ref: ref, Purpose: connector.PurposeLogin, Target: "web-01", Dir: "/work"},
		{Ref: ref, Purpose: connector.PurposeSudo, Target: "web-01", Dir: "/work"},
	})
	if !res[0].Done || !res[1].Done || res[0].Err != nil || res[1].Err != nil ||
		string(res[0].Secret.Bytes()) != "login-pw" || string(res[1].Secret.Bytes()) != "sudo-pw" {
		t.Fatalf("results = %+v", res)
	}
	if b, _ := os.ReadFile(runs); strings.Count(string(b), "run") != 1 { //nolint:gosec // G304: a test reads the file it wrote
		t.Errorf("the helper ran %q, want once", b)
	}
	stdin, _ := os.ReadFile(runs + ".stdin") //nolint:gosec // G304: a test reads the file it wrote
	for _, want := range []string{`"reference":"demo://web-01?x=1"`, `"target":"web-01"`, `"directory":"/work"`, `"login"`, `"sudo"`} {
		if !strings.Contains(string(stdin), want) {
			t.Errorf("request %s lacks %s", stdin, want)
		}
	}

	// One password asked for alone goes through the single path.
	s, err := p.Password(t.Context(), connector.PasswordRequest{Ref: ref, Purpose: connector.PurposeSudo, Target: "web-01"})
	if err != nil || string(s.Bytes()) != "sudo-pw" {
		t.Errorf("Password = %v, %v", s, err)
	}
}

func TestExternalPasswordWithoutItsHelperIsAnErrorThatNamesTheScheme(t *testing.T) {
	h := credentialHelpers{folder: t.TempDir()}
	ref, _ := connector.ParseSecretRef("demo://web")
	_, err := h.one(t.Context(), connector.PasswordRequest{Ref: ref, Purpose: connector.PurposeLogin, Target: "web"})
	if err == nil || !strings.Contains(err.Error(), "lemano-demo") || !strings.Contains(err.Error(), "login password") {
		t.Errorf("err = %v", err)
	}
}

func TestExternalPasswordErrorNeverHoldsWhatTheHelperPrinted(t *testing.T) {
	dir := t.TempDir()
	helperProgram(t, dir, "demo", `printf '{"passwords":{"login":"hunter2hunter2"}}'; echo "hunter2hunter2 was wrong" >&2; exit 1`)
	h := credentialHelpers{folder: dir}
	ref, _ := connector.ParseSecretRef("demo://web")
	_, err := h.one(t.Context(), connector.PasswordRequest{Ref: ref, Purpose: connector.PurposeLogin, Target: "web"})
	if err == nil || strings.Contains(err.Error(), "hunter2hunter2") {
		t.Errorf("err = %v", err)
	}
}
