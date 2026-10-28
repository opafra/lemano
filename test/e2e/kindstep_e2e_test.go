// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"bytes"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/connector/ssh"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/kinds"
	"github.com/opafra/lemano/internal/wire"
)

// stepResult is what one kind's read step printed on a host: its objects
// by identity, typed and checked against the kind's schema, and its
// errors.
type stepResult struct {
	objects map[string]map[string]any
	errors  []stepError
}

type stepError struct{ scope, message string }

// runReadStep runs the read step of a built-in kind alone on a lab host,
// in the frame of a discovery pass, as root through sudo or as the login
// user, and returns what it printed. The test fails when the step or the
// stream is not whole, or an object does not match the kind's schema. It
// is how a kind's scenario sees the objects themselves, not only their
// identities in a diff.
func runReadStep(t *testing.T, h labHost, kind string, sudo bool) stepResult {
	t.Helper()
	needLease(t, h.name, false)
	set, err := kinds.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	k, ok := set.Get(kind)
	if !ok {
		t.Fatalf("no kind %s", kind)
	}
	script, err := discovery.InventoryScript(discovery.InventoryOptions{
		PassID: "pass-e2e", Helpers: set.Helpers(), Steps: []discovery.Step{{Kind: kind, Script: k.ReadScript}},
	})
	if err != nil {
		t.Fatal(err)
	}
	c, err := ssh.New(ssh.Config{KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"), AcceptNewHostKey: true})
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.Open(t.Context(), h.conn)
	if err != nil {
		t.Fatalf("open %s: %v", h.name, err)
	}
	defer func() { _ = s.Close() }()
	mode := connector.SudoNever
	if sudo {
		mode = connector.SudoRequired
	}
	var out bytes.Buffer
	res, err := s.Run(t.Context(), connector.Request{Script: script, Sudo: mode, Stdout: &out})
	if err != nil {
		t.Fatalf("run the %s step on %s: %v", kind, h.name, err)
	}
	if res.ExitStatus != 0 {
		t.Fatalf("the %s step on %s exited with status %d", kind, h.name, res.ExitStatus)
	}

	fields := map[string][]kinds.Field{}
	var result stepResult
	rd := wire.NewReader(&out, wire.Limits{})
	for {
		rec, err := rd.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("the %s step on %s: bad stream: %v", kind, h.name, err)
		}
		switch r := rec.(type) {
		case *wire.Object:
			if r.Kind == kind {
				fields[r.Identity] = append(fields[r.Identity], kinds.Field{Name: r.Field, Value: r.Value})
			}
		case *wire.ErrorRecord:
			if r.Kind == kind {
				result.errors = append(result.errors, stepError{r.Scope, r.Message})
			}
		}
	}
	result.objects = map[string]map[string]any{}
	for id, fs := range fields {
		status, err := k.DecodeStatus(fs)
		if err == nil {
			err = k.ValidateStatus(status)
		}
		if err != nil {
			t.Errorf("%s %s on %s: %v", kind, id, h.name, err)
			continue
		}
		result.objects[id] = status
	}
	return result
}

// denied returns the errors that report a privilege gap.
func (r stepResult) denied() []stepError {
	var out []stepError
	for _, e := range r.errors {
		if strings.Contains(e.message, "permission denied") {
			out = append(out, e)
		}
	}
	return out
}

// ids returns the identities of the objects, sorted.
func (r stepResult) ids() []string {
	out := make([]string, 0, len(r.objects))
	for id := range r.objects {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// ofKind returns the entries of a diff list that belong to a kind, as
// "Kind/identity" strings. A hand change to a host may move objects of
// other kinds too (a unit file is also a File), so a kind's scenario
// judges its own objects.
func ofKind(list []string, kind string) []string {
	var out []string
	for _, s := range list {
		if strings.HasPrefix(s, kind+"/") {
			out = append(out, s)
		}
	}
	return out
}

// rootHosts returns the lab hosts where lemano has sudo.
func rootHosts(t *testing.T) []labHost {
	t.Helper()
	var out []labHost
	for _, h := range labHosts(t) {
		if h.hasSudo() {
			out = append(out, h)
		}
	}
	if len(out) == 0 {
		t.Skip("no lab host with sudo")
	}
	return out
}
