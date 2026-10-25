// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/discovery"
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

// kindNormalisers adjust a kind's objects for a fixture: they return
// false to leave an object out, or change its status in place. Kernel
// parameters in a container mostly belong to the Docker host's kernel, so
// only the parameters the image's own files set are kept, without their
// live values.
var kindNormalisers = map[string]func(status map[string]any) bool{
	"Sysctl": func(status map[string]any) bool {
		delete(status, "live")
		_, persisted := status["persisted"]
		return persisted
	},
}

// TestGoldenDocuments reads each golden host with the built-in kinds,
// normalises the discovery document, and compares it with its fixture. A
// change to a script that alters what a host reports shows up here, and in
// review once the fixture is recorded again with -update.
func TestGoldenDocuments(t *testing.T) {
	set, err := kinds.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]labHost{}
	for _, h := range labHosts(t) {
		byName[h.name] = h
	}
	for _, name := range goldenHosts {
		t.Run(name, func(t *testing.T) {
			h, ok := byName[name]
			if !ok {
				t.Skipf("the lab has no host %s", name)
			}
			file := filepath.Join(goldenDir, name+".json")
			if _, err := os.Stat(file); errors.Is(err, fs.ErrNotExist) && !*updateGolden {
				t.Skipf("no golden fixture %s yet; record it with -update", file)
			}
			doc := runInventory(t, h, set)
			var buf bytes.Buffer
			enc := json.NewEncoder(&buf)
			enc.SetEscapeHTML(false)
			enc.SetIndent("", "  ")
			if err := enc.Encode(normaliseDocument(doc, set)); err != nil {
				t.Fatal(err)
			}
			got := buf.Bytes()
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
	return doc
}

// normaliseDocument keeps what a host's image determines: the pass's
// identity and times are dropped, values of the machine running the lab
// are replaced by a placeholder, volatile facts and fields are left out,
// plain content hashes are masked, and each kind's normaliser applies.
// Objects are sorted by kind and identity.
func normaliseDocument(d *discovery.Document, set *kinds.Set) map[string]any {
	f := d.Facts
	facts := map[string]any{
		"machineAppId": placeholder, "hostKeySha256": placeholder,
		"hostname": f.Hostname, "os": f.OS, "family": f.Family, "arch": f.Arch,
		// systemd-detect-virt names the Docker host's virtual machine
		// before the container on some setups.
		"kernel": placeholder, "virtualization": placeholder,
		"cpus": placeholder, "memoryBytes": placeholder,
	}
	if f.SSH != nil {
		facts["ssh"] = f.SSH
	}
	type object struct {
		Kind   string         `json:"kind"`
		ID     string         `json:"id"`
		Status map[string]any `json:"status"`
	}
	objects := []object{}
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
		if norm := kindNormalisers[o.Kind]; norm != nil && !norm(status) {
			continue
		}
		objects = append(objects, object{Kind: o.Kind, ID: o.ID, Status: status})
	}
	slices.SortFunc(objects, func(a, b object) int {
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return map[string]any{
		"format": d.Format, "target": d.Target, "result": d.Result,
		"script": d.Script, "privilege": d.Privilege, "facts": facts,
		"objects": objects, "errors": d.Errors, "coverage": d.Coverage,
	}
}
