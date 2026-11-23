// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/internal/wire"
)

const testPass = "pass-00000000-0000-7000-8000-000000000001"

var (
	testStart = time.Date(2026, 11, 4, 9, 12, 20, 0, time.UTC)
	testEnd   = testStart.Add(9 * time.Second)
)

func testFingerprint() string {
	sum := sha256.Sum256([]byte("a host key"))
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

func testInput() Input {
	return Input{Target: "web-07", PassID: testPass, Privilege: PrivilegeRoot, HostKeySHA256: testFingerprint(), Seal: testSeal}
}

// testSeal stands for the store's keyed hash of a sensitive value: an
// HMAC-SHA-256 under a fixed key, in the stored form.
func testSeal(value []byte) string {
	m := hmac.New(sha256.New, []byte("a test hash key"))
	m.Write(value)
	return "hmac-sha256:" + hex.EncodeToString(m.Sum(nil))
}

type fact struct{ name, value string }

func debianFacts() []fact {
	return []fact{
		{FactMachineAppID, "3d50e939-717c-4e54-89bc-a853ca72aff7"},
		{FactHostname, "web-07"},
		{FactOSID, "debian"},
		{FactOSVersionID, "12"},
		{FactOSIDLike, ""},
		{FactOSPrettyName, "Debian GNU/Linux 12 (bookworm)"},
		{FactArch, "x86_64"},
		{FactKernelRunning, "6.1.0-28-amd64"},
		{FactKernelInstalled, "6.1.0-28-amd64\n6.1.0-27-amd64"},
		{FactBootAppID, "f86f9427-a8d5-4407-9139-35992e511fcb"},
		{FactUptimeSeconds, "1209600"},
		{FactRebootRequired, "false"},
		{FactUpdatesPending, "14"},
		{FactUpdatesSecurity, "unknown"},
		{FactVirtualization, "kvm"},
		{FactCPUs, "4"},
		{FactMemoryBytes, "8589934592"},
		{FactSSHPermitRootLogin, "no"},
		{FactSSHEffective, "permitrootlogin no\npasswordauthentication no"},
	}
}

// streamSpec describes a stream for writeStream.
type streamSpec struct {
	passID   string
	facts    []fact
	errs     [][2]string // scope, message of fact errors
	raw      []string    // extra lines, written uncounted before the footer
	noFooter bool
}

func writeStream(t *testing.T, s streamSpec) []byte {
	t.Helper()
	if s.passID == "" {
		s.passID = testPass
	}
	var buf bytes.Buffer
	w := wire.NewWriter(&buf)
	if err := w.Header(wire.Header{ScriptVersion: ScriptVersion, PassID: s.passID, StartedAt: testStart}); err != nil {
		t.Fatal(err)
	}
	for _, f := range s.facts {
		if err := w.Fact(f.name, []byte(f.value)); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range s.errs {
		if err := w.Error("fact", e[0], e[1]); err != nil {
			t.Fatal(err)
		}
	}
	for _, l := range s.raw {
		if err := w.Raw(l); err != nil {
			t.Fatal(err)
		}
	}
	if !s.noFooter {
		if err := w.Footer(testEnd); err != nil {
			t.Fatal(err)
		}
	}
	return buf.Bytes()
}

// debianStream returns a complete Debian 12 stream, with the facts
// changed by edit when it is not nil.
func debianStream(t *testing.T, edit func([]fact) []fact) []byte {
	t.Helper()
	facts := debianFacts()
	if edit != nil {
		facts = edit(facts)
	}
	return writeStream(t, streamSpec{facts: facts})
}

func buildFrom(t *testing.T, stream []byte, in Input) *Document {
	t.Helper()
	d, err := Build(context.Background(), bytes.NewReader(stream), in)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	return d
}

func replaceFact(name string, with ...fact) func([]fact) []fact {
	return func(facts []fact) []fact {
		var out []fact
		for _, f := range facts {
			if f.name == name {
				out = append(out, with...)
				continue
			}
			out = append(out, f)
		}
		return out
	}
}

func debianDocument() *Document {
	up, pending, cpus, mem := int64(1209600), int64(14), int64(4), int64(8589934592)
	reboot := false
	end := testEnd
	return &Document{
		Format:     Format,
		PassID:     testPass,
		Target:     "web-07",
		StartedAt:  testStart,
		FinishedAt: &end,
		Result:     ResultComplete,
		Script:     Script{Wire: wire.Version, Version: ScriptVersion},
		Privilege:  PrivilegeRoot,
		Facts: Facts{
			MachineAppID:   "3d50e939-717c-4e54-89bc-a853ca72aff7",
			HostKeySHA256:  testFingerprint(),
			Hostname:       "web-07",
			OS:             &OS{ID: "debian", IDLike: []string{}, VersionID: "12", PrettyName: "Debian GNU/Linux 12 (bookworm)"},
			Family:         FamilyDebian,
			Arch:           "x86_64",
			Kernel:         &Kernel{Running: "6.1.0-28-amd64", Installed: []string{"6.1.0-27-amd64", "6.1.0-28-amd64"}},
			BootAppID:      "f86f9427-a8d5-4407-9139-35992e511fcb",
			UptimeSeconds:  &up,
			RebootRequired: &reboot,
			Updates:        &Updates{Pending: &pending},
			Virtualization: "kvm",
			CPUs:           &cpus,
			MemoryBytes:    &mem,
			SSH: &SSH{PermitRootLogin: "no", Effective: map[string][]string{
				"permitrootlogin": {"no"}, "passwordauthentication": {"no"},
			}},
		},
		Objects: []Object{},
		Errors:  []Error{},
	}
}

func TestBuild(t *testing.T) {
	sch := compileSchema(t)
	tests := []struct {
		name   string
		stream func(t *testing.T) []byte
		in     func(in Input) Input
		want   func(d *Document)
	}{
		{
			name:   "complete Debian pass",
			stream: func(t *testing.T) []byte { return debianStream(t, nil) },
			want:   func(*Document) {},
		},
		{
			name: "Ubuntu",
			stream: func(t *testing.T) []byte {
				return debianStream(t, func(f []fact) []fact {
					f = replaceFact(FactOSID, fact{FactOSID, "ubuntu"})(f)
					f = replaceFact(FactOSVersionID, fact{FactOSVersionID, "24.04"})(f)
					f = replaceFact(FactOSIDLike, fact{FactOSIDLike, "debian"})(f)
					return replaceFact(FactOSPrettyName, fact{FactOSPrettyName, "Ubuntu 24.04.1 LTS"})(f)
				})
			},
			want: func(d *Document) {
				d.Facts.OS = &OS{ID: "ubuntu", IDLike: []string{"debian"}, VersionID: "24.04", PrettyName: "Ubuntu 24.04.1 LTS"}
			},
		},
		{
			name: "Rocky Linux as a user",
			stream: func(t *testing.T) []byte {
				return debianStream(t, func(f []fact) []fact {
					f = replaceFact(FactOSID, fact{FactOSID, "rocky"})(f)
					f = replaceFact(FactOSVersionID, fact{FactOSVersionID, "9.4"})(f)
					f = replaceFact(FactOSIDLike, fact{FactOSIDLike, "rhel centos fedora"})(f)
					return replaceFact(FactOSPrettyName, fact{FactOSPrettyName, "Rocky Linux 9.4 (Blue Onyx)"})(f)
				})
			},
			in: func(in Input) Input { in.Privilege = PrivilegeUser; return in },
			want: func(d *Document) {
				d.Privilege = PrivilegeUser
				d.Facts.OS = &OS{ID: "rocky", IDLike: []string{"rhel", "centos", "fedora"}, VersionID: "9.4", PrettyName: "Rocky Linux 9.4 (Blue Onyx)"}
				d.Facts.Family = FamilyRHEL
			},
		},
		{
			name: "raw IDs are converted",
			stream: func(t *testing.T) []byte {
				return debianStream(t, func(f []fact) []fact {
					f = replaceFact(FactMachineAppID, fact{wireMachineIDRaw, "00112233445566778899aabbccddeeff"})(f)
					return replaceFact(FactBootAppID, fact{wireBootIDRaw, "01234567-89ab-cdef-0123-456789abcdef"})(f)
				})
			},
			// The vectors' values: the same IDs as the Debian stream.
			want: func(*Document) {},
		},
		{
			name: "IDs in plain hexadecimal",
			stream: func(t *testing.T) []byte {
				return debianStream(t, func(f []fact) []fact {
					f = replaceFact(FactMachineAppID, fact{FactMachineAppID, "3d50e939717c4e5489bca853ca72aff7"})(f)
					return replaceFact(FactBootAppID, fact{FactBootAppID, "F86F9427A8D54407913935992E511FCB"})(f)
				})
			},
			want: func(*Document) {},
		},
		{
			name: "unreadable machine ID",
			stream: func(t *testing.T) []byte {
				return writeStream(t, streamSpec{
					facts: replaceFact(FactMachineAppID)(debianFacts()),
					errs:  [][2]string{{FactMachineAppID, "cannot read /etc/machine-id"}},
				})
			},
			want: func(d *Document) {
				d.Result = ResultPartial
				d.Facts.MachineAppID = ""
				d.Errors = []Error{{Kind: "fact", Scope: FactMachineAppID, Message: "cannot read /etc/machine-id"}}
			},
		},
		{
			name: "cut off after the OS facts",
			stream: func(t *testing.T) []byte {
				return writeStream(t, streamSpec{facts: debianFacts()[:6], noFooter: true})
			},
			in: func(in Input) Input { in.EndedAt = testStart.Add(time.Minute); return in },
			want: func(d *Document) {
				ended := testStart.Add(time.Minute)
				d.FinishedAt = &ended
				d.Result = ResultPartial
				f := Facts{MachineAppID: d.Facts.MachineAppID, HostKeySHA256: d.Facts.HostKeySHA256,
					Hostname: d.Facts.Hostname, OS: d.Facts.OS, Family: d.Facts.Family}
				d.Facts = f
				d.Errors = nil
				for _, name := range requiredFacts()[6:] {
					d.Errors = append(d.Errors, Error{Kind: "fact", Scope: name, Message: "not reported"})
				}
				d.Errors = append(d.Errors, Error{Kind: "wire", Scope: "stream", Message: wire.ErrTruncated.Error()})
			},
		},
		{
			name: "os-release defaults",
			stream: func(t *testing.T) []byte {
				return debianStream(t, func(f []fact) []fact {
					f = replaceFact(FactOSID, fact{FactOSID, ""})(f)
					f = replaceFact(FactOSVersionID, fact{FactOSVersionID, ""})(f)
					return replaceFact(FactOSPrettyName, fact{FactOSPrettyName, ""})(f)
				})
			},
			want: func(d *Document) {
				d.Facts.OS = &OS{ID: "linux", IDLike: []string{}, PrettyName: "Linux"}
				d.Facts.Family = FamilyUnknown
			},
		},
		{
			name: "invalid raw machine ID",
			stream: func(t *testing.T) []byte {
				return debianStream(t, replaceFact(FactMachineAppID, fact{wireMachineIDRaw, "uninitialized"}))
			},
			want: func(d *Document) {
				d.Result = ResultPartial
				d.Facts.MachineAppID = ""
				d.Errors = []Error{{Kind: "fact", Scope: FactMachineAppID, Message: "the raw ID read on the host is not a valid 128-bit ID"}}
			},
		},
		{
			name: "machine ID that is not application-specific",
			stream: func(t *testing.T) []byte {
				return debianStream(t, replaceFact(FactMachineAppID, fact{FactMachineAppID, "00112233445566778899aabbccddeeff"}))
			},
			want: func(d *Document) {
				d.Result = ResultPartial
				d.Facts.MachineAppID = ""
				d.Errors = []Error{{Kind: "fact", Scope: FactMachineAppID, Message: "not an application-specific ID"}}
			},
		},
		{
			name: "fact reported twice",
			stream: func(t *testing.T) []byte {
				return debianStream(t, func(f []fact) []fact { return append(f, fact{FactHostname, "other"}) })
			},
			want: func(d *Document) {
				d.Result = ResultPartial
				d.Errors = []Error{{Kind: "fact", Scope: FactHostname, Message: "reported more than once"}}
			},
		},
		{
			name: "raw and derived machine ID together",
			stream: func(t *testing.T) []byte {
				return debianStream(t, func(f []fact) []fact {
					return append(f, fact{wireMachineIDRaw, "00112233445566778899aabbccddeeff"})
				})
			},
			want: func(d *Document) {
				d.Result = ResultPartial
				d.Errors = []Error{{Kind: "fact", Scope: FactMachineAppID, Message: "reported more than once"}}
			},
		},
		{
			name: "stream of another pass",
			stream: func(t *testing.T) []byte {
				return writeStream(t, streamSpec{passID: "pass-other", facts: debianFacts()})
			},
			want: func(d *Document) {
				d.Result = ResultPartial
				d.Errors = []Error{{Kind: "wire", Scope: "header", Message: "the stream names another pass"}}
			},
		},
		{
			name: "facts of a newer script are ignored",
			stream: func(t *testing.T) []byte {
				return debianStream(t, func(f []fact) []fact { return append(f, fact{"futureFact", "4"}) })
			},
			want: func(*Document) {},
		},
		{
			name: "bad uptime and empty hostname",
			stream: func(t *testing.T) []byte {
				return debianStream(t, func(f []fact) []fact {
					f = replaceFact(FactUptimeSeconds, fact{FactUptimeSeconds, "12.5"})(f)
					return replaceFact(FactHostname, fact{FactHostname, ""})(f)
				})
			},
			want: func(d *Document) {
				d.Result = ResultPartial
				d.Facts.UptimeSeconds = nil
				d.Facts.Hostname = ""
				d.Errors = []Error{
					{Kind: "fact", Scope: FactHostname, Message: "empty"},
					{Kind: "fact", Scope: FactUptimeSeconds, Message: "not a whole number"},
				}
			},
		},
		{
			name: "invalid UTF-8",
			stream: func(t *testing.T) []byte {
				return debianStream(t, replaceFact(FactOSPrettyName, fact{FactOSPrettyName, "Debian \xff"}))
			},
			want: func(d *Document) {
				d.Result = ResultPartial
				d.Facts.OS.PrettyName = "Linux"
				d.Errors = []Error{{Kind: "fact", Scope: FactOSPrettyName, Message: "not valid UTF-8"}}
			},
		},
		{
			name: "a line lost on the way",
			stream: func(t *testing.T) []byte {
				return writeStream(t, streamSpec{facts: debianFacts(), raw: []string{"F\tfutureFact\tNA=="}})
			},
			want: func(d *Document) {
				d.Result = ResultPartial
				d.Errors = []Error{{Kind: "wire", Scope: "line 22", Message: "record counts differ from the footer: F: footer says 19, received 20"}}
			},
		},
		{
			name: "malformed line",
			stream: func(t *testing.T) []byte {
				return writeStream(t, streamSpec{facts: replaceFact(FactUptimeSeconds)(debianFacts()), raw: []string{"F\tuptimeSeconds\t*"}})
			},
			want: func(d *Document) {
				d.Result = ResultPartial
				d.Facts.UptimeSeconds = nil
				d.Errors = []Error{
					{Kind: "wire", Scope: "line 20", Message: "malformed record: fact value is not valid base64"},
					{Kind: "wire", Scope: "line 21", Message: "record counts differ from the footer: F: footer says 18, received 19"},
					{Kind: "fact", Scope: FactUptimeSeconds, Message: "not reported"},
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := testInput()
			if tt.in != nil {
				in = tt.in(in)
			}
			got := buildFrom(t, tt.stream(t), in)
			want := debianDocument()
			tt.want(want)
			// The reasons are tested on their own (TestReasonOf).
			for i := range want.Errors {
				Classify(&want.Errors[i], nil)
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("document mismatch (-want +got):\n%s", diff)
			}
			if err := validateDocument(t, sch, got); err != nil {
				t.Errorf("document does not match the schema: %v", err)
			}
		})
	}
}

func TestBuildSSHEffective(t *testing.T) {
	stream := debianStream(t, replaceFact(FactSSHEffective,
		fact{FactSSHEffective, "port 22\nacceptenv LANG\nacceptenv LC_*\nsubsystem sftp internal-sftp\nforcecommand none\n"}))
	d := buildFrom(t, stream, testInput())
	want := map[string][]string{
		"port": {"22"}, "acceptenv": {"LANG", "LC_*"},
		"subsystem": {"sftp " + testSeal([]byte("internal-sftp"))}, "forcecommand": {"none"},
	}
	if d.Facts.SSH == nil || d.Facts.SSH.PermitRootLogin != "no" || !cmp.Equal(d.Facts.SSH.Effective, want) {
		t.Errorf("ssh = %+v, want permitRootLogin no and effective %v", d.Facts.SSH, want)
	}
	if d.Result != ResultComplete {
		t.Errorf("result = %q, errors %+v", d.Result, d.Errors)
	}
	// The settings are counted: a change of one is a change of the target.
	other := d.Facts
	other.SSH = &SSH{PermitRootLogin: "no", Effective: map[string][]string{"port": {"2222"}}}
	if cmp.Equal(d.Facts.Counted(), other.Counted()) {
		t.Error("a change of an effective setting is not a counted change")
	}

	empty := buildFrom(t, debianStream(t, replaceFact(FactSSHEffective, fact{FactSSHEffective, "\n"})), testInput())
	if empty.Result != ResultPartial {
		t.Errorf("an empty ssh.effective: result = %q, want partial", empty.Result)
	}
}

func TestBuildUpdatesUnavailable(t *testing.T) {
	stream := debianStream(t, func(f []fact) []fact {
		f = replaceFact(FactUpdatesPending, fact{FactUpdatesPending, ReasonNeedsDnf})(f)
		return replaceFact(FactUpdatesSecurity, fact{FactUpdatesSecurity, ReasonNeedsDnf})(f)
	})
	d := buildFrom(t, stream, testInput())
	want := map[string]string{"pending": ReasonNeedsDnf, "security": ReasonNeedsDnf}
	if d.Facts.Updates == nil || !cmp.Equal(d.Facts.Updates.Unavailable, want) ||
		d.Facts.Updates.Pending != nil || d.Facts.Updates.Security != nil {
		t.Errorf("updates = %+v, want the reason %s for both counts and no count", d.Facts.Updates, ReasonNeedsDnf)
	}
	if d.Result != ResultComplete {
		t.Errorf("result = %q, errors %+v", d.Result, d.Errors)
	}
	if err := validateDocument(t, compileSchema(t), d); err != nil {
		t.Errorf("document does not match the schema: %v", err)
	}
	// Unavailable is volatile like the counts: no generation.
	if d.Facts.Counted().Updates != nil {
		t.Error("the updates are counted")
	}
}

func TestBuildNeverKeepsRawIDs(t *testing.T) {
	const rawMachine = "00112233445566778899aabbccddeeff"
	const rawBoot = "01234567-89ab-cdef-0123-456789abcdef"
	stream := debianStream(t, func(f []fact) []fact {
		f = replaceFact(FactMachineAppID, fact{wireMachineIDRaw, rawMachine})(f)
		return replaceFact(FactBootAppID, fact{wireBootIDRaw, rawBoot})(f)
	})
	d := buildFrom(t, stream, testInput())
	out, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{rawMachine, rawBoot, strings.ReplaceAll(rawBoot, "-", ""), "00112233-4455"} {
		if bytes.Contains(bytes.ToLower(out), []byte(raw)) {
			t.Errorf("document contains the raw ID %s", raw)
		}
	}
}

func TestBuildRefuses(t *testing.T) {
	valid := debianStream(t, nil)
	tests := []struct {
		name    string
		stream  []byte
		in      func(in Input) Input
		wantErr error
	}{
		{name: "empty target", stream: valid, in: func(in Input) Input { in.Target = ""; return in }},
		{name: "bad pass ID", stream: valid, in: func(in Input) Input { in.PassID = "pass 1"; return in }},
		{name: "no privilege", stream: valid, in: func(in Input) Input { in.Privilege = ""; return in }},
		{name: "fingerprint without prefix", stream: valid, in: func(in Input) Input {
			in.HostKeySHA256 = strings.TrimPrefix(in.HostKeySHA256, "SHA256:")
			return in
		}},
		{name: "short fingerprint", stream: valid, in: func(in Input) Input { in.HostKeySHA256 = "SHA256:abc"; return in }},
		{name: "empty stream", stream: nil, wantErr: wire.ErrNoHeader},
		{name: "only junk", stream: []byte("sudo: a password is required\n"), wantErr: wire.ErrNoHeader},
		{
			name:    "unsupported wire version",
			stream:  []byte("H\t9\t0.1.0\t" + testPass + "\t2026-11-04T09:12:20Z\n"),
			wantErr: wire.ErrUnsupportedVersion,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := testInput()
			if tt.in != nil {
				in = tt.in(in)
			}
			d, err := Build(context.Background(), bytes.NewReader(tt.stream), in)
			if err == nil {
				t.Fatalf("got a document with result %s, want an error", d.Result)
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Errorf("got %v, want %v", err, tt.wantErr)
			}
		})
	}
}

// cancelOnRead cancels a context once the stream has been read from, so
// the builder sees the cancellation after the header.
type cancelOnRead struct {
	r      io.Reader
	cancel context.CancelFunc
}

func (c *cancelOnRead) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.cancel()
	return n, err
}

func TestBuildStopsWhenContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &cancelOnRead{r: bytes.NewReader(debianStream(t, nil)), cancel: cancel}
	d, err := Build(ctx, r, testInput())
	if err != nil {
		t.Fatal(err)
	}
	if d.Result != ResultPartial {
		t.Errorf("result %s, want partial", d.Result)
	}
	if len(d.Errors) == 0 || d.Errors[0].Scope != "stream" {
		t.Errorf("errors %v, want a stream error first", d.Errors)
	}

	canceled, cancel2 := context.WithCancel(context.Background())
	cancel2()
	if _, err := Build(canceled, bytes.NewReader(debianStream(t, nil)), testInput()); !errors.Is(err, context.Canceled) {
		t.Errorf("before the header: got %v, want context.Canceled", err)
	}
}

// The load average is read as three numbers, shown with the pass and
// never compared.
func TestBuildLoadAverage(t *testing.T) {
	add := func(v string) func([]fact) []fact {
		return func(f []fact) []fact { return append(f, fact{FactLoadAverage, v}) }
	}
	d := buildFrom(t, debianStream(t, add("8.12 6.50 4.00")), testInput())
	if !slices.Equal(d.Facts.LoadAverage, []float64{8.12, 6.5, 4}) {
		t.Errorf("load average = %v", d.Facts.LoadAverage)
	}
	if !IsVolatile(FactLoadAverage) || d.Facts.Counted().LoadAverage != nil || d.Facts.Volatile().LoadAverage == nil {
		t.Error("the load average is not volatile")
	}
	bad := buildFrom(t, debianStream(t, add("8.12 x 4")), testInput())
	if bad.Facts.LoadAverage != nil || len(bad.Errors) == 0 {
		t.Errorf("a malformed load average = %v, errors %v", bad.Facts.LoadAverage, bad.Errors)
	}
}

// The processors a CPU quota allows are a whole number of one or more,
// shown with the pass and never compared.
func TestBuildCPULimit(t *testing.T) {
	add := func(v string) func([]fact) []fact {
		return func(f []fact) []fact { return append(f, fact{FactCPULimit, v}) }
	}
	d := buildFrom(t, debianStream(t, add("2")), testInput())
	if d.Facts.CPULimit == nil || *d.Facts.CPULimit != 2 {
		t.Errorf("cpu limit = %v", d.Facts.CPULimit)
	}
	if !IsVolatile(FactCPULimit) || d.Facts.Counted().CPULimit != nil || d.Facts.Volatile().CPULimit == nil {
		t.Error("the cpu limit is not volatile")
	}
	for _, v := range []string{"0", "-1", "two", "1.5"} {
		bad := buildFrom(t, debianStream(t, add(v)), testInput())
		if bad.Facts.CPULimit != nil || len(bad.Errors) == 0 {
			t.Errorf("cpu limit %q = %v, errors %v", v, bad.Facts.CPULimit, bad.Errors)
		}
	}
}
