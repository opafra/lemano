// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package testutil

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"sync"
	"time"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/wire"
)

// PassPlaceholder stands for the pass ID in a recorded stream. The
// connector returned by [WithPassIDs] replaces it with the ID of the pass
// that runs the script.
const PassPlaceholder = "pass-placeholder"

// PackageFilesMarker is a name only the package files script holds (its
// function that sends the listing).
const PackageFilesMarker = "lemano_pf_send"

// Fact is one fact of a recorded stream.
type Fact struct{ Name, Value string }

// Values of a typical Debian 12 host. MachineAppID and BootAppID are
// application-specific IDs (version 4 UUIDs) as systemd-id128 -a prints
// them.
const (
	MachineAppID = "3d50e939-717c-4e54-89bc-a853ca72aff7"
	BootAppID    = "f86f9427-a8d5-4407-9139-35992e511fcb"
)

// DebianFacts returns the facts of a Debian 12 host named hostname.
func DebianFacts(hostname string) []Fact {
	return []Fact{
		{discovery.FactMachineAppID, MachineAppID},
		{discovery.FactHostname, hostname},
		{discovery.FactOSID, "debian"},
		{discovery.FactOSVersionID, "12"},
		{discovery.FactOSIDLike, ""},
		{discovery.FactOSPrettyName, "Debian GNU/Linux 12 (bookworm)"},
		{discovery.FactArch, "x86_64"},
		{discovery.FactKernelRunning, "6.1.0-28-amd64"},
		{discovery.FactKernelInstalled, "6.1.0-27-amd64\n6.1.0-28-amd64"},
		{discovery.FactBootAppID, BootAppID},
		{discovery.FactUptimeSeconds, "1209600"},
		{discovery.FactRebootRequired, "false"},
		{discovery.FactUpdatesPending, "14"},
		{discovery.FactUpdatesSecurity, "3"},
		{discovery.FactVirtualization, "kvm"},
		{discovery.FactCPUs, "4"},
		{discovery.FactMemoryBytes, "8589934592"},
		{discovery.FactSSHPermitRootLogin, "no"},
		{discovery.FactSSHEffective, "permitrootlogin no\npasswordauthentication no"},
	}
}

// SetFact returns facts with name set to value, replacing it or adding it.
func SetFact(facts []Fact, name, value string) []Fact {
	out := make([]Fact, 0, len(facts)+1)
	found := false
	for _, f := range facts {
		if f.Name == name {
			f.Value = value
			found = true
		}
		out = append(out, f)
	}
	if !found {
		out = append(out, Fact{name, value})
	}
	return out
}

// DropFact returns facts without name.
func DropFact(facts []Fact, name string) []Fact {
	out := make([]Fact, 0, len(facts))
	for _, f := range facts {
		if f.Name != name {
			out = append(out, f)
		}
	}
	return out
}

// Object is one object of a recorded stream: its kind, its identity and
// its fields as name and value, in order.
type Object struct {
	Kind, ID string
	Fields   [][2]string
}

// KindError is an E record of a kind.
type KindError struct{ Kind, Scope, Message string }

// Content is the content of one file in a recorded content stream.
type Content struct {
	Path string
	Data []byte
}

// Stream describes a recorded inventory or content stream.
type Stream struct {
	Facts []Fact
	// Errors are fact errors as scope and message.
	Errors [][2]string
	// Objects are written after the facts.
	Objects []Object
	// KindErrors are written after the objects.
	KindErrors []KindError
	// Contents are written as C records, in 48 KiB chunks.
	Contents []Content
	// NoFooter cuts the stream before its footer.
	NoFooter bool
}

// Bytes writes the stream, with PassPlaceholder as its pass ID. It panics
// on a fact that cannot be written, which is a mistake in the test.
func (s Stream) Bytes() []byte {
	var buf bytes.Buffer
	w := wire.NewWriter(&buf)
	start := time.Date(2026, 11, 4, 9, 12, 20, 0, time.UTC)
	must(w.Header(wire.Header{ScriptVersion: discovery.ScriptVersion, PassID: PassPlaceholder, StartedAt: start}))
	for _, f := range s.Facts {
		must(w.Fact(f.Name, []byte(f.Value)))
	}
	for _, e := range s.Errors {
		must(w.Error("fact", e[0], e[1]))
	}
	for _, o := range s.Objects {
		for _, f := range o.Fields {
			must(w.Object(o.Kind, o.ID, f[0], []byte(f[1])))
		}
	}
	for _, e := range s.KindErrors {
		must(w.Error(e.Kind, e.Scope, e.Message))
	}
	for _, c := range s.Contents {
		for i := 0; i*wire.MaxChunkBytes < len(c.Data); i++ {
			end := min((i+1)*wire.MaxChunkBytes, len(c.Data))
			must(w.Chunk(c.Path, i, c.Data[i*wire.MaxChunkBytes:end]))
		}
	}
	if !s.NoFooter {
		must(w.Footer(start.Add(2 * time.Second)))
	}
	return buf.Bytes()
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

// Fingerprint returns a valid SHA-256 host key fingerprint derived from
// seed.
func Fingerprint(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// WithPassIDs wraps a connector so that each script's output has
// PassPlaceholder replaced by the pass ID the script was built for, as a
// real host would print it.
//
// It answers the package files script itself, as a host without a
// package manager would.
func WithPassIDs(c connector.Connector) connector.Connector {
	return passIDConnector{c}
}

type passIDConnector struct{ connector.Connector }

func (c passIDConnector) Open(ctx context.Context, t connector.Target) (connector.Session, error) {
	s, err := c.Connector.Open(ctx, t)
	if err != nil {
		return nil, err
	}
	return &passIDSession{Session: s}, nil
}

type passIDSession struct {
	connector.Session
	mu sync.Mutex
}

func (s *passIDSession) Run(ctx context.Context, req connector.Request) (connector.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := PassPlaceholder
	first, _, _ := strings.Cut(string(req.Script), "\n")
	if v, ok := strings.CutPrefix(first, "LEMANO_PASS_ID="); ok {
		id = v
	}
	var buf bytes.Buffer
	stdout := req.Stdout
	req.Stdout = &buf
	if bytes.Contains(req.Script, []byte(PackageFilesMarker)) {
		// The package files listing: a host without a package manager,
		// unless the test answers it itself.
		out := Stream{Contents: []Content{{Path: "pkgfiles", Data: []byte("T\t1.0\nA\tnone\n")}}}.Bytes()
		if stdout != nil {
			_, _ = stdout.Write(bytes.ReplaceAll(out, []byte(PassPlaceholder), []byte(id)))
		}
		return connector.Result{Privilege: connector.PrivilegeRoot}, nil
	}
	res, err := s.Session.Run(ctx, req)
	if stdout != nil {
		out := bytes.ReplaceAll(buf.Bytes(), []byte(PassPlaceholder), []byte(id))
		if _, werr := stdout.Write(out); werr != nil && err == nil {
			err = werr
		}
	}
	return res, err
}
