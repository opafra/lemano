// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// stepCronName is the identity of an entry as the Cron step prints it: a
// scope and the SHA-256 of the schedule, the user and the command, joined
// by tabs. The engine keeps a keyed hash of the SHA-256 in its place.
func stepCronName(scope, schedule, user, command string) string {
	sum := sha256.Sum256([]byte(schedule + "\t" + user + "\t" + command))
	return scope + "/" + hex.EncodeToString(sum[:])
}

// keyedCronName matches the last part of an entry's name as the engine
// keeps it.
var keyedCronName = regexp.MustCompile(`^[0-9a-f]{12}$`)

// hasSystemCrontab reports whether the host has /etc/crontab, which the
// cron package writes. The container hosts have cron; the virtual machine's
// cloud image does not ship it. The test holds a lease on the host.
func hasSystemCrontab(t *testing.T, h labHost) bool {
	t.Helper()
	if h.name != vmHostName {
		return true
	}
	return strings.TrimSpace(newRemote(t, h).must(t, "if [ -e /etc/crontab ]; then echo yes; fi", false)) == "yes"
}

// TestCronRead reads the Cron kind on every lab host: the entries of the
// system crontabs and the periodic scripts, and on the host without sudo
// one privilege gap for the users' spool.
func TestCronRead(t *testing.T) {
	t.Parallel()
	forEachHost(t, func(t *testing.T, h labHost) {
		res := runReadStep(t, h, "Cron", h.hasSudo())
		if h.hasSudo() {
			if len(res.errors) != 0 {
				t.Errorf("errors = %+v, want none as root", res.errors)
			}
		} else if d := res.denied(); len(d) != 1 || d[0].scope != "/var/spool/cron/crontabs" || len(res.errors) != 1 {
			t.Errorf("errors = %+v, want one permission gap for /var/spool/cron/crontabs", res.errors)
		}

		want := "/etc/cron.daily/dpkg"
		if h.name == "rocky-9" {
			want = "/etc/cron.hourly/0anacron"
		}
		st, ok := res.objects[want]
		if !ok {
			t.Fatalf("no Cron %s among %v", want, res.ids())
		}
		if st["source"] != "periodic" || st["command"] != want || st["user"] != "root" {
			t.Errorf("Cron %s = %v, want a periodic script run by root", want, st)
		}
		if h.name == "rocky-9" {
			id := stepCronName("/etc/cron.d/0hourly", "01 * * * *", "root", "run-parts /etc/cron.hourly")
			st := res.objects[id]
			if env, _ := st["env"].(map[string]any); st["source"] != "cron.d" || env["MAILTO"] != "root" {
				t.Errorf("Cron %s = %v, want the 0hourly entry with MAILTO=root", id, st)
			}
		} else if hasSystemCrontab(t, h) {
			// The stock line has tabs between its fields; the schedule is
			// recorded with single spaces.
			id := stepCronName("/etc/crontab", "17 * * * *", "root", "cd / && run-parts --report /etc/cron.hourly")
			if st := res.objects[id]; st["source"] != "crontab" || st["schedule"] != "17 * * * *" {
				t.Errorf("Cron %s = %v, want the hourly line of /etc/crontab", id, st)
			}
		}
	})
}

// TestCronNoSudoHost covers the Cron kind: on the host declared
// privilege: user, the spool the login cannot list is a skipped gap,
// the crontabs it can read are objects, and the pass is complete.
func TestCronNoSudoHost(t *testing.T) {
	t.Parallel()
	h := noSudoHost(t)
	lease(t, h.name)
	res := firstPass(t, h).first
	var gap *passError
	for i, pe := range res.Errors {
		if pe.Kind == "Cron" {
			gap = &res.Errors[i]
		}
	}
	if gap == nil || !gap.Expected || gap.Message != "permission denied" || gap.Scope != "/var/spool/cron/crontabs" {
		t.Errorf("errors = %+v, want the Cron spool as an expected permission gap", res.Errors)
	}
	if res.Coverage == nil || !slices.Contains(res.Coverage.KindsRead, "Cron") || res.Coverage.Objects["Cron"] == 0 || slices.Contains(res.Coverage.KindsFailed, "Cron") {
		t.Errorf("coverage = %+v, want Cron read from what the login can see", res.Coverage)
	}
}

// TestCronHandChange covers the Cron kind: an entry added to
// /etc/cron.d is one added object, an edited command is the old object
// removed and the new one added (the name follows the command),
// and an entry in a user's crontab is one added object. The test
// changes a host, so it runs hosts one after the other, and it puts
// the host back.
func TestCronHandChange(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	for _, h := range rootHosts(t) {
		t.Run(h.name, func(t *testing.T) {
			t.Parallel()
			leaseExclusive(t, h.name)
			r := newRemote(t, h)
			const file = "/etc/cron.d/lemano-e2e"
			r.restore(t, "rm -f "+file+"\ncrontab -u root -r 2>/dev/null || true")

			e := firstPass(t, h).env(t)

			entry := func(command string) string {
				return "17 3 * * * root " + command
			}
			// The step names an entry by the SHA-256 of what it runs; the
			// engine keeps a keyed hash of it, which only the store's key
			// gives, so a pass's names are read from its result.
			expect := func(res discoverResult, gen int64, scopes, removed []string) []string {
				t.Helper()
				if res.Generation == nil || *res.Generation != gen || res.Objects == nil {
					t.Fatalf("pass = %+v, want generation %d", res, gen)
				}
				added := ofKind(res.Objects.Added, "Cron")
				if len(added) != len(scopes) || !slices.Equal(ofKind(res.Objects.Removed, "Cron"), removed) || len(ofKind(res.Objects.Changed, "Cron")) != 0 {
					t.Fatalf("generation %d: objects = %+v, want %d Cron added (%v), removed %v", gen, res.Objects, len(scopes), scopes, removed)
				}
				for i, scope := range scopes {
					if !keyedCronName.MatchString(strings.TrimPrefix(added[i], "Cron/"+scope+"/")) {
						t.Errorf("generation %d: Cron added %s, want %s/ and 12 hexadecimal digits", gen, added[i], scope)
					}
				}
				return added
			}

			r.must(t, "printf '%s\\n' '"+entry("/usr/local/bin/lemano-e2e one")+"' > "+file+"\nchmod 644 "+file, true)
			one := expect(e.discover(0, h.name), 1, []string{file}, nil)
			step := stepCronName(file, "17 3 * * *", "root", "/usr/local/bin/lemano-e2e one")
			st := runReadStep(t, h, "Cron", true).objects[step]
			if st["source"] != "cron.d" || st["user"] != "root" || st["schedule"] != "17 3 * * *" || st["command"] != "/usr/local/bin/lemano-e2e one" || st["file"] != file {
				t.Errorf("Cron %s = %v", step, st)
			}

			r.must(t, "printf '%s\\n' '"+entry("/usr/local/bin/lemano-e2e two")+"' > "+file, true)
			two := expect(e.discover(0, h.name), 2, []string{file}, one)

			// A server without cron installed has no crontab command and
			// no user crontabs.
			if strings.TrimSpace(r.must(t, "command -v crontab || true", true)) == "" {
				t.Logf("%s has no crontab command: user crontabs are not tested", h.name)
				e.expect(0, "verify", h.name)
				return
			}

			r.must(t, "crontab -u root - <<'EOF'\n5 4 * * 1 /usr/local/bin/lemano-e2e-user\nEOF", true)
			user := expect(e.discover(0, h.name), 3, []string{"root"}, nil)
			userStep := stepCronName("root", "5 4 * * 1", "root", "/usr/local/bin/lemano-e2e-user")
			if st := runReadStep(t, h, "Cron", true).objects[userStep]; st["source"] != "usercrontab" || st["user"] != "root" {
				t.Errorf("Cron %s = %v, want a user crontab entry of root", userStep, st)
			}

			d := e.diff(h.name, "0", "3")
			want := append(append([]string{}, two...), user...)
			got := ofKind(d.Objects.Added, "Cron")
			slices.Sort(want)
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("diff 0 3: Cron added = %v, want %v", got, want)
			}
			if again := e.discover(0, h.name); again.Result != "unchanged" {
				t.Errorf("a pass with nothing changed: result = %q, objects = %+v", again.Result, again.Objects)
			}
			e.expect(0, "verify", h.name)
		})
	}
}
