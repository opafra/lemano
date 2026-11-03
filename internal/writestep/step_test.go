// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package writestep

import (
	"bytes"
	"encoding/base64"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestWriteReplacesAndCreates(t *testing.T) {
	eachShell(t, func(t *testing.T, shell string) {
		h := newHost(t)
		owner, group := h.owner()
		old := h.path("etc", "app.conf")
		oldSum := h.write(old, []byte("old\n"), 0o600)
		fresh := h.path("etc", "fresh.conf")
		binary := make([]byte, 256)
		for i := range binary {
			binary[i] = byte(i)
		}
		odd := h.path("etc", "with space", "it's here.conf")
		h.write(h.path("etc", "with space", "x"), nil, 0o644)

		res := h.apply(shell, h.request(
			Write{Path: old, Content: []byte("new\n"), Mode: "0644", Owner: owner, Group: group, Expect: oldSum},
			Write{Path: fresh, Content: binary, Mode: "0640", Owner: owner, Group: group, Expect: Absent},
			Write{Path: odd, Content: nil, Mode: "0600", Owner: owner, Group: group, Expect: Absent},
		))
		for _, a := range res.Answers {
			if a.Status != Applied || a.Reason != "" {
				t.Errorf("%s: %+v", a.Subject, a)
			}
		}
		if got := h.read(old); got != "new\n" || h.mode(old) != "644" {
			t.Errorf("replaced file: %q mode %s", got, h.mode(old))
		}
		if a, _ := res.For(OpWrite, old); a.SHA256 != sum([]byte("new\n")) {
			t.Errorf("reported SHA-256 %s", a.SHA256)
		}
		if got := h.read(fresh); got != string(binary) || h.mode(fresh) != "640" {
			t.Errorf("created file: mode %s, content equal %v", h.mode(fresh), got == string(binary))
		}
		if a, _ := res.For(OpWrite, fresh); a.SHA256 != sum(binary) {
			t.Errorf("reported SHA-256 of the binary file %s", a.SHA256)
		}
		if got := h.read(odd); got != "" || h.mode(odd) != "600" {
			t.Errorf("empty file with an odd name: %q mode %s", got, h.mode(odd))
		}
		if l := h.leftovers(); len(l) != 0 {
			t.Errorf("temporary files left: %v", l)
		}
	})
}

// A content whose bytes on the host are not the ones sent (damaged on the
// way, or decoded wrongly) is refused before the rename: the W record
// carries the SHA-256 of the intended content.
func TestWriteRefusesContentThatIsNotTheIntendedOne(t *testing.T) {
	eachShell(t, func(t *testing.T, shell string) {
		h := newHost(t)
		owner, group := h.owner()
		p := h.path("etc", "app.conf")
		s := h.write(p, []byte("old\n"), 0o644)
		line := strings.Join([]string{"W", b64(p), "0644", owner, group, s, "-", sum([]byte("what was meant\n")),
			base64.StdEncoding.EncodeToString([]byte("what arrived\n"))}, "\t")
		script, err := h.request(Write{Path: p}).scriptFor([]string{line})
		if err != nil {
			t.Fatal(err)
		}
		res, _, _ := h.run(shell, script)
		if len(res.Answers) != 1 || res.Answers[0].Status != Failed || !strings.Contains(res.Answers[0].Reason, "does not match the content sent") {
			t.Fatalf("answers %+v", res.Answers)
		}
		if got := h.read(p); got != "old\n" {
			t.Errorf("the file was replaced: %q", got)
		}
		if l := h.leftovers(); len(l) != 0 {
			t.Errorf("temporary files left: %v", l)
		}
	})
	if r, err := (Write{Path: "/etc/x", Content: []byte("a\n"), Mode: "0644", Owner: "root", Group: "root", Expect: Absent}).record(); err != nil ||
		strings.Split(r, "\t")[7] != sum([]byte("a\n")) {
		t.Errorf("record %q, %v: want the SHA-256 of the content in field 8", r, err)
	}
}

func TestWriteStaleIsRefused(t *testing.T) {
	eachShell(t, func(t *testing.T, shell string) {
		h := newHost(t)
		owner, group := h.owner()
		a := h.path("etc", "a.conf")
		b := h.path("etc", "b.conf")
		c := h.path("etc", "c.conf")
		aSum := h.write(a, []byte("a\n"), 0o644)
		bSum := h.write(b, []byte("b\n"), 0o644)
		h.write(c, []byte("someone made me\n"), 0o644)
		// a changed after the preview; c appeared after it.
		h.write(a, []byte("a, edited on the host\n"), 0o644)

		res := h.apply(shell, h.request(
			Write{Path: a, Content: []byte("a, reverted\n"), Mode: "0644", Owner: owner, Group: group, Expect: aSum},
			Write{Path: b, Content: []byte("b, reverted\n"), Mode: "0644", Owner: owner, Group: group, Expect: bSum},
			Write{Path: c, Content: []byte("c\n"), Mode: "0644", Owner: owner, Group: group, Expect: Absent},
			Delete{Path: a, Expect: aSum},
		))
		want := []struct {
			status Status
			reason string
		}{
			{Skipped, "changed since the preview"},
			{Applied, ""},
			{Skipped, "changed since the preview"},
			{Skipped, "changed since the preview"},
		}
		for i, w := range want {
			if g := res.Answers[i]; g.Status != w.status || g.Reason != w.reason {
				t.Errorf("answer %d: %+v, want %s %q", i, g, w.status, w.reason)
			}
		}
		if got := h.read(a); got != "a, edited on the host\n" {
			t.Errorf("a stale file was overwritten or removed: %q", got)
		}
		if h.read(b) != "b, reverted\n" {
			t.Error("the fresh file was not written: one stale file must not stop the others")
		}
		if h.read(c) != "someone made me\n" {
			t.Error("a file that appeared after the preview was overwritten")
		}
	})
}

// The check that counts is the one right before the rename: a change made
// while the new file is validated is caught by it.
func TestStalenessIsCheckedRightBeforeTheRename(t *testing.T) {
	h := newHost(t)
	owner, group := h.owner()
	live := h.path("etc", "ssh", "sshd_config")
	liveSum := h.write(live, []byte("Port 22\n"), 0o644)
	created := h.path("etc", "ssh", "created.conf")
	// The validator stands for someone editing the files at that moment.
	h.fake("sshd", `printf 'edited meanwhile\n' >"$LIVE"; printf 'appeared meanwhile\n' >"$CREATED"`)
	h.env = append(h.env, "LIVE="+live, "CREATED="+created)

	res := h.apply("sh", h.request(
		Write{Path: live, Content: []byte("Port 2222\n"), Mode: "0644", Owner: owner, Group: group, Expect: liveSum, Validator: ValidatorSSHD},
		Write{Path: created, Content: []byte("mine\n"), Mode: "0644", Owner: owner, Group: group, Expect: Absent, Validator: ValidatorSSHD},
	))
	for i := range res.Answers {
		if a := res.Answers[i]; a.Status != Skipped || a.Reason != "changed since the preview" {
			t.Errorf("answer %d: %+v", i, a)
		}
	}
	if h.read(live) != "edited meanwhile\n" || h.read(created) != "appeared meanwhile\n" {
		t.Errorf("a file changed meanwhile was overwritten: %q, %q", h.read(live), h.read(created))
	}
	if l := h.leftovers(); len(l) != 0 {
		t.Errorf("temporary files left: %v", l)
	}
}

func TestWriteRefusesLinksAndFolders(t *testing.T) {
	h := newHost(t)
	owner, group := h.owner()
	target := h.path("etc", "real.conf")
	realSum := h.write(target, []byte("real\n"), 0o644)
	link := h.path("etc", "link.conf")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	dir := h.path("etc", "dir.d")
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // a test folder
		t.Fatal(err)
	}
	res := h.apply("sh", h.request(
		Write{Path: link, Content: []byte("x\n"), Mode: "0644", Owner: owner, Group: group, Expect: realSum},
		Write{Path: link, Content: []byte("x\n"), Mode: "0644", Owner: owner, Group: group, Expect: Absent},
		Write{Path: dir, Content: []byte("x\n"), Mode: "0644", Owner: owner, Group: group, Expect: realSum},
		Delete{Path: link, Expect: realSum},
		Write{Path: h.path("missing", "x.conf"), Content: []byte("x\n"), Mode: "0644", Owner: owner, Group: group, Expect: Absent},
	))
	want := []struct {
		status Status
		reason string
	}{
		{Skipped, "not a regular file"},
		{Skipped, "changed since the preview"},
		{Skipped, "not a regular file"},
		{Skipped, "not a regular file"},
		{Failed, "the folder does not exist"},
	}
	for i, w := range want {
		if g := res.Answers[i]; g.Status != w.status || g.Reason != w.reason {
			t.Errorf("answer %d: %+v, want %s %q", i, g, w.status, w.reason)
		}
	}
	if h.read(target) != "real\n" {
		t.Error("the file behind the link was written")
	}
}

func TestDelete(t *testing.T) {
	eachShell(t, func(t *testing.T, shell string) {
		h := newHost(t)
		p := h.path("etc", "gone.conf")
		s := h.write(p, []byte("x\n"), 0o644)
		res := h.apply(shell, h.request(Delete{Path: p, Expect: s}, Delete{Path: p, Expect: s}))
		if res.Answers[0].Status != Applied {
			t.Errorf("first delete: %+v", res.Answers[0])
		}
		if a := res.Answers[1]; a.Status != Skipped || a.Reason != "already absent" {
			t.Errorf("second delete: %+v", a)
		}
		if _, err := os.Lstat(p); err == nil {
			t.Error("the file is still there")
		}
	})
}

// The temporary file is made with a mode no wider than the final one, so
// it is never readable by someone who could not read the file.
func TestTemporaryFileIsNeverWiderThanTheFinalMode(t *testing.T) {
	h := newHost(t)
	owner, group := h.owner()
	// chown runs after the file is made and before the mode is set.
	h.fake("chown", `stat -c '%a' "$3" >>"$CALLS"; exec `+realTool(t, "chown")+` "$@"`)
	for _, c := range []struct{ mode, atCreation string }{
		{"0600", "600"}, {"0640", "640"}, {"0644", "644"}, {"0400", "400"}, {"0000", "0"}, {"4755", "644"},
	} {
		if c.mode == "0000" && !isRoot() {
			continue // only root can read a file nobody may read
		}
		_ = os.Remove(h.log)
		p := h.path("etc", "m"+c.mode)
		res := h.apply("sh", h.request(Write{Path: p, Content: []byte("secret\n"), Mode: c.mode, Owner: owner, Group: group, Expect: Absent}))
		if a := res.Answers[0]; a.Status != Applied {
			t.Fatalf("mode %s: %+v", c.mode, a)
		}
		if got := strings.TrimSpace(h.calls()); got != c.atCreation {
			t.Errorf("mode %s: the temporary file was made with mode %q, want %q", c.mode, got, c.atCreation)
		}
	}
}

func realTool(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s is not installed", name)
	}
	return p
}

func TestValidator(t *testing.T) {
	h := newHost(t)
	owner, group := h.owner()
	live := h.path("etc", "ssh", "sshd_config")
	liveSum := h.write(live, []byte("Port 22\n"), 0o600)
	// The fake validator records the file it was given and its content, and
	// answers as FAKE_RC says.
	h.fake("sshd", `case "$1 $2" in "-t -f") ;; *) exit 99 ;; esac
printf 'validated %s %s\n' "$3" "$(cat "$3")" >>"$CALLS"
exit "${FAKE_RC:-0}"`)
	h.env = append(h.env, "FAKE_RC=1")

	res := h.apply("sh", h.request(Write{Path: live, Content: []byte("Port 2222\n"), Mode: "0600", Owner: owner, Group: group, Expect: liveSum, Validator: ValidatorSSHD}))
	if a := res.Answers[0]; a.Status != Failed || !strings.Contains(a.Reason, "sshd validator refused the file (exit status 1)") {
		t.Errorf("answer: %+v", a)
	}
	if h.read(live) != "Port 22\n" {
		t.Error("a refused file replaced the live one")
	}
	if l := h.leftovers(); len(l) != 0 {
		t.Errorf("temporary files left: %v", l)
	}
	if c := h.calls(); !strings.Contains(c, "validated "+h.path("etc", "ssh")+"/.lemano-") || !strings.Contains(c, "Port 2222") {
		t.Errorf("the validator did not see the new content in the folder of the target: %q", c)
	}
	// The tool's own words are never relayed: they quote the configuration.
	h.fake("sshd", `echo "line 1: Port 2222 is wrong" >&2; echo "Port 2222"; exit 1`)
	res = h.apply("sh", h.request(Write{Path: live, Content: []byte("Port 2222\n"), Mode: "0600", Owner: owner, Group: group, Expect: liveSum, Validator: ValidatorSSHD}))
	if strings.Contains(res.Answers[0].Reason, "2222") {
		t.Errorf("the validator's output reached the answer: %q", res.Answers[0].Reason)
	}

	// A passing validator lets the file in.
	h.fake("sshd", `exit 0`)
	res = h.apply("sh", h.request(Write{Path: live, Content: []byte("Port 2222\n"), Mode: "0600", Owner: owner, Group: group, Expect: liveSum, Validator: ValidatorSSHD}))
	if res.Answers[0].Status != Applied || h.read(live) != "Port 2222\n" {
		t.Errorf("answer %+v, content %q", res.Answers[0], h.read(live))
	}

	// No validator tool on the host: the file is refused, not written
	// unchecked.
	h2 := newHost(t)
	other := h2.path("etc", "sudoers.d", "x")
	h2.write(other, []byte("a\n"), 0o440)
	if _, err := exec.LookPath("visudo"); err == nil {
		t.Skip("visudo is installed on this machine")
	}
	res = h2.apply("sh", h2.request(Write{Path: other, Content: []byte("b\n"), Mode: "0440", Owner: owner, Group: group, Expect: sum([]byte("a\n")), Validator: ValidatorSudoers}))
	if a := res.Answers[0]; a.Status != Failed || !strings.Contains(a.Reason, "not installed") {
		t.Errorf("answer: %+v", a)
	}
	if h2.read(other) != "a\n" {
		t.Error("a file was written without its validator")
	}
}

func TestSELinuxLabel(t *testing.T) {
	h := newHost(t)
	owner, group := h.owner()
	h.fake("restorecon", `printf 'restorecon %s\n' "$*" >>"$CALLS"; exit "${RESTORECON_RC:-0}"`)
	h.fake("selinuxenabled", `exit "${SELINUX_RC:-0}"`)
	p := h.path("etc", "labelled.conf")

	h.env = append(h.env, "SELINUX_RC=1")
	h.apply("sh", h.request(Write{Path: p, Content: []byte("x\n"), Mode: "0644", Owner: owner, Group: group, Expect: Absent}))
	if strings.Contains(h.calls(), "restorecon") {
		t.Error("restorecon ran on a host without SELinux")
	}

	h.env = append(h.env, "SELINUX_RC=0")
	res := h.apply("sh", h.request(Write{Path: p, Content: []byte("y\n"), Mode: "0644", Owner: owner, Group: group, Expect: sum([]byte("x\n"))}))
	if a := res.Answers[0]; a.Status != Applied || a.Reason != "" {
		t.Errorf("answer: %+v", a)
	}
	if got := strings.TrimSpace(h.calls()); got != "restorecon -- "+p {
		t.Errorf("calls: %q", got)
	}

	h.env = append(h.env, "RESTORECON_RC=1")
	res = h.apply("sh", h.request(Write{Path: p, Content: []byte("z\n"), Mode: "0644", Owner: owner, Group: group, Expect: sum([]byte("y\n"))}))
	if a := res.Answers[0]; a.Status != Applied || a.Reason != "the SELinux label could not be restored" {
		t.Errorf("answer: %+v", a)
	}
}

func TestSysctlAndReload(t *testing.T) {
	if !isRoot() {
		t.Skip("sysctl needs root")
	}
	h := newHost(t)
	owner, group := h.owner()
	h.fake("sysctl", `printf 'sysctl %s\n' "$*" >>"$CALLS"; exit "${SYSCTL_RC:-0}"`)
	h.fake("systemctl", `printf 'systemctl %s\n' "$*" >>"$CALLS"; exit "${SYSTEMCTL_RC:-0}"`)
	h.fake("sshd", `printf 'sshd %s\n' "$*" >>"$CALLS"; exit "${SSHD_RC:-0}"`)
	p := h.path("etc", "x.conf")
	pSum := h.write(p, []byte("a\n"), 0o644)

	// Reloads come after everything else, and only once something changed.
	res := h.apply("sh", h.request(
		Reload{Unit: "ssh.service"},
		Sysctl{Key: "net.ipv4.ip_forward", Value: "1"},
		Sysctl{Key: "net.ipv4.tcp_rmem", Value: "4096 131072 6291456"},
		Write{Path: p, Content: []byte("b\n"), Mode: "0644", Owner: owner, Group: group, Expect: pSum},
		Reload{Unit: "nginx.service"},
	))
	for _, a := range res.Answers {
		if a.Status != Applied {
			t.Errorf("%+v", a)
		}
	}
	wantCalls := "sysctl -w net.ipv4.ip_forward=1\nsysctl -w net.ipv4.tcp_rmem=4096 131072 6291456\nsshd -t\nsystemctl daemon-reload\nsystemctl is-active --quiet ssh.socket\nsystemctl stop -- ssh.service\nsystemctl restart -- ssh.socket\nsystemctl reload -- nginx.service\n"
	if h.calls() != wantCalls {
		t.Errorf("calls:\n%s\nwant:\n%s", h.calls(), wantCalls)
	}

	// sshd is reloaded only if sshd -t passes on the final configuration.
	_ = os.Remove(h.log)
	h.env = append(h.env, "SSHD_RC=255")
	res = h.apply("sh", h.request(
		Write{Path: p, Content: []byte("c\n"), Mode: "0644", Owner: owner, Group: group, Expect: sum([]byte("b\n"))},
		Reload{Unit: "sshd.service"},
		Reload{Unit: "cron.service"},
	))
	if a := res.Answers[1]; a.Status != Failed || !strings.Contains(a.Reason, "sshd -t does not pass") {
		t.Errorf("sshd reload: %+v", a)
	}
	if strings.Contains(h.calls(), "reload -- sshd") {
		t.Error("sshd was reloaded although sshd -t failed")
	}
	if a := res.Answers[2]; a.Status != Applied {
		t.Errorf("other units are not held back by sshd: %+v", a)
	}

	// Nothing changed: nothing is reloaded.
	_ = os.Remove(h.log)
	res = h.apply("sh", h.request(
		Write{Path: p, Content: []byte("d\n"), Mode: "0644", Owner: owner, Group: group, Expect: sum([]byte("nothing like it"))},
		Reload{Unit: "cron.service"},
	))
	if a := res.Answers[1]; a.Status != Skipped {
		t.Errorf("reload without a change: %+v", a)
	}
	if h.calls() != "" {
		t.Errorf("calls: %q", h.calls())
	}

	// Failures are reported with the exit status only.
	h.env = append(h.env, "SYSCTL_RC=1", "SYSTEMCTL_RC=5")
	res = h.apply("sh", h.request(Sysctl{Key: "vm.nope", Value: "1"}, Reload{Unit: "a.service"}))
	if a := res.Answers[0]; a.Status != Failed || a.Reason != "sysctl -w refused the value (exit status 1)" {
		t.Errorf("sysctl: %+v", a)
	}
	if a := res.Answers[1]; a.Status != Skipped {
		t.Errorf("reload after a failed sysctl and nothing else: %+v", a)
	}
}

func TestMalformedRequestsChangeNothing(t *testing.T) {
	owner, group := newHost(t).owner()
	for name, line := range map[string]string{
		"unknown request":   "X\tfoo",
		"bad path":          "D\tZm9v\t" + strings.Repeat("a", 64), // "foo": not absolute
		"bad mode":          "W\tL2V0Yy94\t0999\t" + owner + "\t" + group + "\tabsent\t-\t-",
		"bad sha":           "D\tL2V0Yy94\tnothex",
		"bad validator":     "W\tL2V0Yy94\t0644\troot\troot\tabsent\trm\t-",
		"owner with a dash": "W\tL2V0Yy94\t0644\t-rf\troot\tabsent\t-\t-",
		"bad reload":        "R\tcron",
		"bad content":       "W\tL2V0Yy94\t0644\troot\troot\tabsent\t-\t$(id)",
		"extra field":       "R\tcron.service\tmore",
	} {
		t.Run(name, func(t *testing.T) {
			h := newHost(t)
			p := h.path("etc", "keep.conf")
			s := h.write(p, []byte("keep\n"), 0o644)
			script, err := h.request(Reload{Unit: "x.service"}).scriptFor([]string{
				"D\t" + b64(p) + "\t" + s, // would delete a file if the lot were run
				line,
			})
			if err != nil {
				t.Fatal(err)
			}
			res, _, _ := h.run("sh", script)
			if len(res.Answers) != 0 || len(res.Notes) != 1 {
				t.Errorf("answers %+v, notes %v; want a refusal", res.Answers, res.Notes)
			}
			if h.read(p) != "keep\n" {
				t.Error("a request ran although another was malformed")
			}
		})
	}
}

func TestRequestValidation(t *testing.T) {
	good := Write{Path: "/etc/x", Mode: "0644", Owner: "root", Group: "root", Expect: Absent}
	if _, err := Script(Request{Changes: []Change{good}}); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]Change{
		"relative path":      Write{Path: "etc/x", Mode: "0644", Owner: "root", Group: "root", Expect: Absent},
		"dotdot":             Write{Path: "/etc/../x", Mode: "0644", Owner: "root", Group: "root", Expect: Absent},
		"newline in path":    Write{Path: "/etc/x\ny", Mode: "0644", Owner: "root", Group: "root", Expect: Absent},
		"short mode":         Write{Path: "/etc/x", Mode: "644", Owner: "root", Group: "root", Expect: Absent},
		"quote in owner":     Write{Path: "/etc/x", Mode: "0644", Owner: "ro'ot", Group: "root", Expect: Absent},
		"empty expect":       Write{Path: "/etc/x", Mode: "0644", Owner: "root", Group: "root"},
		"unknown validator":  Write{Path: "/etc/x", Mode: "0644", Owner: "root", Group: "root", Expect: Absent, Validator: "nginx"},
		"delete without sum": Delete{Path: "/etc/x", Expect: Absent},
		"empty sysctl value": Sysctl{Key: "a.b", Value: ""},
		"sysctl newline":     Sysctl{Key: "a.b", Value: "1\n2"},
		"sysctl bad key":     Sysctl{Key: "a b", Value: "1"},
		"reload not service": Reload{Unit: "ssh.socket"},
		"reload with option": Reload{Unit: "--all.service"},
	} {
		if _, err := Script(Request{Changes: []Change{c}}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for name, tr := range map[string]Trial{
		"short id":     {ID: "abc", Window: time.Minute},
		"upper id":     {ID: "ABCDEFGH", Window: time.Minute},
		"zero window":  {ID: "abcdefgh", Window: 0},
		"long window":  {ID: "abcdefgh", Window: 2 * time.Hour},
		"fractional":   {ID: "abcdefgh", Window: 1500 * time.Millisecond},
		"id with dots": {ID: "../../abcd", Window: time.Minute},
	} {
		if _, err := Script(Request{Trial: &tr, Changes: []Change{good}}); err == nil {
			t.Errorf("trial %s: accepted", name)
		}
	}
	if _, err := Script(Request{}); err == nil {
		t.Error("an empty request was accepted")
	}
}

func TestContentNeverOnACommandLine(t *testing.T) {
	// Run the step with a fake tool that records the arguments of every
	// call; the secret must be in none of them.
	h := newHost(t)
	owner, group := h.owner()
	for _, tool := range []string{"base64", "sha256sum", "chown", "chmod", "ln", "mv", "sync", "rm"} {
		h.fake(tool, `printf '%s\n' "$*" >>"$CALLS"; exec `+realTool(t, tool)+` "$@"`)
	}
	secret := "hunter2-secret-content"
	p := h.path("etc", "secret.conf")
	h.apply("sh", h.request(Write{Path: p, Content: []byte(secret), Mode: "0600", Owner: owner, Group: group, Expect: Absent}))
	if h.read(p) != secret {
		t.Fatal("not written")
	}
	if strings.Contains(h.calls(), "hunter2") || strings.Contains(h.calls(), "aHVudGVyMi") {
		t.Errorf("content on a command line:\n%s", h.calls())
	}
}

func TestParseResult(t *testing.T) {
	good := "H\twrite\t1\t0.1.0\nA\tW\tL2V0Yy94\tapplied\t" + strings.Repeat("a", 64) + "\t-\nA\tR\tx.service\tskipped\t-\tbm90aGluZw==\nZ\t2\n"
	res, err := ParseResult(strings.NewReader(good))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Answers) != 2 || res.Answers[0].Subject != "/etc/x" || res.Answers[1].Reason != "nothing" {
		t.Errorf("%+v", res)
	}
	for name, in := range map[string]string{
		"cut off":        "H\twrite\t1\t0.1.0\nA\tW\tL2V0Yy94\tapplied\t-\t-\n",
		"count differs":  "H\twrite\t1\t0.1.0\nA\tW\tL2V0Yy94\tapplied\t-\t-\nZ\t2\n",
		"after footer":   "H\twrite\t1\t0.1.0\nZ\t0\nA\tW\tL2V0Yy94\tapplied\t-\t-\n",
		"no header":      "A\tW\tL2V0Yy94\tapplied\t-\t-\nZ\t1\n",
		"bad status":     "H\twrite\t1\t0.1.0\nA\tW\tL2V0Yy94\tdone\t-\t-\nZ\t1\n",
		"bad sha":        "H\twrite\t1\t0.1.0\nA\tW\tL2V0Yy94\tapplied\tabc\t-\nZ\t1\n",
		"unknown record": "H\twrite\t1\t0.1.0\nQ\tx\nZ\t0\n",
		"empty":          "",
	} {
		if _, err := ParseResult(strings.NewReader(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := ParseResult(bytes.NewReader(nil)); err == nil {
		t.Error("empty output accepted")
	}
}
