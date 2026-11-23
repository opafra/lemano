// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

// A first pass whose time limit runs out after the facts keeps what it
// read in a partial generation, says what it read and which setting to
// raise, and the next pass, with time enough, fetches only the content
// the first one left.
func TestPassTimeLimitKeepsWhatWasRead(t *testing.T) {
	t.Parallel()
	lease(t, hostRevertDebian)
	l := newRevertLab(t)
	name := hostRevertDebian
	e := newEnv(t)
	cred := privateKeyCopy(t, "file:"+filepath.Join(l.state, "id_ed25519"))
	write := func(limit string) {
		extra := ""
		if limit != "" {
			extra = "    timeouts:\n      pass: " + limit + "\n"
		}
		file := fmt.Sprintf("apiVersion: lemano.dev/v1alpha1\nkind: Target\nmetadata:\n  name: %s\nspec:\n  connector:\n    type: ssh\n"+
			"    host: %q\n    port: 22\n    user: lemano\n    credential: %q\n    sshConfig: false\n%s",
			name, l.addr[name], cred, extra)
		if err := os.WriteFile(filepath.Join(e.targetsDir, name+".yaml"), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.initStore()

	// The shortest limit that lets the facts through and stops the rest:
	// it depends on the machine, so the test tries longer ones in turn.
	var cut v1alpha1.DiscoverResult
	for _, limit := range []string{"2s", "3s", "4s", "6s", "8s", "12s"} {
		write(limit)
		r := e.run("discover", name, "-f", e.targetsDir, "-o", "json", "--accept-new-host-key")
		if r.Code != 7 {
			t.Logf("limit %s: exit %d", limit, r.Code)
			continue
		}
		res := decode[v1alpha1.DiscoverResponse](t, r).Results[0]
		if res.TimeLimit != nil && res.Generation != nil {
			cut = res
			break
		}
	}
	if cut.TimeLimit == nil {
		t.Skip("no limit stopped the pass after the facts on this machine")
	}
	tl := cut.TimeLimit
	if tl.Setting != "spec.timeouts.pass" || len(tl.KindsNotRead) == 0 && tl.FilesNotRead == 0 {
		t.Errorf("time limit = %+v, want what was not read and the setting", tl)
	}
	reasoned := false
	for _, pe := range cut.Errors {
		reasoned = reasoned || pe.Reason == v1alpha1.ReasonPassTimeLimit
	}
	if !reasoned {
		t.Errorf("errors = %+v, want the reason passTimeLimit", cut.Errors)
	}
	text := e.run("discover", name, "-f", e.targetsDir)
	if text.Code == 7 && !strings.Contains(text.Stderr, "raise spec.timeouts.pass") {
		t.Errorf("the text output does not name the setting:\n%s", text.Stderr)
	}

	// With the default limit the pass completes, and fetches only what
	// was left, never what the cut pass kept.
	write("")
	full := decode[v1alpha1.DiscoverResponse](t, e.expect(0, "discover", name, "-f", e.targetsDir, "-o", "json")).Results[0]
	if full.TimeLimit != nil || full.Result == v1alpha1.PassPartial {
		t.Fatalf("pass with time enough = %+v", full)
	}
	if tl.FilesRead > 0 && full.Content != nil && full.Content.Files >= tl.FilesRead+tl.FilesNotRead {
		t.Errorf("the full pass fetched %d files, the cut one had kept %d of them", full.Content.Files, tl.FilesRead)
	}
}
