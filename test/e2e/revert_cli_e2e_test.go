// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/internal/connector"
)

// The tests of lemano revert itself: the built binary discovers a revert
// host, the test changes files behind its back with its own connection,
// and lemano revert puts them back. They are not parallel: they share the
// revert hosts with the write step's own tests, which look for trial
// folders and would see these tests' trials.

// cliRevertDir is the folder these tests write on a revert host.
const cliRevertDir = "/etc/lemano-revert-cli"

// revertCLI is a test's world for one revert host: the binary's env with
// the host's target file, and a root shell on the host.
type revertCLI struct {
	t    *testing.T
	e    *env
	h    *revertHost
	name string
}

// newRevertCLI writes the target file of the revert host name (extra adds
// lines to spec.connector), makes a store and pins the host's key with a
// first discover.
func newRevertCLI(t *testing.T, name, extra string, change func(*connector.Target)) *revertCLI {
	t.Helper()
	l := newRevertLab(t)
	h := l.host(t, name, change)
	e := newEnv(t)
	cred := privateKeyCopy(t, "file:"+filepath.Join(l.state, "id_ed25519"))
	file := fmt.Sprintf("apiVersion: lemano.dev/v1alpha1\nkind: Target\nmetadata:\n  name: %s\nspec:\n  connector:\n    type: ssh\n"+
		"    host: %q\n    port: 22\n    user: lemano\n    credential: %q\n    sshConfig: false\n%s",
		name, l.addr[name], cred, extra)
	if err := os.WriteFile(filepath.Join(e.targetsDir, name+".yaml"), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	e.initStore()
	r := &revertCLI{t: t, e: e, h: h, name: name}
	r.discover("--accept-new-host-key")
	return r
}

// discover runs a pass and returns the target's latest generation.
func (r *revertCLI) discover(extra ...string) int64 {
	r.t.Helper()
	res := r.e.discover(0, r.name, extra...)
	if res.Error != nil {
		r.t.Fatalf("discover %s: %+v", r.name, res.Error)
	}
	return r.latest()
}

// revertHistory is the part of history -o json these tests read.
type revertHistory struct {
	Generations []struct {
		Seq      int64  `json:"seq"`
		Trigger  string `json:"trigger"`
		Status   string `json:"status"`
		Summary  string `json:"summary"`
		Source   *int64 `json:"source"`
		Approval string `json:"approval"`
		Trial    *struct {
			Outcome string `json:"outcome"`
		} `json:"trial"`
	} `json:"generations"`
}

func (r *revertCLI) history() revertHistory {
	r.t.Helper()
	return decode[revertHistory](r.t, r.e.expect(0, "history", r.name, "-o", "json"))
}

func (r *revertCLI) latest() int64 {
	r.t.Helper()
	g := r.history().Generations
	if len(g) == 0 {
		r.t.Fatal("no generation")
	}
	return g[len(g)-1].Seq
}

// revert runs lemano revert and expects code.
func (r *revertCLI) revert(code int, to int64, args ...string) result {
	r.t.Helper()
	all := append([]string{"--log-level", "debug", "revert", r.name, "--to", strconv.FormatInt(to, 10), "-f", r.e.targetsDir}, args...)
	return r.e.expect(code, all...)
}

// noSecret fails the test if marker is in any output of the binary or in
// the store's files.
func (r *revertCLI) noSecret(marker string) {
	r.t.Helper()
	if strings.Contains(r.e.allOutput(), marker) {
		r.t.Errorf("the output of a command holds the content marker %q", marker)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		data, err := os.ReadFile(r.e.storePath() + suffix) //nolint:gosec // the store the test's own run wrote
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			r.t.Fatal(err)
		}
		if bytes.Contains(data, []byte(marker)) {
			r.t.Errorf("the store file %s holds the content marker in clear", filepath.Base(r.e.storePath()+suffix))
		}
	}
}

func TestRevertCLI(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	for _, name := range []string{hostRevertDebian, hostRevertRocky, hostRevertUbuntu} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			leaseExclusive(t, name)
			r := newRevertCLI(t, name, "", nil)
			revertFilesAndSysctl(t, r)
			revertExpectPlan(t, r)
			revertStaleFile(t, r)
			revertConfirmedTrial(t, r)
			unfinishedTrial(t, r)
		})
	}
}

// Files of every kind a revert handles, and a kernel parameter, live and
// at boot.
func revertFilesAndSysctl(t *testing.T, r *revertCLI) {
	h := r.h.with(t)
	marker := "s3cret-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	const key = "net.ipv4.conf.lo.accept_redirects"
	sysctlFile := "/etc/sysctl.d/90-lemano-revert-cli.conf"
	was := strings.TrimSpace(h.root("sysctl -n " + key))
	h.cleanup("rm -rf " + cliRevertDir + " " + sysctlFile + " && sysctl -w " + key + "=" + was + " >/dev/null")
	d := cliRevertDir
	h.root(fmt.Sprintf(`rm -rf %[1]s && mkdir -p %[1]s
printf 'open-one\n' >%[1]s/open.conf && chmod 0644 %[1]s/open.conf
printf 'secret=%[2]s-one\n' >%[1]s/secret.conf && chmod 0600 %[1]s/secret.conf
printf 'gone\n' >%[1]s/gone.conf && chmod 0640 %[1]s/gone.conf && chown root:daemon %[1]s/gone.conf
mkdir -p /etc/sysctl.d && printf '%[3]s = 0\n' >%[4]s && sysctl -w %[3]s=0 >/dev/null`, d, marker, key, sysctlFile))
	n := r.discover()
	h.root(fmt.Sprintf(`printf 'open-two\n' >%[1]s/open.conf
printf 'secret=%[2]s-two\n' >%[1]s/secret.conf && chmod 0640 %[1]s/secret.conf
rm %[1]s/gone.conf
printf 'added\n' >%[1]s/added.conf
printf '%[3]s = 1\n' >%[4]s && sysctl -w %[3]s=1 >/dev/null`, d, marker, key, sysctlFile))
	r.discover()

	// The plan in JSON carries the same content diffs as the text: the
	// lines of the world-readable file, a reason for the one that is not.
	plan := r.revert(0, n, d+"/open.conf", d+"/secret.conf", "--dry-run", "-o", "json")
	if !strings.Contains(plan.Stdout, "+open-one") || !strings.Contains(plan.Stdout, `"reason": "restricted"`) {
		t.Errorf("revert --dry-run -o json lacks the content of open.conf or the reason for secret.conf:\n%s", plan.Stdout)
	}
	// With nobody to ask (these tests have no terminal) and no
	// --auto-approve, the revert shows the same plan, writes nothing and
	// exits 9; the error says how to approve.
	confirm := r.revert(9, n, d+"/open.conf", "-o", "json")
	for _, want := range []string{`"formatVersion": "1.0"`, "+open-one"} {
		if !strings.Contains(confirm.Stdout, want) {
			t.Errorf("revert without approval lacks %q on standard output:\n%s", want, confirm.Stdout)
		}
	}
	for _, want := range []string{`"reason":"ConfirmationRequired"`, `"exitCode":9`, "--expect-plan hmac-sha256:"} {
		if !strings.Contains(confirm.Stderr, want) {
			t.Errorf("revert without approval lacks %q on standard error:\n%s", want, confirm.Stderr)
		}
	}
	if got := h.content(d + "/open.conf"); got != "open-two\n" {
		t.Errorf("revert without approval wrote %q", got)
	}
	out := r.revert(0, n, d+"/open.conf", d+"/secret.conf", d+"/gone.conf", d+"/added.conf",
		"--sysctl", key, "--delete-added", "--auto-approve")
	// The preview shows the lines of the world-readable file and says why
	// it shows no other; the marker sits in the file that is not.
	for _, want := range []string{
		"  ~ " + d + "/open.conf\n      ~ content changes\n        --- " + d + "/open.conf (live)\n        +++ " + d + "/open.conf (generation " + strconv.FormatInt(n, 10) + ")\n",
		"        -open-two\n        +open-one\n",
		"  ~ " + d + "/secret.conf\n",
		"~ content changes (not shown: the file may hold secrets, it is not world-readable)\n",
		"  + " + d + "/gone.conf (created again)\n",
		"  - " + d + "/added.conf (deleted: added since generation",
		"      ~ live: \"1\" -> \"0\" (set with sysctl -w)\n",
		"  applied  " + d + "/secret.conf\n",
		"  applied  " + key + " (sysctl -w)\n",
		"Approved: --auto-approve.\n",
	} {
		if !strings.Contains(out.Stdout, want) {
			t.Errorf("revert output lacks %q:\n%s", want, out.Stdout)
		}
	}
	for path, want := range map[string]string{
		d + "/open.conf":   "root:root 644 open-one\n",
		d + "/secret.conf": "root:root 600 secret=" + marker + "-one\n",
		d + "/gone.conf":   "root:daemon 640 gone\n",
	} {
		if got := h.stat(path) + " " + h.content(path); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
	if got := strings.TrimSpace(h.root("test -e " + d + "/added.conf && echo present || echo absent")); got != "absent" {
		t.Error("--delete-added kept the added file")
	}
	if got := strings.TrimSpace(h.root("sysctl -n " + key + "; cat " + sysctlFile)); got != "0\n"+key+" = 0" {
		t.Errorf("sysctl after the revert: %q", got)
	}
	h.noLeftovers(d)

	var rev *struct {
		Seq      int64  `json:"seq"`
		Trigger  string `json:"trigger"`
		Status   string `json:"status"`
		Summary  string `json:"summary"`
		Source   *int64 `json:"source"`
		Approval string `json:"approval"`
		Trial    *struct {
			Outcome string `json:"outcome"`
		} `json:"trial"`
	}
	hist := r.history()
	for i := range hist.Generations {
		if hist.Generations[i].Trigger == "revert" {
			rev = &hist.Generations[i]
		}
	}
	if rev == nil || rev.Source == nil || *rev.Source != n || rev.Approval != "auto-approve" ||
		!strings.HasPrefix(rev.Summary, fmt.Sprintf("reverted to %d: ", n)) || !strings.HasSuffix(rev.Summary, "approved: --auto-approve") {
		t.Errorf("history has no revert to %d approved with --auto-approve: %+v", n, hist.Generations)
	}
	// The preview with --show-secrets would show the file; nothing asked
	// for it, so the marker is nowhere.
	r.noSecret(marker)
}

// planDigestOf reads the digest of a revert's plan from its -o json
// output.
func planDigestOf(t *testing.T, res result) string {
	t.Helper()
	plan := decode[struct {
		Plan struct {
			PlanDigest string `json:"planDigest"`
		} `json:"plan"`
	}](t, res)
	if !strings.HasPrefix(plan.Plan.PlanDigest, "hmac-sha256:") || len(plan.Plan.PlanDigest) != len("hmac-sha256:")+64 {
		t.Fatalf("the plan has no digest in the form hmac-sha256:<64 hex digits>:\n%s", res.Stdout)
	}
	return plan.Plan.PlanDigest
}

// A revert is approved with the digest of the plan that was shown
// (--expect-plan): applied when the host would still get that plan, and
// refused with the new plan when the host changed what the revert touches.
func revertExpectPlan(t *testing.T, r *revertCLI) {
	h := r.h.with(t)
	const dir = cliRevertDir + "/expect"
	a, b, other := dir+"/a.conf", dir+"/b.conf", dir+"/other.conf"
	h.cleanup("rm -rf " + dir)
	h.root(fmt.Sprintf(`rm -rf %[1]s && mkdir -p %[1]s
printf 'one\n' >%[1]s/a.conf && chmod 0644 %[1]s/a.conf
printf 'one\n' >%[1]s/b.conf && chmod 0644 %[1]s/b.conf
printf 'other-one\n' >%[1]s/other.conf && chmod 0644 %[1]s/other.conf`, dir))
	n := r.discover()
	h.root(fmt.Sprintf(`printf 'two\n' >%[1]s/a.conf; printf 'two\n' >%[1]s/b.conf`, dir))
	r.discover()

	// Two previews of an unchanged host have the same digest: of the two
	// files, and of the whole revert.
	preview := func(paths ...string) string {
		args := append(append([]string{}, paths...), "--dry-run", "-o", "json")
		return planDigestOf(t, r.revert(0, n, args...))
	}
	digest := preview(a, b)
	if again := preview(a, b); again != digest {
		t.Errorf("two previews of an unchanged host have digests %s and %s", digest, again)
	}
	if whole, again := preview(), preview(); whole != again {
		t.Errorf("two previews of the whole revert of an unchanged host have digests %s and %s", whole, again)
	}

	// Something the revert does not touch changes: the plan is the same,
	// and the digest approves it.
	h.root(fmt.Sprintf(`printf 'other-two\n' >%s`, other))
	out := r.revert(0, n, a, b, "--expect-plan", digest)
	if !strings.Contains(out.Stdout, "Approved: --expect-plan") {
		t.Errorf("the revert approved by its digest does not say so:\n%s", out.Stdout)
	}
	for path, want := range map[string]string{a: "one\n", b: "one\n", other: "other-two\n"} {
		if got := h.content(path); got != want {
			t.Errorf("%s = %q, want %q", path, got, want)
		}
	}
	hist := r.history().Generations
	var approved bool
	for _, g := range hist {
		approved = approved || g.Trigger == "revert" && g.Approval == "expect-plan"
	}
	if !approved {
		t.Errorf("history has no revert approved with expect-plan: %+v", hist)
	}

	// A file in the plan changes after the preview: nothing is written,
	// the new plan is shown with its digest, and that digest approves it.
	h.root(fmt.Sprintf(`printf 'two\n' >%[1]s/a.conf; printf 'two\n' >%[1]s/b.conf`, dir))
	digest = preview(a, b)
	h.root(fmt.Sprintf(`printf 'three\n' >%s`, a))
	refused := r.revert(9, n, a, b, "--expect-plan", digest, "-o", "json")
	fresh := planDigestOf(t, refused)
	if fresh == digest {
		t.Errorf("the plan of a changed file has the digest it had before: %s", digest)
	}
	for _, want := range []string{`"reason":"ConfirmationRequired"`, `"exitCode":9`, "--expect-plan " + fresh, "changed since it was approved"} {
		if !strings.Contains(refused.Stderr, want) {
			t.Errorf("the refusal lacks %q on standard error:\n%s", want, refused.Stderr)
		}
	}
	if strings.Contains(refused.Stderr, digest) {
		t.Errorf("the refusal repeats the digest that was refused:\n%s", refused.Stderr)
	}
	for path, want := range map[string]string{a: "three\n", b: "two\n"} {
		if got := h.content(path); got != want {
			t.Errorf("after the refusal %s = %q, want %q (nothing written)", path, got, want)
		}
	}
	r.revert(0, n, a, b, "--expect-plan", fresh)
	for _, path := range []string{a, b} {
		if got := h.content(path); got != "one\n" {
			t.Errorf("%s = %q, want the generation's content back", path, got)
		}
	}
	// Both approvals at once is a usage error; nothing is read.
	r.revert(2, n, a, "--expect-plan", fresh, "--auto-approve")
}

// A file changed on the host between the preview's pass and the write is
// refused; the others are written. A stand-in for sshd's check, on the
// Debian family where sudo's path finds /usr/local/sbin first, edits the
// live file while the new one is checked.
func revertStaleFile(t *testing.T, r *revertCLI) {
	if r.name == hostRevertRocky {
		t.Log("the stand-in sshd needs /usr/local/sbin first in sudo's path: Debian family only")
		return
	}
	h := r.h.with(t)
	dropin := "/etc/ssh/sshd_config.d/90-lemano-revert-cli.conf"
	open := cliRevertDir + "/stale-other.conf"
	h.cleanup("rm -f /usr/local/sbin/sshd " + dropin + " " + open)
	h.root(fmt.Sprintf("mkdir -p %s && printf '# one\\n' >%s && printf 'one\\n' >%s", cliRevertDir, dropin, open))
	n := r.discover()
	h.root(fmt.Sprintf("printf '# two\\n' >%s && printf 'two\\n' >%s", dropin, open))
	r.discover()
	h.root(`cat >/usr/local/sbin/sshd <<'EOF'
#!/bin/sh
if [ "$1" = -t ] && [ "$2" = -f ]; then
	printf '# edited during the write\n' >` + dropin + `
fi
exec /usr/sbin/sshd "$@"
EOF
chmod 0755 /usr/local/sbin/sshd`)
	out := r.revert(7, n, dropin, open, "--no-trial", "--auto-approve")
	if !strings.Contains(out.Stdout, "  skipped  "+dropin+": changed since the preview\n") || !strings.Contains(out.Stdout, "  applied  "+open+"\n") {
		t.Errorf("revert output:\n%s", out.Stdout)
	}
	h.root("rm -f /usr/local/sbin/sshd")
	if got := h.content(dropin); got != "# edited during the write\n" {
		t.Errorf("the file edited during the write was overwritten: %q", got)
	}
	if got := h.content(open); got != "one\n" {
		t.Errorf("the other file: %q", got)
	}
	h.noLeftovers("/etc/ssh/sshd_config.d")
}

// A file that controls access is reverted as a trial; --auto-confirm keeps
// it once the fresh login worked, and nothing is left on the host.
func revertConfirmedTrial(t *testing.T, r *revertCLI) {
	h := r.h.with(t)
	dropin := "/etc/ssh/sshd_config.d/91-lemano-revert-cli-trial.conf"
	h.cleanup("rm -f " + dropin)
	h.root("printf '# a\\n' >" + dropin)
	n := r.discover()
	h.root("printf '# b\\n' >" + dropin)
	r.discover()
	out := r.revert(0, n, dropin, "--trial=2m", "--auto-approve", "--auto-confirm", "--reload", "sshd")
	if !strings.Contains(out.Stdout, "Trial confirmed (--auto-confirm): the host keeps the changes.\n") {
		t.Errorf("revert output:\n%s", out.Stdout)
	}
	if got := h.content(dropin); got != "# a\n" {
		t.Errorf("drop-in after the trial: %q", got)
	}
	if left := h.trialLeftovers(); left != "" {
		t.Errorf("a confirmed trial left: %q", left)
	}
	confirmed := false
	hist := r.history().Generations
	for _, g := range hist {
		if g.Trigger == "trial" && g.Trial != nil && g.Trial.Outcome == "confirmed" && g.Approval == "auto-confirm" {
			confirmed = true
		}
	}
	if !confirmed {
		t.Errorf("history has no trial confirmed with --auto-confirm: %+v", hist)
	}
}

// A trial folder that nothing will finish (its timer lost in a reboot) is
// reported as a condition on the target, with the command that finishes
// it; end-trial --keep removes it and the condition goes.
func unfinishedTrial(t *testing.T, r *revertCLI) {
	h := r.h.with(t)
	const id = "00000000000000000000beef"
	dir := "/var/lib/lemano/trial/" + id
	h.cleanup("rm -rf " + dir + " && rmdir /var/lib/lemano/trial /var/lib/lemano 2>/dev/null || true")
	h.root("mkdir -p -m 0700 /var/lib/lemano/trial " + dir + " && : >" + dir + "/pending && printf 'systemd\\n' >" + dir + "/how")
	r.discover()
	obj := r.e.expect(0, "get", "target", r.name, "-o", "json").Stdout
	if !strings.Contains(obj, `"type": "UnfinishedTrial"`) || !strings.Contains(obj, "an unfinished trial was found on the host ("+id) ||
		!strings.Contains(obj, "lemano target end-trial "+r.name+" --undo") {
		t.Fatalf("no UnfinishedTrial condition:\n%s", obj)
	}
	out := r.e.expect(0, "target", "end-trial", r.name, "--keep", "-f", r.e.targetsDir)
	if !strings.Contains(out.Stdout, "Trial "+id+" of "+r.name+": keep applied") {
		t.Errorf("end-trial output: %s", out.Stdout)
	}
	if left := h.trialLeftovers(); left != "" {
		t.Errorf("end-trial left: %q", left)
	}
	if obj := r.e.expect(0, "get", "target", r.name, "-o", "json").Stdout; strings.Contains(obj, "UnfinishedTrial") {
		t.Errorf("the condition stays:\n%s", obj)
	}
}

// A revert through the bastion: every connection it opens (the pass, the
// write, the last pass) goes through the jump host.
func TestRevertCLIThroughTheBastion(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	leaseExclusive(t, hostRevertInner)
	bastion := newJumpLab(t).bastion
	r := newRevertCLI(t, hostRevertInner, "    proxyJump: \"lemano@"+bastion+"\"\n",
		func(tg *connector.Target) { tg.ProxyJump = "lemano@" + bastion })
	h := r.h.with(t)
	h.cleanup("rm -rf " + cliRevertDir)
	h.root("mkdir -p " + cliRevertDir + " && printf 'one\\n' >" + cliRevertDir + "/via.conf")
	n := r.discover()
	h.root("printf 'two\\n' >" + cliRevertDir + "/via.conf")
	r.discover()
	r.revert(0, n, cliRevertDir+"/via.conf", "--auto-approve")
	if got := h.content(cliRevertDir + "/via.conf"); got != "one\n" {
		t.Errorf("through the bastion: %q", got)
	}
}

// A revert on a host whose only sudo rule asks for a password.
func TestRevertCLIWithSudoPassword(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	leaseExclusive(t, hostRevertPassword)
	l := newRevertLab(t)
	pw, err := os.ReadFile(filepath.Join(l.state, "revert", "password"))
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("the lab has no revert password host: restart it with `make lab-up`")
	}
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "sudo-password")
	if err := os.WriteFile(file, []byte(strings.TrimSpace(string(pw))+"\n"), 0o600); err != nil { //nolint:gosec // a file in the test's own folder
		t.Fatal(err)
	}
	r := newRevertCLI(t, hostRevertPassword, "    sudoPassword: \"file:"+file+"\"\n",
		func(tg *connector.Target) { tg.SudoPassword = "file:" + file })
	h := r.h.with(t)
	h.cleanup("rm -rf " + cliRevertDir)
	h.root("mkdir -p " + cliRevertDir + " && printf 'one\\n' >" + cliRevertDir + "/pw.conf && chmod 0600 " + cliRevertDir + "/pw.conf")
	n := r.discover()
	h.root("printf 'two\\n' >" + cliRevertDir + "/pw.conf")
	r.discover()
	r.revert(0, n, cliRevertDir+"/pw.conf", "--auto-approve")
	if got := h.stat(cliRevertDir+"/pw.conf") + " " + h.content(cliRevertDir+"/pw.conf"); got != "root:root 600 one\n" {
		t.Errorf("under the sudo password: %q", got)
	}
	r.noSecret(strings.TrimSpace(string(pw)))
}

// The case a trial exists for, through the CLI: the reverted sshd
// configuration refuses the login. The fresh login fails, Lemano exits 3
// and undoes the change through the write's own session (sshd keeps the
// sessions it has), and the trial's outcome is recorded.
func TestRevertCLILockout(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	leaseExclusive(t, hostRevertLockout)
	r := newRevertCLI(t, hostRevertLockout, "", nil)
	h := r.h.with(t)
	const lock = "/etc/ssh/sshd_config.d/00-lemano-revert-cli-lock.conf"
	h.cleanup("rm -f " + lock + " && systemctl reload ssh.service")
	// sshd reads its configuration when it starts or reloads: the file is
	// recorded while it is not in force yet.
	h.root("printf 'DenyUsers lemano\\n' >" + lock)
	n := r.discover()
	h.root("rm " + lock)
	r.discover()
	start := time.Now()
	out := r.revert(3, n, lock, "--trial=1m", "--auto-approve", "--auto-confirm", "--reload", "sshd")
	if !strings.Contains(out.Stdout, "The fresh login after the write failed") || !strings.Contains(out.Stdout, "undone at once") {
		t.Errorf("revert output:\n%s\n%s", out.Stdout, out.Stderr)
	}
	// The host is reachable again, without the lock: undone at once, or
	// by the host's timer if the undo could not run.
	deadline := start.Add(2 * time.Minute)
	for {
		got, err := h.rootCtx(t.Context(), "test -e "+lock+" && echo present || echo absent")
		if err == nil && strings.TrimSpace(got) == "absent" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the lockout was not undone (last %q, %v)", got, err)
		}
		time.Sleep(2 * time.Second)
	}
	if left := h.trialLeftovers(); left != "" {
		t.Errorf("the trial left: %q", left)
	}
	r.discover()
	var outcome string
	for _, g := range r.history().Generations {
		if g.Trial != nil && g.Trial.Outcome != "pending" {
			outcome = g.Trial.Outcome
		}
	}
	if outcome != "undone" && outcome != "reverted" {
		t.Errorf("the trial's outcome is %q, want undone or reverted", outcome)
	}
}

// A revert of a file that decides where the SSH server listens restarts it
// in the same step, inside the trial: a reload would not move a listener.
// (a) a drop-in of the SSH service with only a comment is put back, the
// server restarts, the fresh login passes and the change is kept; (b) a
// drop-in that moves the server to another port is put back, the fresh login
// on the target's port fails, and the host undoes it: SSH answers on the
// earlier port again.
func TestRevertCLISSHUnitDropIn(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	leaseExclusive(t, hostRevertLockout)
	r := newRevertCLI(t, hostRevertLockout, "", nil)
	h := r.h.with(t)
	const dir = "/etc/systemd/system/ssh.service.d"
	const note = dir + "/00-lemano-revert-cli-note.conf"
	const moved = dir + "/00-lemano-revert-cli-moved.conf"
	h.cleanup("rm -f " + note + " " + moved + " && rmdir " + dir + " 2>/dev/null; systemctl daemon-reload && systemctl restart ssh.service")

	// (a) recorded while present, removed, then put back by the revert.
	h.root("mkdir -p " + dir + " && printf '# a comment only\n' >" + note)
	n := r.discover()
	h.root("rm " + note)
	r.discover()
	out := r.revert(0, n, note, "--trial=1m", "--auto-approve", "--auto-confirm")
	if !strings.Contains(out.Stdout, "restarts the SSH server") {
		t.Errorf("the plan does not say the SSH server restarts:\n%s", out.Stdout)
	}
	if got := strings.TrimSpace(h.root("test -f " + note + " && echo present || echo absent")); got != "present" {
		t.Errorf("(a) the drop-in was not put back: %q", got)
	}
	if left := h.trialLeftovers(); left != "" {
		t.Errorf("(a) the trial left: %q", left)
	}

	// (b) a drop-in that moves the listener, recorded while not in force.
	h.root("printf '[Service]\nExecStart=\nExecStart=/usr/sbin/sshd -D -p 2299\n' >" + moved)
	m := r.discover()
	h.root("rm " + moved)
	r.discover()
	start := time.Now()
	out = r.revert(3, m, moved, "--trial=1m", "--auto-approve", "--auto-confirm")
	// The host sees that the server moved off the target's port and undoes the
	// change itself, before any login is tried.
	if !strings.Contains(out.Stdout, "and undid the changes at once") {
		t.Errorf("(b) revert output:\n%s\n%s", out.Stdout, out.Stderr)
	}
	deadline := start.Add(2 * time.Minute)
	for {
		got, err := h.rootCtx(t.Context(), "test -e "+moved+" && echo present || echo absent")
		if err == nil && strings.TrimSpace(got) == "absent" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("(b) the moved listener was not undone (last %q, %v)", got, err)
		}
		time.Sleep(2 * time.Second)
	}
	if got := strings.TrimSpace(h.root("ss -ltn | grep -c ':2299 ' || true")); got != "0" {
		t.Errorf("(b) the server still listens on the moved port: %q", got)
	}
	if left := h.trialLeftovers(); left != "" {
		t.Errorf("(b) the trial left: %q", left)
	}
	r.discover()
}

// A revert of a drop-in of the SSH socket that moves the listener to a
// port the target does not use: the host sees at once that it no longer
// listens where the target connects, and undoes the change itself, with the
// socket restarted on the earlier port. The output says what happened.
func TestRevertCLISSHSocketDropIn(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	leaseExclusive(t, hostRevertUbuntu)
	r := newRevertCLI(t, hostRevertUbuntu, "", nil)
	h := r.h.with(t)
	const dir = "/etc/systemd/system/ssh.socket.d"
	const moved = dir + "/00-lemano-revert-cli-moved.conf"
	h.cleanup("rm -f " + moved + " && rmdir " + dir + " 2>/dev/null; systemctl daemon-reload && systemctl stop ssh.service; systemctl restart ssh.socket")
	if got := strings.TrimSpace(h.root("systemctl is-active ssh.socket || true")); got != "active" {
		t.Skipf("the host's SSH server is not socket-activated (%q)", got)
	}

	// Recorded while present but not in force (systemd has not read it),
	// removed, then put back by the revert.
	h.root("mkdir -p " + dir + " && printf '[Socket]\nListenStream=\nListenStream=0.0.0.0:2299\nListenStream=[::]:2299\n' >" + moved)
	m := r.discover()
	h.root("rm " + moved)
	r.discover()
	start := time.Now()
	out := r.revert(3, m, moved, "--trial=1m", "--auto-approve", "--auto-confirm")
	t.Logf("revert output:\n%s\n%s", out.Stdout, out.Stderr)
	if !strings.Contains(out.Stdout, "and undid the changes at once") {
		t.Errorf("the output does not say the change was undone by the host at once:\n%s", out.Stdout)
	}
	if strings.Contains(out.Stdout, "The fresh login after the write failed") {
		t.Errorf("the output claims the undo failed:\n%s", out.Stdout)
	}
	// SSH answers on the target's port again within seconds, not at the
	// end of the window.
	deadline := start.Add(30 * time.Second)
	for {
		got, err := h.rootCtx(t.Context(), "test -e "+moved+" && echo present || echo absent")
		if err == nil && strings.TrimSpace(got) == "absent" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the socket drop-in was not undone in time (last %q, %v)", got, err)
		}
		time.Sleep(2 * time.Second)
	}
	if got := strings.TrimSpace(h.root("systemctl show -p Listen ssh.socket | grep -c ':2299' || true")); got != "0" {
		t.Errorf("the socket still listens on the moved port: %q", got)
	}
	if left := h.trialLeftovers(); left != "" {
		t.Errorf("the trial left: %q", left)
	}
	r.discover()
}
