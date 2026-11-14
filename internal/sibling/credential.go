// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package sibling

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"
)

// The credential helper protocol is documented in
// docs/reference/lemano/credential-helpers.md. A helper is the sibling
// lemano-SCHEME, run as "lemano-SCHEME credential get" with a JSON request
// on standard input; it answers with JSON on standard output.

// Purposes a password can be asked for.
const (
	PurposeLogin = "login"
	PurposeSudo  = "sudo"
)

// CredentialRequest is what a helper reads on standard input.
type CredentialRequest struct {
	// Reference is the whole reference, scheme included.
	Reference string `json:"reference"`
	// Target is the name of the target the password is for.
	Target string `json:"target"`
	// Purposes are the passwords asked for: PurposeLogin and PurposeSudo.
	Purposes []string `json:"purposes"`
	// Directory is the folder of the target file that holds the
	// reference, for relative paths in it; omitted when there is none.
	Directory string `json:"directory,omitempty"`
}

// CredentialResponse is what a helper prints on standard output. A field
// the helper does not know is ignored by the reader, and one it does not
// print is empty.
type CredentialResponse struct {
	// Passwords has the password of each purpose that could be given.
	Passwords map[string]string `json:"passwords"`
	// Errors has, for each purpose that could not be given, why. The
	// reason must not hold a password.
	Errors map[string]string `json:"errors,omitempty"`
}

// Limits of a helper run.
const (
	// CredentialTimeout is how long a helper may take. It may start a
	// program that reads an inventory or asks a remote service.
	CredentialTimeout = time.Minute
	// MaxCredentialOutput bounds what a helper may print on standard
	// output.
	MaxCredentialOutput = 1 << 20
	// MaxCredentialDiagnostic bounds the standard error kept and shown.
	MaxCredentialDiagnostic = 1 << 10
	// maxStderrRead bounds what is read from standard error at all.
	maxStderrRead = 64 << 10
)

// credentialTimeout is CredentialTimeout; tests shorten it.
var credentialTimeout = CredentialTimeout

// SetCredentialTimeoutForTest changes the timeout and returns a function
// that restores it. Only tests call it.
func SetCredentialTimeoutForTest(d time.Duration) (restore func()) {
	old := credentialTimeout
	credentialTimeout = d
	return func() { credentialTimeout = old }
}

// CredentialResult is the answer for one purpose: the password, or why
// there is none. The password is the caller's to wipe.
type CredentialResult struct {
	Password []byte
	Err      error
}

// Credentials runs the helper lemano-scheme from folder once, for every
// purpose in req, and returns one result per purpose. The helper gets the
// request on standard input and the process's environment. Whatever it
// fails with, an error never holds a password: standard output is never
// shown and standard error, which is, is cut and has any password the
// helper gave removed from it.
func Credentials(ctx context.Context, folder, scheme string, req CredentialRequest) map[string]CredentialResult {
	results := make(map[string]CredentialResult, len(req.Purposes))
	failAll := func(err error) map[string]CredentialResult {
		for _, p := range req.Purposes {
			results[p] = CredentialResult{Err: err}
		}
		return results
	}
	path, err := Path(folder, scheme)
	if err != nil {
		return failAll(err)
	}
	body, err := json.Marshal(req)
	if err != nil {
		return failAll(fmt.Errorf("encode the request: %w", err))
	}

	ctx, cancel := context.WithTimeout(ctx, credentialTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "credential", "get") //nolint:gosec // a program installed beside lemano, named by the reference's scheme
	cmd.Stdin = bytes.NewReader(body)
	stdout := &cappedBuffer{limit: MaxCredentialOutput}
	stderr := &cappedBuffer{limit: maxStderrRead}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = time.Second
	runErr := cmd.Run()
	defer func() {
		clear(body)
		clear(stdout.buf.Bytes())
		clear(stderr.buf.Bytes())
	}()

	var resp CredentialResponse
	parsed := false
	if stdout.buf.Len() > 0 && !stdout.over {
		parsed = json.Unmarshal(stdout.buf.Bytes(), &resp) == nil
	}
	diagnostic := func() string { return scrub(stderr.buf.String(), resp.Passwords) }

	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return failAll(fmt.Errorf("%s%s did not answer in %s", Prefix, scheme, credentialTimeout))
	case ctx.Err() != nil:
		return failAll(ctx.Err())
	case stdout.over:
		return failAll(fmt.Errorf("%s%s printed more than %d bytes", Prefix, scheme, MaxCredentialOutput))
	case runErr != nil:
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			msg := fmt.Sprintf("%s%s failed (exit status %d)", Prefix, scheme, ee.ExitCode())
			if d := diagnostic(); d != "" {
				msg += ": " + d
			}
			return failAll(errors.New(msg))
		}
		return failAll(fmt.Errorf("run %s%s: %w", Prefix, scheme, runErr))
	case !parsed:
		return failAll(fmt.Errorf("%s%s did not print a JSON answer", Prefix, scheme))
	}

	for _, p := range req.Purposes {
		if pw, ok := resp.Passwords[p]; ok && pw != "" {
			results[p] = CredentialResult{Password: []byte(pw)}
			continue
		}
		why := scrub(resp.Errors[p], resp.Passwords)
		if why == "" {
			why = "the helper gave no password for it"
		}
		results[p] = CredentialResult{Err: fmt.Errorf("%s%s: %s", Prefix, scheme, cut(why))}
	}
	// The parsed strings cannot be cleared; they are short-lived copies
	// of what the caller now holds.
	return results
}

// scrub removes the passwords from text and makes it fit to show: control
// characters become spaces and it is cut.
func scrub(text string, passwords map[string]string) string {
	for _, pw := range passwords {
		if pw != "" {
			text = strings.ReplaceAll(text, pw, "(secret)")
		}
	}
	text = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, text)
	return cut(strings.TrimSpace(text))
}

// cut shortens text to MaxCredentialDiagnostic bytes, at a character.
func cut(text string) string {
	if len(text) <= MaxCredentialDiagnostic {
		return text
	}
	text = text[:MaxCredentialDiagnostic]
	for len(text) > 0 && !utf8.ValidString(text) {
		text = text[:len(text)-1]
	}
	return text + "..."
}

// cappedBuffer keeps the first limit bytes written and notes that more
// came.
type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
	over  bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.buf.Len(); len(p) > room {
		b.over = true
		_, _ = b.buf.Write(p[:max(room, 0)])
		return len(p), nil
	}
	return b.buf.Write(p)
}
