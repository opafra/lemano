// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"encoding/json"
	"strings"
	"testing"
)

// contentDiffOutput is the part of diff -o json this test reads.
type contentDiffOutput struct {
	Objects struct {
		Changed []string `json:"changed"`
		Content map[string]struct {
			Reason  string `json:"reason"`
			Unified string `json:"unified"`
		} `json:"content"`
	} `json:"objects"`
}

// TestContentDiff edits, on a lab host, a world-readable file, a file only
// root can read, and a crontab with a password in a command, and checks
// what lemano diff shows of their content: the lines that changed for the
// first, only that the content changed for the others, unless secrets are
// asked for; and in JSON nothing unless asked. The marker in the restricted
// files must reach the output of no command that is not asked for it, and
// the store holds no content in plain text. The test changes the host, so
// it runs on its own, and it puts the host back.
func TestContentDiff(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	h := pickHost(t, true, "debian-13")
	leaseExclusive(t, h.name)
	r := newRemote(t, h)
	marker := "hunter2-" + randomHex(t, 6)
	const (
		open       = "/etc/lemano-e2e-open.conf"
		restricted = "/etc/lemano-e2e-secret.conf"
		cron       = "/etc/cron.d/lemano-e2e-content"
	)
	r.restore(t, "rm -f "+open+" "+restricted+" "+cron)
	e := firstPass(t, h).env(t)

	write := func(setting string) {
		r.must(t, `umask 077
printf 'setting=`+setting+`\nkeep=1\n' > `+open+`
chmod 644 `+open+`
printf 'password=`+marker+`-`+setting+`\n' > `+restricted+`
chmod 600 `+restricted+`
printf '30 2 * * * root /usr/bin/true --password `+marker+`-`+setting+`\n' > `+cron+`
chmod 644 `+cron, true)
	}
	write("one")
	if res := e.discover(0, h.name); res.Generation == nil || *res.Generation != 1 {
		t.Fatalf("pass = %+v, want generation 1", res)
	}
	write("two")
	if res := e.discover(0, h.name); res.Generation == nil || *res.Generation != 2 {
		t.Fatalf("pass = %+v, want generation 2", res)
	}
	openID, restrictedID, cronID := "File/"+open, "File/"+restricted, "File/"+cron

	// By default the text shows the lines of the world-readable file and
	// says why it shows no other.
	text := e.expect(0, "diff", h.name, "1", "2").Stdout
	for _, want := range []string{
		"  ~ " + openID + "\n",
		"      ~ content changed\n",
		"        --- " + open + " (generation 1)\n        +++ " + open + " (generation 2)\n",
		"        -setting=one\n        +setting=two\n         keep=1\n",
		"  ~ " + restrictedID + "\n      ~ content changed (not shown: the file may hold secrets, it is not world-readable)\n",
		"  ~ " + cronID + "\n      ~ content changed (not shown: the file may hold secrets, it holds commands, keys or mount options that Lemano keeps sealed)\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("diff 1 2 lacks %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{marker, "hmac-sha256", "sha256Mac", "contentHash"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("diff 1 2 shows %q:\n%s", unwanted, text)
		}
	}
	// The same, one object at a time: the marker of a restricted file is
	// in no output of a command that did not ask for secrets.
	for _, args := range [][]string{{"diff", h.name, "1", "2", "--no-content"}, {"diff", h.name, "1", "2", "-o", "json"}, {"diff", h.name, "1", "2", "-o", "yaml"}} {
		if out := e.expect(0, args...); strings.Contains(out.Stdout+out.Stderr, marker) {
			t.Errorf("lemano %s shows the marker of a restricted file", strings.Join(args, " "))
		}
	}
	none := e.expect(0, "diff", h.name, "1", "2", "--no-content").Stdout
	if !strings.Contains(none, "  ~ "+openID+"\n      ~ content changed\n") || strings.Contains(none, "setting=two") || strings.Contains(none, "not shown") {
		t.Errorf("--no-content does not say only that the content changed:\n%s", none)
	}

	// JSON and YAML carry the same diffs by default, under the same rules,
	// and --no-content leaves them out.
	asked := decode[contentDiffOutput](t, e.expect(0, "diff", h.name, "1", "2", "-o", "json"))
	if got := asked.Objects.Content[openID]; got.Reason != "" || !strings.Contains(got.Unified, "-setting=one\n+setting=two\n") {
		t.Errorf("-o json: content of %s = %+v, want the lines that changed", open, got)
	}
	if got := asked.Objects.Content[restrictedID]; got.Reason != "restricted" || got.Unified != "" {
		t.Errorf("-o json: content of %s = %+v, want restricted", restricted, got)
	}
	if got := asked.Objects.Content[cronID]; got.Reason != "sensitive" || got.Unified != "" {
		t.Errorf("-o json: content of %s = %+v, want sensitive", cron, got)
	}
	if yaml := e.expect(0, "diff", h.name, "1", "2", "-o", "yaml").Stdout; !strings.Contains(yaml, "+setting=two") {
		t.Errorf("diff -o yaml lacks the content of %s:\n%s", open, yaml)
	}
	plain := decode[contentDiffOutput](t, e.expect(0, "diff", h.name, "1", "2", "-o", "json", "--no-content"))
	if len(plain.Objects.Content) != 0 {
		t.Errorf("diff -o json --no-content carries content: %+v", plain.Objects.Content)
	}

	// Secrets, when asked for, from the stored copies.
	all := e.expect(0, "diff", h.name, "1", "2", "--show-secrets").Stdout
	for _, want := range []string{
		"        -password=" + marker + "-one\n        +password=" + marker + "-two\n",
		"        -30 2 * * * root /usr/bin/true --password " + marker + "-one\n",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("diff --show-secrets lacks %q:\n%s", want, all)
		}
	}
	shown, err := json.Marshal(decode[contentDiffOutput](t, e.expect(0, "diff", h.name, "1", "2", "-o", "json", "--show-secrets")).Objects.Content[restrictedID])
	if err != nil || !strings.Contains(string(shown), marker) {
		t.Errorf("-o json --show-secrets: content of %s = %s (%v), want its lines", restricted, shown, err)
	}

	// The content is stored encrypted, whoever may read it.
	if store := readStore(t, e); strings.Contains(store, marker) || strings.Contains(store, "setting=two") {
		t.Errorf("the store holds file content in plain text")
	}
	e.expect(0, "verify", h.name)

	r.must(t, "rm -f "+open+" "+restricted+" "+cron, true)
	e.discover(0, h.name)
	e.settle(t, h)
}
