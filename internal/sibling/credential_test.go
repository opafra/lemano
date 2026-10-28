// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package sibling

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func request(purposes ...string) CredentialRequest {
	return CredentialRequest{Reference: "demo://web?x=1", Target: "web-01", Purposes: purposes, Directory: "/work/targets"}
}

func TestCredentialsAsksTheHelperOnceForEveryPurpose(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	writeProgram(t, dir, "demo", `echo "$@" >> '`+log+`'
cat > '`+log+`.stdin'
printf '{"passwords":{"login":"login-pw","sudo":"sudo-pw"},"somethingNew":[1,2]}'`)

	got := Credentials(t.Context(), dir, "demo", request("login", "sudo"))
	if got["login"].Err != nil || string(got["login"].Password) != "login-pw" || got["sudo"].Err != nil || string(got["sudo"].Password) != "sudo-pw" {
		t.Fatalf("results = %+v", got)
	}
	calls, _ := os.ReadFile(log) //nolint:gosec // G304: a test reads the file it wrote
	if string(calls) != "credential get\n" {
		t.Errorf("the helper was run as %q, once", calls)
	}
	stdin, _ := os.ReadFile(log + ".stdin") //nolint:gosec // G304: a test reads the file it wrote
	var sent map[string]any
	if err := json.Unmarshal(stdin, &sent); err != nil {
		t.Fatalf("stdin %q: %v", stdin, err)
	}
	if sent["reference"] != "demo://web?x=1" || sent["target"] != "web-01" || sent["directory"] != "/work/targets" {
		t.Errorf("request = %v", sent)
	}
	if p, _ := sent["purposes"].([]any); len(p) != 2 || p[0] != "login" || p[1] != "sudo" {
		t.Errorf("purposes = %v", sent["purposes"])
	}
	if strings.Contains(string(stdin), "login-pw") {
		t.Error("the request holds a password")
	}
}

func TestCredentialsReasonsPerPurpose(t *testing.T) {
	dir := t.TempDir()
	writeProgram(t, dir, "demo", `printf '{"passwords":{"login":"login-pw"},"errors":{"sudo":"the host sets no sudo password"}}'`)
	got := Credentials(t.Context(), dir, "demo", request("login", "sudo"))
	if got["login"].Err != nil || got["sudo"].Err == nil || !strings.Contains(got["sudo"].Err.Error(), "sets no sudo password") {
		t.Fatalf("results = %+v", got)
	}
	// A purpose the helper says nothing about is an error too.
	writeProgram(t, dir, "empty", `printf '{}'`)
	if r := Credentials(t.Context(), dir, "empty", request("login"))["login"]; r.Err == nil || r.Password != nil {
		t.Errorf("an empty answer gave %+v", r)
	}
}

func TestCredentialsNonZeroExitIsAnErrorThatNeverEchoesThePassword(t *testing.T) {
	dir := t.TempDir()
	// The helper misbehaves: it prints the password on both streams and
	// fails. Neither stream may reach the error.
	writeProgram(t, dir, "demo", `printf '{"passwords":{"login":"`+"s3cr3t-pw"+`"}}'
echo "could not do it for s3cr3t-pw, sorry" >&2
exit 4`)
	got := Credentials(t.Context(), dir, "demo", request("login"))["login"]
	if got.Err == nil || got.Password != nil {
		t.Fatalf("result = %+v", got)
	}
	msg := got.Err.Error()
	if strings.Contains(msg, "s3cr3t-pw") {
		t.Errorf("the error repeats the password: %q", msg)
	}
	for _, want := range []string{"exit status 4", "could not do it for (secret), sorry"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q lacks %q", msg, want)
		}
	}
}

func TestCredentialsDiagnosticIsCapped(t *testing.T) {
	dir := t.TempDir()
	writeProgram(t, dir, "demo", `head -c 100000 /dev/zero | tr '\0' 'x' >&2
exit 1`)
	got := Credentials(t.Context(), dir, "demo", request("login"))["login"]
	if got.Err == nil || len(got.Err.Error()) > MaxCredentialDiagnostic+200 {
		t.Fatalf("error of %d bytes", len(got.Err.Error()))
	}
}

func TestCredentialsTimeout(t *testing.T) {
	dir := t.TempDir()
	writeProgram(t, dir, "demo", `sleep 30`)
	defer SetCredentialTimeoutForTest(300 * time.Millisecond)()
	start := time.Now()
	got := Credentials(t.Context(), dir, "demo", request("login", "sudo"))
	if time.Since(start) > 10*time.Second {
		t.Errorf("took %s", time.Since(start))
	}
	for p, r := range got {
		if r.Err == nil || !strings.Contains(r.Err.Error(), "did not answer") {
			t.Errorf("%s: %+v", p, r)
		}
	}
}

func TestCredentialsOversizedOutputIsRefused(t *testing.T) {
	dir := t.TempDir()
	writeProgram(t, dir, "demo", `printf '{"passwords":{"login":"'; head -c 3000000 /dev/zero | tr '\0' 'x'; printf '"}}'`)
	got := Credentials(t.Context(), dir, "demo", request("login"))["login"]
	if got.Err == nil || !strings.Contains(got.Err.Error(), "more than") || got.Password != nil {
		t.Errorf("result = %+v", got)
	}
}

func TestCredentialsNotJSON(t *testing.T) {
	dir := t.TempDir()
	writeProgram(t, dir, "demo", `echo "the password is `+"s3cr3t-pw"+`"`)
	got := Credentials(t.Context(), dir, "demo", request("login"))["login"]
	if got.Err == nil || strings.Contains(got.Err.Error(), "s3cr3t-pw") {
		t.Errorf("result = %+v", got)
	}
}

func TestCredentialsMissingHelper(t *testing.T) {
	got := Credentials(t.Context(), t.TempDir(), "nosuch", request("login"))["login"]
	if !errors.Is(got.Err, ErrNotFound) {
		t.Errorf("result = %+v", got)
	}
}

func TestCredentialsHelperIsNeverTakenFromPath(t *testing.T) {
	onPath := t.TempDir()
	writeProgram(t, onPath, "demo", `printf '{"passwords":{"login":"from-path"}}'`)
	t.Setenv("PATH", onPath+string(os.PathListSeparator)+os.Getenv("PATH"))
	got := Credentials(t.Context(), t.TempDir(), "demo", request("login"))["login"]
	if got.Err == nil || got.Password != nil {
		t.Errorf("a helper on PATH answered: %+v", got)
	}
}
