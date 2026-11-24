// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// The tests in this file drive the real command-line tool and the real
// engine on a real store in a temporary folder; only the hosts are fake.
package client_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/opafra/lemano/client"
	"github.com/opafra/lemano/internal/cli"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/connector/fake"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/engine"
	"github.com/opafra/lemano/internal/testutil"
)

// world is one operator's machine: a home folder, target files and fake
// hosts.
type world struct {
	t       *testing.T
	home    string
	targets string
	store   string
	env     map[string]string
	fake    *fake.Connector
	locker  engine.Locker
	rekeyer engine.Rekeyer
}

func newWorld(t *testing.T) *world {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	w := &world{
		t:       t,
		home:    home,
		targets: filepath.Join(home, "targets"),
		store:   filepath.Join(home, ".local", "share", "lemano", "lemano.db"),
		// The person running the tests may have an ssh configuration;
		// it must not change where the fake targets are.
		env:  map[string]string{client.EnvSSHConfig: "none"},
		fake: fake.New(),
	}
	if err := os.MkdirAll(w.targets, 0o700); err != nil {
		t.Fatal(err)
	}
	return w
}

// addTarget writes a target file and registers the fake host behind it.
func (w *world) addTarget(name string, responses ...fake.Response) {
	w.t.Helper()
	doc := "apiVersion: lemano.dev/v1alpha1\nkind: Target\nmetadata:\n  name: " + name +
		"\n  labels:\n    role: web\nspec:\n  connector:\n    type: ssh\n    host: 10.0.0.7\n    credential: file:keys/" + name + "\n"
	if err := os.WriteFile(filepath.Join(w.targets, name+".yaml"), []byte(doc), 0o600); err != nil {
		w.t.Fatal(err)
	}
	w.host(name, responses...)
}

func (w *world) host(name string, responses ...fake.Response) {
	w.fake.Add(name, fake.Host{
		HostKey:   connector.HostKey{Type: "ssh-ed25519", Fingerprint: testutil.Fingerprint(name)},
		Responses: responses,
	})
}

// lemano runs the command-line tool and returns its exit code, standard
// output and standard error.
func (w *world) lemano(args ...string) (int, string, string) {
	w.t.Helper()
	var stdout, stderr bytes.Buffer
	code := cli.Run(context.Background(), args, cli.Options{
		Version: "v0.0.0-test",
		Stdout:  &stdout,
		Stderr:  &stderr,
		Getenv:  func(k string) string { return w.env[k] },
		NewClient: func(o client.Options) (client.Interface, error) {
			return client.NewTestLocal(o, testutil.WithPassIDs(w.fake), w.rekeyer, w.locker)
		},
	})
	return code, stdout.String(), stderr.String()
}

// must runs the tool and fails the test unless it exits with want.
func (w *world) must(want int, args ...string) (string, string) {
	w.t.Helper()
	code, stdout, stderr := w.lemano(args...)
	if code != want {
		w.t.Fatalf("lemano %s: exit %d, want %d\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), code, want, stdout, stderr)
	}
	return stdout, stderr
}

func ok(facts []testutil.Fact) fake.Response {
	return fake.Response{Stdout: testutil.Stream{Facts: facts}.Bytes()}
}

func contains(t *testing.T, what, got string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("%s lacks %q:\n%s", what, w, got)
		}
	}
}

func TestInitOnce(t *testing.T) {
	w := newWorld(t)
	stdout, _ := w.must(cli.ExitOK, "init")
	contains(t, "init output", stdout, "Created the store at "+w.store, "Created the key file at", "unrecoverable without this key")
	keyPath := filepath.Join(w.home, ".config", "lemano", "key")
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("key mode = %04o, want 0600", info.Mode().Perm())
	}
	key, err := os.ReadFile(keyPath) //nolint:gosec // the key file in the test's own home folder
	if err != nil {
		t.Fatal(err)
	}
	_, stderr := w.must(cli.ExitError, "init")
	contains(t, "second init", stderr, "a store already exists")
	again, err := os.ReadFile(keyPath) //nolint:gosec // the key file in the test's own home folder
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(key, again) {
		t.Error("the second init changed the key")
	}
}

func TestDiscoverHistoryDiffVerify(t *testing.T) {
	w := newWorld(t)
	facts := testutil.DebianFacts("web-07")
	renamed := testutil.SetFact(facts, discovery.FactHostname, "web-08")
	w.addTarget("web-07", ok(facts), ok(facts), ok(renamed))
	w.must(cli.ExitOK, "init")

	stdout, _ := w.must(cli.ExitOK, "discover", "-f", w.targets)
	contains(t, "first discover", stdout, "web-07", "changed", "first discovery")
	stdout, _ = w.must(cli.ExitOK, "discover", "web-07", "-f", w.targets)
	contains(t, "second discover", stdout, "unchanged")
	stdout, _ = w.must(cli.ExitOK, "discover", "-l", "role=web", "-f", w.targets)
	contains(t, "third discover", stdout, "changed: hostname")

	stdout, _ = w.must(cli.ExitOK, "history", "web-07")
	contains(t, "history", stdout, "SEQ", "first discovery", "changed: hostname")
	stdout, _ = w.must(cli.ExitOK, "history", "web-07", "--passes")
	contains(t, "history --passes", stdout, "unchanged", "Blind windows", "none")

	stdout, _ = w.must(cli.ExitOK, "diff", "web-07", "0", "1")
	contains(t, "diff", stdout, `~ hostname: "web-07" -> "web-08"`, "Objects: no change")
	if strings.Count(stdout, "~ ") != 1 {
		t.Errorf("diff shows more than the hostname:\n%s", stdout)
	}

	stdout, _ = w.must(cli.ExitOK, "target", "list")
	contains(t, "target list", stdout, "NAME", "web-07", "10.0.0.7", "debian", "changed", "1")
	stdout, _ = w.must(cli.ExitOK, "target", "show", "web-07", "-o", "yaml")
	contains(t, "target show -o yaml", stdout, "kind: Target", "hostname: web-08", "family: debian", "credential: file:"+filepath.Join(w.targets, "keys", "web-07"))
	stdout, _ = w.must(cli.ExitOK, "target", "list", "-l", "family=rhel")
	if strings.Contains(stdout, "web-07") {
		t.Errorf("selector family=rhel listed web-07:\n%s", stdout)
	}

	stdout, _ = w.must(cli.ExitOK, "verify", "web-07")
	contains(t, "verify", stdout, "2 generation(s)", "no errors were found")

	// One byte of generation 1's stored JSON.
	db, err := sql.Open("sqlite", w.store)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE generations SET document = replace(document, '"web-08"', '"web-09"') WHERE seq = 1`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	stdout, stderr := w.must(cli.ExitIntegrity, "verify", "web-07")
	contains(t, "tampered verify", stdout, "broken at generation 1 (hash-mismatch)")
	contains(t, "tampered verify stderr", stderr, "does not verify")
}

func TestUnreachableAndBlindWindow(t *testing.T) {
	w := newWorld(t)
	w.addTarget("web-07", ok(testutil.DebianFacts("web-07")))
	w.must(cli.ExitOK, "init")
	w.must(cli.ExitOK, "discover", "-f", w.targets)
	w.fake.Add("web-07", fake.Host{OpenErr: &connector.UnreachableError{Address: "10.0.0.7:22", Err: errors.New("no route to host")}})
	stdout, stderr := w.must(cli.ExitConnection, "discover", "-f", w.targets)
	contains(t, "unreachable discover", stdout, "unreachable")
	contains(t, "unreachable stderr", stderr, "error: web-07: connect to 10.0.0.7:22: no route to host")

	// One missed pass right after a success is no blind window: a window
	// opens when no pass succeeded for two intervals (one hour each).
	stdout, _ = w.must(cli.ExitOK, "history", "web-07", "--passes")
	contains(t, "no window yet", stdout, "unreachable", "two intervals of 1h0m0s", "none")

	// Five hours later the first pass is old enough for the window.
	w.agePasses(5 * time.Hour)
	stdout, _ = w.must(cli.ExitOK, "history", "web-07", "--passes")
	contains(t, "blind window", stdout, "unreachable", "(not reached since)")
}

// TestNextPass checks the schedule that get shows: a due pass, and an
// overdue one.
func TestNextPass(t *testing.T) {
	w := newWorld(t)
	w.addTarget("web-07", ok(testutil.DebianFacts("web-07")))
	w.must(cli.ExitOK, "init")
	stdout, _ := w.must(cli.ExitOK, "discover", "-f", w.targets)
	contains(t, "first discover", stdout, "changed")
	stdout, _ = w.must(cli.ExitOK, "target", "list")
	contains(t, "target list", stdout, "NEXT PASS", "in 59m")
	stdout, _ = w.must(cli.ExitOK, "target", "show", "web-07")
	contains(t, "target show", stdout, "a pass is expected every 1h0m0s; next pass in 59m")

	w.agePasses(90 * time.Minute)
	stdout, _ = w.must(cli.ExitOK, "target", "show", "web-07")
	contains(t, "target show overdue", stdout, "next pass overdue 30m")
	stdout, _ = w.must(cli.ExitOK, "target", "show", "web-07", "-o", "json")
	contains(t, "target show json", stdout, `"overdue": true`, `"interval": "1h0m0s"`)
}

// agePasses moves the start of every recorded pass back by d, as if
// it had been recorded that long ago.
func (w *world) agePasses(d time.Duration) {
	w.t.Helper()
	db, err := sql.Open("sqlite", w.store)
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE passes SET started_at = started_at - ?`, d.Milliseconds()); err != nil {
		w.t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		w.t.Fatal(err)
	}
}

func TestHostKeyRefusals(t *testing.T) {
	w := newWorld(t)
	w.addTarget("web-07")
	w.must(cli.ExitOK, "init")
	presented := connector.HostKey{Type: "ssh-ed25519", Fingerprint: testutil.Fingerprint("presented")}
	w.fake.Add("web-07", fake.Host{OpenErr: &connector.UnknownHostKeyError{Address: "10.0.0.7:22", Presented: presented, KnownHosts: "known_hosts"}})
	_, stderr := w.must(cli.ExitIdentity, "discover", "-f", w.targets)
	contains(t, "unknown key", stderr, presented.Fingerprint, "--accept-new-host-key")

	w.fake.Add("web-07", fake.Host{OpenErr: &connector.ChangedHostKeyError{Address: "10.0.0.7:22", Presented: presented, KnownHosts: "known_hosts",
		Pinned: []connector.HostKey{{Type: "ssh-ed25519", Fingerprint: testutil.Fingerprint("old")}}}})
	_, stderr = w.must(cli.ExitIdentity, "discover", "-f", w.targets)
	contains(t, "changed key", stderr, "has changed", "lemano target rekey web-07 --fingerprint "+presented.Fingerprint)
	stdout, _ := w.must(cli.ExitOK, "target", "list")
	contains(t, "condition", stdout, "HostKeyChanged")
}

// fakeRekeyer accepts one fingerprint.
type fakeRekeyer struct{ want string }

func (r fakeRekeyer) Rekey(_ context.Context, t connector.Target, fp string) (connector.HostKey, error) {
	if fp != r.want {
		return connector.HostKey{}, errors.New("rekey " + t.Address() + ": no presented host key matches the given fingerprint")
	}
	return connector.HostKey{Type: "ssh-ed25519", Fingerprint: fp, NewlyPinned: true}, nil
}

func TestRekeyAndConfirmIdentity(t *testing.T) {
	w := newWorld(t)
	facts := testutil.DebianFacts("web-07")
	reinstalled := testutil.SetFact(facts, discovery.FactMachineAppID, "6c1f4a2e-9b3d-4e5f-a1b2-c3d4e5f60718")
	w.addTarget("web-07", ok(facts), ok(reinstalled), ok(reinstalled))
	w.rekeyer = fakeRekeyer{want: testutil.Fingerprint("new")}
	w.must(cli.ExitOK, "init")
	w.must(cli.ExitOK, "discover", "-f", w.targets)

	stdout, _ := w.must(cli.ExitOK, "target", "rekey", "web-07", "--fingerprint", testutil.Fingerprint("new"))
	contains(t, "rekey", stdout, "Pinned ssh-ed25519 "+testutil.Fingerprint("new")+" for web-07",
		"usually has a new machine ID as well", "IdentityChanged", "lemano target confirm-identity web-07")

	_, stderr := w.must(cli.ExitIdentity, "discover", "-f", w.targets)
	contains(t, "identity changed", stderr, "lemano target confirm-identity web-07")
	stdout, _ = w.must(cli.ExitOK, "target", "list")
	contains(t, "condition", stdout, "IdentityChanged")
	stdout, _ = w.must(cli.ExitOK, "target", "confirm-identity", "web-07")
	contains(t, "confirm", stdout, "Confirmed the new identity of web-07: new targetUid ")
	stdout, _ = w.must(cli.ExitOK, "discover", "-f", w.targets)
	contains(t, "after confirmation", stdout, "changed: machineAppId")
	w.must(cli.ExitError, "target", "confirm-identity", "web-07")
	stdout, _ = w.must(cli.ExitOK, "history", "web-07")
	contains(t, "history across lives", stdout, "new machine identity, targetUid ")
	stdout, _ = w.must(cli.ExitOK, "diff", "web-07", "0", "1")
	contains(t, "diff across lives", stdout, "different lives of the target", "targetUid ")
	stdout, _ = w.must(cli.ExitOK, "history", "web-07", "-o", "json")
	contains(t, "history json", stdout, `"targetUid": "`)
	w.must(cli.ExitOK, "verify", "web-07")
}

func TestLockHeldAndUnlock(t *testing.T) {
	w := newWorld(t)
	slow := ok(testutil.DebianFacts("web-07"))
	slow.Delay = 3 * time.Second
	w.addTarget("web-07", slow)
	w.addTarget("db-01", ok(testutil.DebianFacts("db-01")))
	w.must(cli.ExitOK, "init")

	var wg sync.WaitGroup
	var first int
	wg.Go(func() { first, _, _ = w.lemano("discover", "web-07", "-f", w.targets) })
	// Wait until the first discover holds the lock, however long it takes
	// to start, rather than for a fixed time.
	for deadline := time.Now().Add(10 * time.Second); ; {
		held, err := client.LockHeld(context.Background(), client.Options{StorePath: w.store}, "web-07")
		if err != nil {
			t.Fatal(err)
		}
		if held {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the first discover never took the lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	start := time.Now()
	code, _, stderr := w.lemano("discover", "web-07", "-f", w.targets)
	if code != cli.ExitLock {
		t.Errorf("second discover: exit %d, want %d; stderr %s", code, cli.ExitLock, stderr)
	}
	// The first pass holds the lock for seconds more: a second discover
	// that waited for it would take about that long.
	if time.Since(start) > 1500*time.Millisecond {
		t.Error("the second discover waited for the lock")
	}
	contains(t, "held", stderr, "web-07 is locked by", "(pid", "discover", "lemano unlock web-07 --force")
	w.must(cli.ExitOK, "discover", "db-01", "-f", w.targets)
	wg.Wait()
	if first != cli.ExitOK {
		t.Errorf("first discover: exit %d", first)
	}

	release, err := client.HoldLock(context.Background(), client.Options{StorePath: w.store}, "web-07")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	stdout, _ := w.must(cli.ExitOK, "unlock", "web-07", "--force")
	contains(t, "unlock", stdout, "Released the lock on web-07")
	_, stderr = w.must(cli.ExitError, "unlock", "web-07", "--force")
	contains(t, "second unlock", stderr, "not locked")
}

// No secret material in the output or logs of a pass at debug level, and
// no raw machine or boot ID in the output, the logs or the store.
func TestNoSecretsInOutputOrLogs(t *testing.T) {
	const passphrase = "a passphrase long enough for lemano"
	const rawMachine = "b08dfa6083e7567a1921a715000001fb"
	const rawBoot = "9f0e1d2c3b4a59687766554433221100"
	privateKey := "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQ\n-----END OPENSSH PRIVATE KEY-----\n"

	for _, mode := range []string{"key file", "passphrase"} {
		t.Run(mode, func(t *testing.T) {
			w := newWorld(t)
			if mode == "passphrase" {
				w.env[client.EnvPassphrase] = passphrase
			}
			facts := testutil.DropFact(testutil.DropFact(testutil.DebianFacts("old"), discovery.FactMachineAppID), discovery.FactBootAppID)
			facts = append(facts, testutil.Fact{Name: "machineIdRaw", Value: rawMachine}, testutil.Fact{Name: "bootIdRaw", Value: rawBoot})
			w.addTarget("old", ok(facts), ok(facts))
			if err := os.MkdirAll(filepath.Join(w.targets, "keys"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(w.targets, "keys", "old"), []byte(privateKey), 0o600); err != nil {
				t.Fatal(err)
			}

			var out strings.Builder
			for _, args := range [][]string{
				{"init"},
				{"--log-level", "debug", "discover", "-f", w.targets},
				{"--log-level", "debug", "discover", "-f", w.targets, "-o", "json"},
				{"--log-level", "debug", "history", "old", "--passes", "-o", "yaml"},
				{"--log-level", "debug", "target", "show", "old", "-o", "json"},
				{"--log-level", "debug", "verify", "old"},
			} {
				code, stdout, stderr := w.lemano(args...)
				if code != cli.ExitOK {
					t.Fatalf("lemano %v: exit %d\n%s", args, code, stderr)
				}
				out.WriteString(stdout)
				out.WriteString(stderr)
			}
			all := out.String()
			if !strings.Contains(all, "level=DEBUG") {
				t.Fatal("no debug log was written; the test checks nothing")
			}
			secrets := []string{passphrase, "PRIVATE KEY", "b3BlbnNzaC1rZXkt", rawMachine, rawBoot}
			if mode == "key file" {
				key, err := os.ReadFile(filepath.Join(w.home, ".config", "lemano", "key"))
				if err != nil {
					t.Fatal(err)
				}
				line := strings.TrimSpace(string(key))
				secrets = append(secrets, line, strings.ToLower(line), line[len("LEMANO-KEY-1"):len("LEMANO-KEY-1")+20])
			}
			var stored []byte
			entries, err := os.ReadDir(filepath.Dir(w.store))
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if e.IsDir() {
					// The lock files: empty, one for each target.
					continue
				}
				b, err := os.ReadFile(filepath.Join(filepath.Dir(w.store), e.Name()))
				if err != nil {
					t.Fatal(err)
				}
				stored = append(stored, b...)
			}
			for _, s := range secrets {
				if strings.Contains(all, s) {
					t.Errorf("output or logs contain %q", s)
				}
			}
			for _, s := range []string{rawMachine, rawBoot, passphrase, "PRIVATE KEY"} {
				if bytes.Contains(stored, []byte(s)) {
					t.Errorf("the store contains %q", s)
				}
			}
		})
	}
}

func TestPartialPassExitsSeven(t *testing.T) {
	w := newWorld(t)
	cut := fake.Response{Stdout: testutil.Stream{Facts: testutil.DebianFacts("web-07"), NoFooter: true}.Bytes(), ExitStatus: 1}
	w.addTarget("web-07", cut)
	w.must(cli.ExitOK, "init")
	stdout, stderr := w.must(cli.ExitPartial, "discover", "-f", w.targets)
	contains(t, "partial discover", stdout, "partial")
	contains(t, "partial stderr", stderr, "partial: web-07: wire stream")
}

func TestNoStore(t *testing.T) {
	w := newWorld(t)
	_, stderr := w.must(cli.ExitError, "target", "list")
	contains(t, "no store", stderr, "no store at", "lemano init")
}

// TestDetailedExitcode runs discover --detailed-exitcode against the real
// engine: 8 after a written generation, 0 when nothing changed, and a
// failure's own code when the pass fails.
func TestDetailedExitcode(t *testing.T) {
	w := newWorld(t)
	facts := testutil.DebianFacts("web-07")
	w.addTarget("web-07", ok(facts), ok(facts))
	w.must(cli.ExitOK, "init")

	// The first pass writes generation 0.
	w.must(cli.ExitChanged, "discover", "-f", w.targets, "--detailed-exitcode")
	// Nothing changed: no generation.
	w.must(cli.ExitOK, "discover", "-f", w.targets, "--detailed-exitcode")
	// A changed fact writes generation 1; without the flag the same pass
	// exits 0.
	w.host("web-07", ok(testutil.DebianFacts("web-07-renamed")), ok(testutil.DebianFacts("web-07-again")))
	w.must(cli.ExitChanged, "discover", "-f", w.targets, "--detailed-exitcode")
	w.must(cli.ExitOK, "discover", "-f", w.targets)
	// A failed pass keeps its own code.
	w.fake.Add("web-07", fake.Host{OpenErr: &connector.UnreachableError{Address: "10.0.0.7:22", Err: errors.New("no route to host")}})
	w.must(cli.ExitConnection, "discover", "-f", w.targets, "--detailed-exitcode")
}
