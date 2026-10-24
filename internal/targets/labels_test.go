// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package targets

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/schemas"
)

func TestDerivedLabels(t *testing.T) {
	tests := []struct {
		name  string
		facts discovery.Facts
		want  map[string]string
	}{
		{
			name: "debian",
			facts: discovery.Facts{
				OS: &discovery.OS{ID: "debian", VersionID: "12"}, Family: discovery.FamilyDebian, Arch: "x86_64",
			},
			want: map[string]string{"os": "debian", "os.version": "12", "family": "debian", "arch": "x86_64"},
		},
		{
			name: "ubuntu has a dotted version",
			facts: discovery.Facts{
				OS: &discovery.OS{ID: "ubuntu", IDLike: []string{"debian"}, VersionID: "24.04"}, Family: discovery.FamilyDebian, Arch: "aarch64",
			},
			want: map[string]string{"os": "ubuntu", "os.version": "24.04", "family": "debian", "arch": "aarch64"},
		},
		{
			name: "rocky",
			facts: discovery.Facts{
				OS: &discovery.OS{ID: "rocky", IDLike: []string{"rhel", "centos", "fedora"}, VersionID: "9.4"}, Family: discovery.FamilyRHEL, Arch: "x86_64",
			},
			want: map[string]string{"os": "rocky", "os.version": "9.4", "family": "rhel", "arch": "x86_64"},
		},
		{
			name:  "an unknown family is still a label",
			facts: discovery.Facts{OS: &discovery.OS{ID: "alpine", VersionID: "3.20.1"}, Family: discovery.FamilyUnknown, Arch: "x86_64"},
			want:  map[string]string{"os": "alpine", "os.version": "3.20.1", "family": "unknown", "arch": "x86_64"},
		},
		{
			name:  "facts that were not read give no label",
			facts: discovery.Facts{Family: discovery.FamilyUnknown},
			want:  map[string]string{"family": "unknown"},
		},
		{
			name:  "a rolling release has no version",
			facts: discovery.Facts{OS: &discovery.OS{ID: "arch"}, Family: discovery.FamilyUnknown, Arch: "x86_64"},
			want:  map[string]string{"os": "arch", "family": "unknown", "arch": "x86_64"},
		},
		{
			name:  "a value that cannot be a label value is dropped",
			facts: discovery.Facts{OS: &discovery.OS{ID: "weird os", VersionID: "12 (bookworm)"}, Arch: strings.Repeat("x", 64)},
			want:  map[string]string{},
		},
		{name: "nothing", facts: discovery.Facts{}, want: map[string]string{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, DerivedLabels(tc.facts)); diff != "" {
				t.Errorf("DerivedLabels (-want +got):\n%s", diff)
			}
		})
	}
}

func TestMergeLabels(t *testing.T) {
	declared := map[string]string{"env": "prod", "os": "typo"}
	derived := map[string]string{"os": "debian", "arch": "x86_64"}
	got := MergeLabels(declared, derived)
	want := map[string]string{"env": "prod", "os": "debian", "arch": "x86_64"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("MergeLabels (-want +got):\n%s", diff)
	}
	if declared["os"] != "typo" || len(derived) != 2 {
		t.Error("MergeLabels changed its inputs")
	}
	if diff := cmp.Diff(derived, MergeLabels(nil, derived)); diff != "" {
		t.Errorf("MergeLabels(nil, derived) (-want +got):\n%s", diff)
	}
	if got := MergeLabels(declared, nil); len(got) != 2 {
		t.Errorf("MergeLabels(declared, nil) = %v", got)
	}
}

func TestParseSelector(t *testing.T) {
	tests := []struct {
		in      string
		want    string // canonical form
		wantErr string
	}{
		{in: "", want: ""},
		{in: "   ", want: ""},
		{in: "env=prod", want: "env=prod"},
		{in: "role=web,env=prod", want: "env=prod,role=web"},
		{in: " role = web , env = prod ", want: "env=prod,role=web"},
		{in: "env==prod", want: "env=prod"},
		{in: "env=prod,env=prod", want: "env=prod"},
		{in: "os.version=24.04", want: "os.version=24.04"},
		{in: "country=NO", want: "country=NO"},
		{in: "empty=", want: "empty="},
		{in: "env", wantErr: "is not key=value"},
		{in: "env=prod,", wantErr: "empty requirement"},
		{in: ",env=prod", wantErr: "empty requirement"},
		{in: "env=prod,,role=web", wantErr: "empty requirement"},
		{in: "=prod", wantErr: "is not a label name"},
		{in: "env!=prod", wantErr: "is not a label name"},
		{in: "env in (a,b)", wantErr: "is not key=value"},
		{in: "-env=prod", wantErr: "is not a label name"},
		{in: "env=-prod", wantErr: "is not a label value"},
		{in: "env=a b", wantErr: "is not a label value"},
		{in: "env=" + strings.Repeat("x", 64), wantErr: "is not a label value"},
		{in: "env=prod,env=staging", wantErr: "both"},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			sel, err := ParseSelector(tc.in)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("ParseSelector(%q) error = %v, want one containing %q", tc.in, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseSelector(%q): %v", tc.in, err)
			}
			if got := sel.String(); got != tc.want {
				t.Errorf("String() = %q, want %q", got, tc.want)
			}
			if sel.Empty() != (tc.want == "") {
				t.Errorf("Empty() = %v for %q", sel.Empty(), tc.in)
			}
			// The canonical form parses back to itself.
			again, err := ParseSelector(sel.String())
			if err != nil || again.String() != sel.String() {
				t.Errorf("canonical form %q does not round-trip: %v, %v", sel.String(), again, err)
			}
		})
	}
}

func TestSelectorMatches(t *testing.T) {
	labels := map[string]string{"env": "prod", "role": "web", "country": "NO", "empty": "", "os": "debian", "os.version": "12"}
	tests := []struct {
		selector string
		want     bool
	}{
		{"", true},
		{"env=prod", true},
		{"env=prod,role=web", true},
		{"env=prod,role=db", false},
		{"env=staging", false},
		{"missing=x", false},
		{"country=NO", true},
		{"country=no", false},
		{"empty=", true},
		{"missing=", false},
		{"os=debian,os.version=12", true},
		{"os=debian,os.version=13", false},
		{"env=prod,role=web,site=ams", false},
	}
	for _, tc := range tests {
		sel, err := ParseSelector(tc.selector)
		if err != nil {
			t.Fatalf("ParseSelector(%q): %v", tc.selector, err)
		}
		if got := sel.Matches(labels); got != tc.want {
			t.Errorf("%q matches = %v, want %v", tc.selector, got, tc.want)
		}
	}
	var zero Selector
	if !zero.Matches(nil) {
		t.Error("the zero Selector must select everything, including a target without labels")
	}
	sel, _ := ParseSelector("env=prod")
	if sel.Matches(nil) {
		t.Error("a selector must not match a target without labels")
	}
}

// The label syntax is written twice, in the schema for files and in Go for
// selectors and derived labels. This keeps the two the same.
func TestLabelSyntaxMatchesSchema(t *testing.T) {
	raw, err := schemas.FS.ReadFile("target.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties struct {
			Metadata struct {
				Properties struct {
					Labels struct {
						Properties        map[string]json.RawMessage `json:"properties"`
						PatternProperties map[string]json.RawMessage `json:"patternProperties"`
					} `json:"labels"`
				} `json:"properties"`
			} `json:"metadata"`
		} `json:"properties"`
		Defs struct {
			LabelValue struct {
				MaxLength int    `json:"maxLength"`
				Pattern   string `json:"pattern"`
			} `json:"labelValue"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	labels := schema.Properties.Metadata.Properties.Labels
	if len(labels.PatternProperties) != 1 {
		t.Fatalf("labels has %d patternProperties, want 1", len(labels.PatternProperties))
	}
	valueRule := schema.Defs.LabelValue
	if valueRule.MaxLength != maxLabelLength {
		t.Errorf("the schema's label value length limit is %d, Go's is %d", valueRule.MaxLength, maxLabelLength)
	}
	var nameRE *regexp.Regexp
	for pattern := range labels.PatternProperties {
		nameRE = regexp.MustCompile(pattern)
	}
	valueRE := regexp.MustCompile(valueRule.Pattern)

	corpus := []string{
		"", "a", "A", "0", "-", "_", ".", "a-", "-a", "a.", ".a", "a_b", "a-b", "a.b", "a..b", "a b", "a/b", "a=b", "a,b", "é", "aé",
		"1.10", "NO", "os.version", "x", strings.Repeat("a", 63), strings.Repeat("a", 64), "a\n", "\na", "a\tb", "a:b",
	}
	for _, s := range corpus {
		if got, want := validLabelName(s), nameRE.MatchString(s); got != want {
			t.Errorf("validLabelName(%q) = %v, the schema says %v", s, got, want)
		}
		if got, want := validLabelValue(s), valueRE.MatchString(s) && len(s) <= maxLabelLength; got != want {
			t.Errorf("validLabelValue(%q) = %v, the schema says %v", s, got, want)
		}
	}

	var inSchema []string
	for name := range labels.Properties {
		inSchema = append(inSchema, name)
	}
	slices.Sort(inSchema)
	reserved := []string{LabelOS, LabelOSVersion, LabelFamily, LabelArch}
	slices.Sort(reserved)
	if diff := cmp.Diff(reserved, inSchema); diff != "" {
		t.Errorf("reserved label names in the schema (-Go +schema):\n%s", diff)
	}
}
