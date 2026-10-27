// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
)

// examplesDir holds the files the guides include: the unit files, the cron
// line and the webhook recipe.
var examplesDir = filepath.Join("..", "..", "docs", "examples")

// TestSummary is acceptance item 3 of L1.5b: after a pass, a file written
// by hand through sudo and a package installed by hand, a second pass and
// lemano summary shows the package grouped by the log that recorded it and
// the file attributed to the user; a target that cannot be reached is not
// read; --out writes whole files; --detailed-exitcode gives 8 or 0.
func TestSummary(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	h := pickHost(t, true, "debian-12")
	if platforms[h.name].family != "debian" {
		t.Skipf("%s is not of the Debian family", h.name)
	}
	leaseExclusive(t, h.name)
	const path = "/etc/lemano-e2e-summary.conf"
	r := newRemote(t, h)
	r.restore(t, "rm -f "+path+"; if dpkg -s lemano-e2e >/dev/null 2>&1; then dpkg --purge lemano-e2e >/dev/null; fi")
	e := firstPass(t, h).env(t)

	r.must(t, debPackage("1.0", "one"), true)
	r.must(t, "printf 'level=1\\n' | sudo -n /usr/bin/tee "+path+" >/dev/null", false)
	if res := e.discover(0, h.name); res.Generation == nil || *res.Generation != 1 {
		t.Fatalf("second pass = %+v, want generation 1", res)
	}
	host, port := closedPort(t)
	e.writeTarget(targetSpec{name: "gone", host: host, port: port, user: "lemano", credential: h.conn.Credential, connect: "2s"})
	e.expect(3, "discover", "gone", "-f", e.targetsDir)

	start := time.Now()
	s := decode[v1alpha1.Summary](t, e.expect(0, "summary", "-o", "json"))
	t.Logf("summary of 2 targets: %v", time.Since(start))
	if s.FormatVersion != v1alpha1.SummaryFormatVersion || s.Counts.Targets != 2 || s.Counts.Changed != 1 || s.Counts.NotRead != 1 {
		t.Fatalf("summary = %+v, want 2 targets: 1 changed, 1 not read", s.Counts)
	}
	byName := map[string]v1alpha1.TargetSummary{}
	for _, ts := range s.Targets {
		byName[ts.Name] = ts
	}
	gone := byName["gone"]
	if gone.State != v1alpha1.SummaryNotRead || len(gone.NotRead) == 0 || gone.NotRead[len(gone.NotRead)-1].Reason != v1alpha1.NotReadUnreachable || gone.To != nil {
		t.Errorf("gone = %+v, want not read: unreachable, no generation", gone)
	}
	web := byName[h.name]
	if web.State != v1alpha1.SummaryChanged || web.From == nil || *web.From != 0 || *web.To != 1 {
		t.Fatalf("%s = %+v, want changed from 0 to 1", h.name, web)
	}
	var pkg, file *v1alpha1.ChangeGroup
	for i, g := range web.Groups {
		for _, id := range g.Objects {
			switch id {
			case "Package/lemano-e2e":
				pkg = &web.Groups[i]
			case "File/" + path:
				file = &web.Groups[i]
			}
		}
	}
	if pkg == nil || pkg.Change != v1alpha1.ChangeAdded || pkg.Attribution.Confidence != v1alpha1.ConfidencePackage || pkg.Attribution.Action != "install" {
		t.Errorf("the package's group = %+v, want added, from the package log's install", pkg)
	}
	if file == nil || file.Attribution.Confidence != v1alpha1.ConfidenceEvidence || file.Attribution.Source != "sudo" || file.Attribution.User != h.conn.User {
		t.Errorf("the file's group = %+v, want attributed to %s through sudo", file, h.conn.User)
	}

	text := e.expect(0, "summary").Stdout
	t.Logf("lemano summary:\n%s", text)
	for _, want := range []string{
		"2 servers since ",
		"gone: not read",
		h.name + ": first discovered, generation 0 -> 1",
		"File " + path + " added by " + h.conn.User + " (sudo)",
		"next: lemano diff " + h.name + " 0 1",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the text lacks %q:\n%s", want, text)
		}
	}
	if !strings.Contains(text, "lemano-e2e installed by ") && !strings.Contains(text, "lemano-e2e added by ") {
		t.Errorf("the text does not name the package:\n%s", text)
	}

	// Exit 8 while something needs attention, 0 for a target unchanged
	// over a period too short to hold its generations.
	e.expect(8, "summary", "--detailed-exitcode")
	quiet := e.expect(0, "summary", h.name, "--since", "1ns", "--detailed-exitcode").Stdout
	if want := "1 server since "; !strings.HasPrefix(quiet, want) || strings.Count(quiet, "\n") != 1 {
		t.Errorf("an unchanged target's summary = %q, want the headline alone", quiet)
	}

	summaryOutIsAtomic(t, e)
	e.scanOutput(secrets{})
}

// summaryOutIsAtomic rewrites a --out file again and again while readers
// read it: every read sees a whole file, and no temporary file is left.
func summaryOutIsAtomic(t *testing.T, e *env) {
	t.Helper()
	want := e.expect(0, "summary", "-o", "prometheus").Stdout
	dir := t.TempDir()
	out := filepath.Join(dir, "lemano.prom")
	e.expect(0, "summary", "-o", "prometheus", "--out", out)
	stop := make(chan struct{})
	var (
		wg    sync.WaitGroup
		reads int
		bad   []string
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			b, err := os.ReadFile(out) //nolint:gosec // the file the test asked for
			reads++
			if err != nil || !bytes.HasSuffix(b, []byte("\n")) || len(b) != len(want) {
				bad = append(bad, fmt.Sprintf("%d bytes, %v", len(b), err))
			}
		}
	}()
	for range 10 {
		e.expect(0, "summary", "-o", "prometheus", "--out", out)
	}
	close(stop)
	wg.Wait()
	if len(bad) > 0 {
		t.Errorf("%d of %d reads saw a partial file: %q", len(bad), reads, bad[:min(len(bad), 5)])
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Errorf("the folder holds %v (%v), want the file alone", entries, err)
	}
	if got := readFile(t, out); got != want {
		t.Errorf("--out wrote %q, want the output %q", got, want)
	}
}

// TestSummaryTimer checks the unit files of the scheduling guide on a
// revert host, which runs systemd and which no read test shares:
// systemd-analyze verify accepts them, and starting the service once runs
// a pass, then the summary, which writes its file. The host discovers
// itself, through its own loopback address, as the lemano account would
// on a bastion. Its units and the account's keys are put back after.
func TestSummaryTimer(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	leaseExclusive(t, hostRevertLockout)
	h := newRevertLab(t).host(t, hostRevertLockout, nil)
	service := readFile(t, filepath.Join(examplesDir, "lemano-discover.service"))
	timer := readFile(t, filepath.Join(examplesDir, "lemano-discover.timer"))
	const home = "/home/lemano"
	keys := home + "/.ssh/authorized_keys"
	h.root("cp -p " + keys + " " + keys + ".lemano-summary")
	h.cleanup(strings.Join([]string{
		"systemctl stop lemano-discover.timer lemano-discover.service 2>/dev/null || true",
		"rm -f /etc/systemd/system/lemano-discover.service /etc/systemd/system/lemano-discover.timer /usr/local/bin/lemano",
		"systemctl daemon-reload",
		"systemctl reset-failed lemano-discover.service 2>/dev/null || true",
		"rm -rf /etc/lemano /var/lib/lemano " + home + "/.local/share/lemano " + home + "/.config/lemano " + home + "/.ssh/lemano-self " + home + "/.ssh/lemano-self.pub",
		"mv " + keys + ".lemano-summary " + keys,
	}, "\n"))

	h.root(uploadScript(t, binaryPath, "/usr/local/bin/lemano", "0755"))
	target := "apiVersion: lemano.dev/v1alpha1\nkind: Target\nmetadata:\n  name: self\nspec:\n  connector:\n    type: ssh\n" +
		"    host: 127.0.0.1\n    port: 22\n    user: lemano\n    credential: file:" + home + "/.ssh/lemano-self\n    sshConfig: false\n"
	h.root("mkdir -p /etc/lemano/targets\n" + heredoc("/etc/lemano/targets/self.yaml", target) +
		heredoc("/etc/systemd/system/lemano-discover.service", service) +
		heredoc("/etc/systemd/system/lemano-discover.timer", timer) +
		"chmod 0644 /etc/lemano/targets/self.yaml /etc/systemd/system/lemano-discover.service /etc/systemd/system/lemano-discover.timer\n")
	// The account's key to reach the host itself, and its store, with the
	// host key pinned once by hand as the guide says.
	asLemano(t, h, strings.Join([]string{
		"ssh-keygen -q -t ed25519 -N '' -C lemano-summary-self -f " + home + "/.ssh/lemano-self",
		"cat " + home + "/.ssh/lemano-self.pub >> " + keys,
		"/usr/local/bin/lemano init >/dev/null",
		"/usr/local/bin/lemano discover -f /etc/lemano/targets --accept-new-host-key >/dev/null",
	}, "\n"))

	out := h.root("systemd-analyze verify /etc/systemd/system/lemano-discover.service /etc/systemd/system/lemano-discover.timer 2>&1 || echo \"exit status $?\"")
	if strings.TrimSpace(out) != "" {
		t.Errorf("systemd-analyze verify printed:\n%s", out)
	}
	h.root("systemctl daemon-reload\nsystemctl start lemano-discover.service")
	got := h.root("cat /var/lib/lemano/summary.txt")
	t.Logf("summary written by the service:\n%s", got)
	if !strings.HasPrefix(got, "1 server since ") || !strings.Contains(got, "self: first discovered") {
		t.Errorf("the service's summary = %q, want the headline and the first discovery of self", got)
	}
	passes := asLemano(t, h, "/usr/local/bin/lemano history self --passes -o json")
	if n := strings.Count(passes, `"result"`); n < 2 {
		t.Errorf("the service ran no pass: %d passes recorded", n)
	}
}

// asLemano runs a script on a revert host as the login account, without
// sudo, and returns its standard output.
func asLemano(t *testing.T, h *revertHost, script string) string {
	t.Helper()
	s, err := h.open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	var out bytes.Buffer
	res, err := s.Run(t.Context(), connector.Request{Script: []byte("set -eu\n" + script), Sudo: connector.SudoNever, Stdout: &out})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitStatus != 0 {
		t.Fatalf("%s: script exited with status %d; stderr: %q", h.name, res.ExitStatus, res.Stderr)
	}
	return out.String()
}

// TestSummaryWebhookRecipe runs the webhook recipe of the daily summary
// guide against a listener in the test: it posts the summary's headline
// when a target needs attention, and reads the URL from the curl config
// file, never from its command line.
func TestSummaryWebhookRecipe(t *testing.T) {
	for _, tool := range []string{"jq", "curl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("the recipe needs %s, which this machine lacks", tool)
		}
	}
	t.Parallel()
	h := pickHost(t, true, "debian-12")
	lease(t, h.name)
	e := firstPass(t, h).env(t)

	var (
		mu   sync.Mutex
		body []byte
	)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		buf := new(bytes.Buffer)
		_, _ = buf.ReadFrom(req.Body)
		body = buf.Bytes()
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })

	dir := t.TempDir()
	config := filepath.Join(dir, "webhook.curl")
	if err := os.WriteFile(config, []byte(`url = "http://`+l.Addr().String()+`/hook"`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// lemano on the script's PATH is the binary under test, in the test's
	// own world.
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(binaryPath, filepath.Join(bin, "lemano")); err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs(filepath.Join(examplesDir, "summary-webhook.sh"))
	if err != nil {
		t.Fatal(err)
	}
	// The first discovery is in the last day, so the target has changed
	// and the recipe posts.
	run := func() (string, error) {
		cmd := e.command(t.Context(), nil)
		cmd.Path, cmd.Args = "/bin/sh", []string{"sh", script}
		cmd.Env = append(cmd.Env, "PATH="+bin+":"+os.Getenv("PATH"), "LEMANO_WEBHOOK_CONFIG="+config)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run(); err != nil {
		t.Fatalf("recipe: %v\n%s", err, out)
	}
	mu.Lock()
	got := string(body)
	mu.Unlock()
	if !strings.Contains(got, `"text"`) || !strings.Contains(got, "1 server since ") || !strings.Contains(got, h.name+": changed") {
		t.Errorf("the webhook received %q, want the headline and %s's state", got, h.name)
	}
	if strings.Contains(got, l.Addr().String()) {
		t.Errorf("the message holds the webhook's address: %q", got)
	}
}

// uploadScript returns a script that writes the local file src to dst on
// a host with mode, gzipped and in base64 inside the script: the tests
// reach the lab hosts over SSH only.
func uploadScript(t *testing.T, src, dst, mode string) string {
	t.Helper()
	b, err := os.ReadFile(src) //nolint:gosec // the binary under test
	if err != nil {
		t.Fatal(err)
	}
	var z bytes.Buffer
	w := gzip.NewWriter(&z)
	if _, err := w.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	enc := base64.StdEncoding.EncodeToString(z.Bytes())
	var s strings.Builder
	s.WriteString("base64 -d <<'LEMANO_UPLOAD' | gunzip > " + dst + ".tmp\n")
	for i := 0; i < len(enc); i += 76 {
		s.WriteString(enc[i:min(i+76, len(enc))])
		s.WriteByte('\n')
	}
	s.WriteString("LEMANO_UPLOAD\nchmod " + mode + " " + dst + ".tmp\nmv " + dst + ".tmp " + dst + "\n")
	return s.String()
}

// heredoc returns the lines of a script that write content to path.
func heredoc(path, content string) string {
	return "cat > " + path + " <<'LEMANO_FILE'\n" + content + "\nLEMANO_FILE\n"
}
