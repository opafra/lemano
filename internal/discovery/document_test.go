// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

func TestFamilyOf(t *testing.T) {
	tests := []struct {
		name   string
		id     string
		idLike string
		want   Family
	}{
		{"Debian 12", "debian", "", FamilyDebian},
		{"Ubuntu 24.04", "ubuntu", "debian", FamilyDebian},
		{"Linux Mint", "linuxmint", "ubuntu debian", FamilyDebian},
		{"Rocky Linux 9", "rocky", "rhel centos fedora", FamilyRHEL},
		{"AlmaLinux 9", "almalinux", "rhel centos fedora", FamilyRHEL},
		{"CentOS Stream 9", "centos", "rhel fedora", FamilyRHEL},
		{"RHEL 9", "rhel", "fedora", FamilyRHEL},
		{"Fedora", "fedora", "", FamilyRHEL},
		{"openSUSE", "opensuse-leap", "suse opensuse", FamilyUnknown},
		{"Alpine", "alpine", "", FamilyUnknown},
		{"Arch", "arch", "", FamilyUnknown},
		{"no os-release keys", "linux", "", FamilyUnknown},
		{"upper case", "Debian", "", FamilyDebian},
		{"substring is not a match", "debianish", "notrhel", FamilyUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := FamilyOf(tt.id, strings.Fields(tt.idLike)); got != tt.want {
				t.Errorf("FamilyOf(%q, %q) = %s, want %s", tt.id, tt.idLike, got, tt.want)
			}
		})
	}
}

func TestCountedAndVolatileFacts(t *testing.T) {
	for _, name := range VolatileFacts() {
		if !IsVolatile(name) {
			t.Errorf("IsVolatile(%s) = false", name)
		}
	}
	for _, name := range CountedFacts() {
		if IsVolatile(name) {
			t.Errorf("counted fact %s is volatile", name)
		}
	}
	up := int64(42)
	f := Facts{
		MachineAppID: "m", HostKeySHA256: "k", Hostname: "h",
		OS:     &OS{ID: "debian", IDLike: []string{}, PrettyName: "Debian"},
		Family: FamilyDebian, Arch: "x86_64", Kernel: &Kernel{Running: "6.1"},
		BootAppID: "b", UptimeSeconds: &up,
		Containers: &Containers{Engine: "docker", Running: 3, Images: []string{"a:1"}, Volumes: 2, Networks: 4},
	}
	got := f.Counted()
	want := f
	want.BootAppID = ""
	want.UptimeSeconds = nil
	want.Containers = nil
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Counted() mismatch (-want +got):\n%s", diff)
	}
	got.OS.ID = "changed"
	if f.OS.ID != "debian" {
		t.Error("Counted() shares the OS with the original")
	}
}

// compileSchema loads schemas/discovery-document.json.
func compileSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	b, err := fs.ReadFile(os.DirFS(filepath.Join("..", "..", "schemas")), "discovery-document.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	if err := c.AddResource("discovery-document.json", doc); err != nil {
		t.Fatal(err)
	}
	sch, err := c.Compile("discovery-document.json")
	if err != nil {
		t.Fatal(err)
	}
	return sch
}

// validateDocument checks a document against the schema.
func validateDocument(t *testing.T, sch *jsonschema.Schema, d *Document) error {
	t.Helper()
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return sch.Validate(inst)
}

func TestSchemaRejects(t *testing.T) {
	sch := compileSchema(t)
	tests := []struct {
		name   string
		mutate func(d *Document)
	}{
		{"raw machine ID", func(d *Document) { d.Facts.MachineAppID = "00112233445566778899aabbccddeeff" }},
		{"non-v4 machine ID", func(d *Document) { d.Facts.MachineAppID = "3d50e939-717c-1e54-89bc-a853ca72aff7" }},
		{"bad fingerprint", func(d *Document) { d.Facts.HostKeySHA256 = "MD5:aa:bb" }},
		{"complete with errors", func(d *Document) { d.Errors = []Error{{Kind: "fact", Scope: "x", Message: "y"}} }},
		{"complete without a fact", func(d *Document) { d.Facts.Hostname = "" }},
		{"unknown family", func(d *Document) { d.Facts.Family = "suse" }},
		{"unknown privilege", func(d *Document) { d.Privilege = "admin" }},
		{"empty target", func(d *Document) { d.Target = "" }},
		{"negative uptime", func(d *Document) { n := int64(-1); d.Facts.UptimeSeconds = &n }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := buildFrom(t, debianStream(t, nil), testInput())
			if err := validateDocument(t, sch, d); err != nil {
				t.Fatalf("unchanged document is invalid: %v", err)
			}
			tt.mutate(d)
			if err := validateDocument(t, sch, d); err == nil {
				t.Error("schema accepted the document")
			}
		})
	}
}
