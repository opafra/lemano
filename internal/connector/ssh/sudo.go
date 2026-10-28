// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ssh

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync"

	gossh "golang.org/x/crypto/ssh"

	"github.com/opafra/lemano/internal/connector"
)

// maxSudoChatter bounds what is kept of sudo's standard error before the
// script starts: its prompts and messages.
const maxSudoChatter = 64 << 10

// sudoPassword is a target's sudo password: fetched once, when a script
// first needs it (or before connecting, for one typed at a prompt), held
// for the session and wiped when it closes.
type sudoPassword struct {
	source connector.PasswordSource
	req    connector.PasswordRequest
	// prompt and marker are random per connection: sudo prints prompt
	// when it wants the password, and the shell it starts prints marker
	// before reading the script.
	prompt, marker string

	mu      sync.Mutex
	fetched bool
	secret  *connector.Secret
	err     error
	refused error // set once sudo refused the password: never tried again
	used    bool
}

// newSudoPassword returns the sudo password of t, or nil when t has none. pre
// is the password if it was fetched ahead of the connection, else nil.
func (c *Connector) newSudoPassword(ctx context.Context, t connector.Target, pre *connector.PasswordResult) (*sudoPassword, error) {
	if t.SudoPassword == "" {
		return nil, nil
	}
	ref, _ := connector.ParseSecretRef(t.SudoPassword) // checked by Validate
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		wipeResult(pre)
		return nil, err
	}
	n := hex.EncodeToString(nonce)
	sp := &sudoPassword{
		source: c.passwords,
		req: connector.PasswordRequest{Ref: ref, Purpose: connector.PurposeSudo, Dir: t.ReferenceDir,
			Target: t.Name, User: t.Login(), Address: t.Address()},
		prompt: "lemano-sudo-" + n + ":",
		marker: "lemano-sudo-ok-" + n,
	}
	if pre != nil {
		// A failure is kept until the sudo password is asked for: a pass
		// that never needs sudo's password does not fail for it.
		sp.fetched, sp.secret, sp.err = true, pre.Secret, pre.Err
	}
	if ref.Kind == connector.SecretPrompt {
		if _, err := sp.get(ctx); err != nil {
			return nil, &connector.SudoPasswordError{Address: t.Address(), User: t.Login(), Reason: err.Error()}
		}
	}
	return sp, nil
}

func (sp *sudoPassword) get(ctx context.Context) ([]byte, error) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if !sp.fetched {
		sp.fetched = true
		if sp.source == nil {
			sp.err = errNoPasswords
		} else {
			sp.secret, sp.err = sp.source.Password(ctx, sp.req)
		}
	}
	if sp.err != nil {
		return nil, sp.err
	}
	return sp.secret.Bytes(), nil
}

func (sp *sudoPassword) wipe() {
	if sp == nil {
		return
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	sp.secret.Wipe()
}

// command is what the login shell runs to run a script under sudo with
// the password: "sudo -v" reads the password on standard input after
// printing prompt and records the authentication, the login shell prints
// marker, then "sudo -n sh -s", the same command as without a password,
// reads the script from what follows. So a sudoers rule that allows
// "/bin/sh -s" covers both. Neither the password nor the script is on the
// command line.
//
// The authentication sudo -v records must not outlive the run: "sudo -K"
// removes it when the login shell exits, whether the script succeeded,
// failed or was interrupted.
func (sp *sudoPassword) command() string {
	return fmt.Sprintf(`trap 'sudo -K' EXIT; trap 'exit 129' HUP INT TERM; sudo -S -p '%s' -v && { printf '%%s\n' %s >&2; %s; }`,
		sp.prompt, sp.marker, sudoCommand)
}

// rootMarker is the first line of the script under sudo: it shows that
// sudo -n accepted the recorded authentication and the script runs.
func (sp *sudoPassword) rootMarker() string { return sp.marker + "-root" }

// sudoEvent is what the watcher of sudo's standard error saw.
type sudoEvent int

const (
	eventPrompt sudoEvent = iota // sudo asks for the password
	eventMarker                  // the password was taken: the script can follow
)

// sudoWatcher reads sudo's standard error. Before the marker it looks
// for the prompt (each time sudo asks: a second prompt means the password
// was refused) and keeps the text for an error; after the marker,
// everything is the script's standard error.
type sudoWatcher struct {
	prompt, marker []byte
	before         bytes.Buffer // up to the marker, capped
	prompts        int
	marked         bool
	after          io.Writer
}

// feed takes the next bytes of standard error and returns the events
// they complete.
func (w *sudoWatcher) feed(p []byte) []sudoEvent {
	if w.marked {
		_, _ = w.after.Write(p)
		return nil
	}
	if room := maxSudoChatter - w.before.Len(); room > 0 {
		w.before.Write(p[:min(room, len(p))])
	}
	var events []sudoEvent
	all := w.before.Bytes()
	if i := bytes.Index(all, append(w.marker, '\n')); i >= 0 {
		// The prompt can only come before the marker.
		events = append(events, w.newPrompts(all[:i])...)
		w.marked = true
		rest := all[i+len(w.marker)+1:]
		if len(rest) > 0 {
			_, _ = w.after.Write(bytes.Clone(rest))
		}
		w.before.Truncate(i)
		return append(events, eventMarker)
	}
	return append(events, w.newPrompts(all)...)
}

func (w *sudoWatcher) newPrompts(b []byte) []sudoEvent {
	var events []sudoEvent
	for n := bytes.Count(b, w.prompt); w.prompts < n; w.prompts++ {
		events = append(events, eventPrompt)
	}
	return events
}

// chatter is what sudo wrote before the script, escaped, for an error.
func (w *sudoWatcher) chatter() string {
	b := bytes.ReplaceAll(w.before.Bytes(), w.prompt, nil)
	return connector.EscapeDiagnostic(b)
}

// execSudoPassword runs script under sudo with the target's sudo
// password. The password is written only once sudo's own prompt has
// appeared, and only once: a second prompt means sudo refused it, and the
// run stops there rather than trying again.
func (s *session) execSudoPassword(ctx context.Context, script []byte, stdout io.Writer) (connector.Result, error) {
	sp := s.sudoPassword
	sp.mu.Lock()
	refused := sp.refused
	sp.mu.Unlock()
	if refused != nil {
		return connector.Result{}, refused
	}
	if ctx.Err() != nil {
		return connector.Result{}, context.Cause(ctx)
	}
	ch, err := s.client.NewSession()
	if err != nil {
		return connector.Result{}, fmt.Errorf("run on %s: %w", s.address, err)
	}
	defer func() { _ = ch.Close() }()
	stdin, err := ch.StdinPipe()
	if err != nil {
		return connector.Result{}, err
	}
	stderrPipe, err := ch.StderrPipe()
	if err != nil {
		return connector.Result{}, err
	}
	ch.Stdout = stdout
	if err := ch.Start(sp.command()); err != nil {
		return connector.Result{}, fmt.Errorf("run on %s: %w", s.address, err)
	}

	tail := &cappedBuffer{limit: connector.MaxStderr}
	w := &sudoWatcher{prompt: []byte(sp.prompt), marker: []byte(sp.marker), after: tail}
	events := make(chan sudoEvent, 4)
	go func() {
		defer close(events)
		buf := make([]byte, 4096)
		for {
			n, err := stderrPipe.Read(buf)
			for _, ev := range w.feed(buf[:n]) {
				events <- ev
			}
			if err != nil {
				return
			}
		}
	}()

	fail := func(reason string) error {
		return &connector.SudoPasswordError{Address: s.address, User: s.user, Reason: reason}
	}
	var runErr error
	started, prompts := false, 0
loop:
	for {
		select {
		case <-ctx.Done():
			_ = ch.Close()
			for ev := range events {
				_ = ev // drained until the reader stops
			}
			return connector.Result{}, context.Cause(ctx)
		case ev, ok := <-events:
			if !ok {
				break loop
			}
			if ev == eventPrompt {
				prompts++
			}
			switch {
			case ev == eventPrompt && prompts == 1:
				pw, err := sp.get(ctx)
				if err != nil {
					runErr = fail("get the sudo password: " + err.Error())
					_ = stdin.Close()
					continue
				}
				line := append(bytes.Clone(pw), '\n')
				_, werr := stdin.Write(line)
				clear(line)
				if werr != nil {
					runErr = fmt.Errorf("run on %s: %w", s.address, werr)
				}
			case ev == eventPrompt:
				// Asked again: the password was refused. Closing standard
				// input ends sudo without a second attempt.
				_ = stdin.Close()
				runErr = fail("sudo refused the sudo password")
				sp.mu.Lock()
				sp.refused = runErr
				sp.mu.Unlock()
			case ev == eventMarker:
				started = true
				sp.mu.Lock()
				sp.used = sp.used || prompts > 0
				sp.mu.Unlock()
				head := []byte("printf '%s\\n' " + sp.rootMarker() + " >&2\n")
				_, werr := stdin.Write(append(head, script...))
				if cerr := stdin.Close(); werr == nil {
					werr = cerr
				}
				if werr != nil && !errors.Is(werr, io.EOF) {
					runErr = fmt.Errorf("run on %s: %w", s.address, werr)
				}
			}
		}
	}
	waitErr := ch.Wait()
	if runErr != nil {
		return connector.Result{}, runErr
	}
	var res connector.Result
	var exitErr *gossh.ExitError
	switch {
	case errors.As(waitErr, &exitErr):
		res.ExitStatus, res.ExitSignal = exitErr.ExitStatus(), exitErr.Signal()
	case waitErr != nil:
		return connector.Result{}, fmt.Errorf("run on %s: %w", s.address, waitErr)
	}
	if !started {
		reason := fmt.Sprintf("sudo ended before running the script (exit status %d)", res.ExitStatus)
		if c := w.chatter(); c != "" {
			reason += ": " + c
		}
		return connector.Result{}, fail(reason)
	}
	res.Stderr, res.StderrTruncated = tail.result()
	line := []byte(sp.rootMarker() + "\n")
	if !bytes.HasPrefix(res.Stderr, line) {
		// sudo -n did not take the authentication sudo -v recorded: a
		// sudoers setting that keeps none (timestamp_timeout=0).
		reason := "sudo took the password but sudo -n then refused to run the script (does the sudoers configuration keep no authentication, timestamp_timeout=0?)"
		if c := connector.EscapeDiagnostic(res.Stderr); c != "" {
			reason += ": " + c
		}
		return connector.Result{}, fail(reason)
	}
	res.Stderr = res.Stderr[len(line):]
	res.Privilege = connector.PrivilegeRoot
	return res, nil
}
