// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	gossh "golang.org/x/crypto/ssh"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/dnfhistory"
	"github.com/opafra/lemano/internal/kinds"
)

var updateGolden = flag.Bool("update", false, "record the golden discovery documents of the lab hosts")

// goldenHosts are the hosts whose discovery documents are kept as golden
// fixtures: one per distribution the lab runs for each family.
var goldenHosts = []string{"debian-12", "ubuntu-24-04", "rocky-9"}

// goldenDir holds one fixture per host, <host>.json.
const goldenDir = "testdata/golden"

// placeholder stands for a value that belongs to the machine running the
// lab rather than to the host's image: identities, the kernel and the
// hardware a container shares with its Docker host.
const placeholder = "<varies>"

// dockerDNS is the address of the embedded DNS server that Docker gives a
// container on a network of its own. Docker loads rules for it into the
// container's firewall at every start, with ports it picks at random.
const dockerDNS = "127.0.0.11"

// labKeyPlaceholder stands for the fingerprint of the key the lab makes at
// every start and authorises for the lemano account.
const labKeyPlaceholder = "<lab key>"

// What the fixtures keep, and what they do not, so that the same image
// gives the same document on any machine and at any start of the lab:
//
//   - The pass's identity and times are dropped.
//   - The facts that belong to the machine, not to the image, are masked:
//     the machine ID (a hash of it, one per boot), the pinned host key, the
//     kernel, the virtualization ("wsl" under Docker Desktop, "docker" on a
//     CI runner), the CPUs and the memory.
//   - Volatile facts and fields are left out, as in a generation.
//   - A file's plain content hash is masked: host keys, the machine ID and
//     the files Docker mounts differ at every start. The keyed hashes of
//     sensitive values are kept, made with a fixed key (testSeal).
//   - A kernel parameter's live value belongs to the Docker host's kernel,
//     so only the parameters the image's own files set are kept, with what
//     those files say.
//   - A mount's device, type and options are masked: Docker picks them (the
//     overlay's layers, the volume behind /var).
//   - The firewall rules for Docker's embedded DNS are left out: their
//     ports, and so their identities, change at every start.
//   - A service's run state is masked: whether a unit is running depends on
//     the kernel and on what the container runtime allows, not on the image.
//     Its unit file, load state and the rest are kept.
//   - The order through the module that configfs needs is left out: configfs
//     cannot be mounted in a user namespace, so the mount that orders units
//     after that module starts only when Docker runs as root.
//   - The fingerprint of the lab's own key is masked in the identity of the
//     key's SshAuthorizedKey object, and so is its text.
//   - The size of the files Docker mounts into a container (hosts,
//     resolv.conf, hostname) is left out: it follows the network's
//     addresses. So is the size of the private host keys, which depends on
//     the numbers drawn when they are made at the first boot.
//
// Objects are sorted by kind and identity, one to a line, so that a script
// change shows in review as the objects it moved.

// configfsModule is the unit that loads the module configfs needs.
const configfsModule = "modprobe@configfs.service"

// kindNormalisers adjust one object of a kind for a fixture: they change
// its identity or status in place, and return false to leave the object
// out.
var kindNormalisers = map[string]func(o *fixtureObject, labKey string) bool{
	// Install time and version depend on when the image was built.
	"Package": func(o *fixtureObject, _ string) bool {
		for _, field := range []string{"firstInstalled", "version"} {
			if _, ok := o.Status[field]; ok {
				o.Status[field] = placeholder
			}
		}
		return true
	},
	"Sysctl": func(o *fixtureObject, _ string) bool {
		delete(o.Status, "live")
		_, persisted := o.Status["persisted"]
		return persisted
	},
	"Mount": func(o *fixtureObject, _ string) bool {
		if _, ok := o.Status["live"]; ok {
			o.Status["live"] = map[string]any{"device": placeholder, "fstype": placeholder, "options": placeholder}
		}
		return true
	},
	"FirewallRule": func(o *fixtureObject, _ string) bool {
		expression, _ := o.Status["expression"].(string)
		return !strings.Contains(expression, dockerDNS)
	},
	"Service": func(o *fixtureObject, _ string) bool {
		if _, ok := o.Status["activeState"]; ok {
			o.Status["activeState"] = placeholder
		}
		for _, field := range []string{"after", "before"} {
			units, ok := o.Status[field].([]any)
			if !ok {
				continue
			}
			units = slices.DeleteFunc(slices.Clone(units), func(u any) bool { return u == configfsModule })
			if len(units) == 0 {
				delete(o.Status, field)
			} else {
				o.Status[field] = units
			}
		}
		return true
	},
	"SshAuthorizedKey": func(o *fixtureObject, labKey string) bool {
		o.ID = strings.ReplaceAll(o.ID, labKey, labKeyPlaceholder)
		if strings.Contains(o.ID, labKeyPlaceholder) {
			o.Status["key"] = labKeyPlaceholder
		}
		return true
	},
	"File": func(o *fixtureObject, _ string) bool {
		switch {
		case o.ID == "/etc/hosts", o.ID == "/etc/resolv.conf", o.ID == "/etc/hostname":
			delete(o.Status, "size")
		case strings.HasPrefix(o.ID, "/etc/ssh/ssh_host_") && strings.HasSuffix(o.ID, "_key"):
			// A private host key, made at the first boot: its size
			// depends on the numbers drawn.
			delete(o.Status, "size")
		}
		return true
	},
}

// fixtureObject is one object as a fixture keeps it.
type fixtureObject struct {
	Kind   string         `json:"kind"`
	ID     string         `json:"id"`
	Status map[string]any `json:"status"`
}

// TestGoldenDocuments reads each golden host with the built-in kinds,
// normalises the discovery document, and compares it with its fixture. A
// change to a script that alters what a host reports shows up here, and in
// review once the fixture is recorded again with -update.
//
// The fixtures describe a host as the lab leaves it at start. A test that
// changes a host puts it back, so they hold after the other suites too.
func TestGoldenDocuments(t *testing.T) {
	set, err := kinds.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]labHost{}
	for _, h := range labHosts(t) {
		byName[h.name] = h
	}
	labKey := labKeyFingerprint(t)
	for _, name := range goldenHosts {
		t.Run(name, func(t *testing.T) {
			h, ok := byName[name]
			if !ok {
				t.Skipf("the lab has no host %s", name)
			}
			file := filepath.Join(goldenDir, name+".json")
			if _, err := os.Stat(file); errors.Is(err, fs.ErrNotExist) && !*updateGolden {
				t.Fatalf("no golden fixture %s: record it with -update", file)
			}
			doc := runInventory(t, h, set)
			got, err := encodeFixture(normaliseDocument(doc, set, labKey))
			if err != nil {
				t.Fatal(err)
			}
			if *updateGolden {
				if err := os.MkdirAll(goldenDir, 0o750); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, got, 0o644); err != nil { //nolint:gosec // a fixture checked into the repository
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(file) //nolint:gosec // a fixture of the repository
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(string(want), string(got)); diff != "" {
				t.Errorf("%s differs from its golden fixture (-want +got):\n%s", name, diff)
			}
		})
	}
}

// runInventory runs the inventory script of a pass, with every built-in
// kind, and builds its discovery document.
func runInventory(t *testing.T, h labHost, set *kinds.Set) *discovery.Document {
	t.Helper()
	s := openSession(t, newConnector(t, knownHostsPath(t), true), h)
	passID := "pass-golden-" + h.name
	var steps []discovery.Step
	for _, k := range set.All() {
		steps = append(steps, discovery.Step{Kind: k.Name, Script: k.ReadScript})
	}
	script, err := discovery.InventoryScript(discovery.InventoryOptions{PassID: passID, Helpers: set.Helpers(), Steps: steps})
	if err != nil {
		t.Fatal(err)
	}
	var stream bytes.Buffer
	res, err := s.Run(t.Context(), connector.Request{Script: script, Sudo: connector.SudoIfPermitted, Stdout: &stream, Timeout: 3 * time.Minute})
	if err != nil {
		t.Fatalf("run the inventory script on %s: %v", h.name, err)
	}
	doc, err := discovery.Build(t.Context(), &stream, discovery.Input{
		Target: h.name, PassID: passID, Privilege: discovery.Privilege(res.Privilege),
		HostKeySHA256: s.HostKey().Fingerprint, EndedAt: time.Now(), Kinds: set, Ran: set.Names(), Seal: testSeal,
	})
	if err != nil {
		t.Fatalf("build the discovery document of %s: %v", h.name, err)
	}
	if discovery.NeedsDnfHistory(doc) {
		// On the RHEL family the engine reads manual from dnf's history,
		// fetched on the same session; the fixture shows the result.
		script, err := discovery.DataScript(passID, set.Helpers(), 0, discovery.DnfHistoryPaths)
		if err != nil {
			t.Fatal(err)
		}
		var data bytes.Buffer
		if _, err := s.Run(t.Context(), connector.Request{Script: script, Sudo: connector.SudoIfPermitted, Stdout: &data, Timeout: time.Minute}); err != nil {
			t.Fatalf("run the data script on %s: %v", h.name, err)
		}
		got, err := discovery.ReadData(t.Context(), &data, passID, discovery.DnfHistoryPaths, 256<<20)
		if err != nil || !got.Whole {
			t.Fatalf("read dnf's history from %s: %v", h.name, err)
		}
		for _, e := range got.Errors {
			if e.Scope != discovery.DnfHistoryWAL || e.Message != discovery.DataNotFound {
				t.Fatalf("read dnf's history from %s: %+v", h.name, e)
			}
		}
		hist, err := dnfhistory.Open(t.Context(), got.Files[discovery.DnfHistoryPath], got.Files[discovery.DnfHistoryWAL])
		if err != nil {
			t.Fatalf("open dnf's history of %s: %v", h.name, err)
		}
		discovery.ApplyDnfHistory(doc, hist, "")
	}
	return doc
}

// fixture is a normalised document: its fields in the order a fixture
// writes them, and its objects.
type fixture struct {
	fields  map[string]any
	objects []fixtureObject
}

// normaliseDocument keeps what a host's image determines, as the comment
// above says.
func normaliseDocument(d *discovery.Document, set *kinds.Set, labKey string) fixture {
	f := d.Facts
	facts := map[string]any{
		"machineAppId": placeholder, "hostKeySha256": placeholder,
		"hostname": f.Hostname, "os": f.OS, "family": f.Family, "arch": f.Arch,
		"kernel": placeholder, "virtualization": placeholder,
		"cpus": placeholder, "memoryBytes": placeholder,
	}
	if f.SSH != nil {
		facts["ssh"] = f.SSH
	}
	objects := []fixtureObject{}
	for _, o := range d.Objects {
		status := map[string]any{}
		k, _ := set.Get(o.Kind)
		for name, v := range o.Status {
			if k != nil && slices.Contains(k.Volatile, name) {
				continue
			}
			if name == "sha256" {
				v = "<sha256>"
			}
			status[name] = v
		}
		obj := fixtureObject{Kind: o.Kind, ID: o.ID, Status: status}
		if norm := kindNormalisers[o.Kind]; norm != nil && !norm(&obj, labKey) {
			continue
		}
		objects = append(objects, obj)
	}
	slices.SortFunc(objects, func(a, b fixtureObject) int {
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	// hostKernel gaps depend on how the lab runs, not on the host's image.
	errs := slices.DeleteFunc(slices.Clone(d.Errors), func(e discovery.Error) bool {
		return e.Reason == discovery.ReasonHostKernel
	})
	// The engine records a pass's errors by kind, scope and message; the
	// host's own order depends on its file system.
	slices.SortStableFunc(errs, func(a, b discovery.Error) int {
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		if c := strings.Compare(a.Scope, b.Scope); c != 0 {
			return c
		}
		return strings.Compare(a.Message, b.Message)
	})
	return fixture{
		fields: map[string]any{
			"format": d.Format, "target": d.Target, "result": d.Result,
			"script": d.Script, "privilege": d.Privilege, "facts": facts,
			"errors": errs, "coverage": d.Coverage,
		},
		objects: objects,
	}
}

// encodeFixture writes a fixture as JSON: the fields indented, in
// alphabetical order, then the objects, each on a line of its own.
func encodeFixture(fx fixture) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("{\n")
	names := make([]string, 0, len(fx.fields))
	for name := range fx.fields {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		v, err := marshal(fx.fields[name], "  ")
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "  %q: %s,\n", name, v)
	}
	b.WriteString("  \"objects\": [\n")
	for i, o := range fx.objects {
		line, err := marshal(o, "")
		if err != nil {
			return nil, err
		}
		b.WriteString("    ")
		b.Write(line)
		if i < len(fx.objects)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	b.WriteString("  ]\n}\n")
	return b.Bytes(), nil
}

// marshal writes v as JSON without escaping HTML characters: compact when
// prefix is empty, else indented with the prefix on every line after the
// first.
func marshal(v any, prefix string) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if prefix != "" {
		enc.SetIndent(prefix, "  ")
	}
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// labKeyFingerprint returns the SHA-256 fingerprint, in OpenSSH's form, of
// the public key the lab authorises for the lemano account.
func labKeyFingerprint(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(stateDir(t), "id_ed25519.pub"))
	if err != nil {
		t.Fatalf("read the lab's public key: %v", err)
	}
	key, _, _, _, err := gossh.ParseAuthorizedKey(data)
	if err != nil {
		t.Fatalf("parse the lab's public key: %v", err)
	}
	return gossh.FingerprintSHA256(key)
}
