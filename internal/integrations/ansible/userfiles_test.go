// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/targets"
)

func TestConvertUserFiles(t *testing.T) {
	for _, tc := range []struct {
		name string
		val  any
		want *v1alpha1.UserFiles
	}{
		{"not set", nil, nil},
		{"users only", map[string]any{"users": []any{"alice", "bob"}}, &v1alpha1.UserFiles{Users: []string{"alice", "bob"}, Preset: true}},
		{"preset off and paths", map[string]any{"users": []any{"alice"}, "preset": false, "paths": []any{".config/app/*.conf"}},
			&v1alpha1.UserFiles{Users: []string{"alice"}, Preset: false, Paths: []string{".config/app/*.conf"}}},
		{"preset on", map[string]any{"users": []any{"alice"}, "preset": true}, &v1alpha1.UserFiles{Users: []string{"alice"}, Preset: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vals := map[string]any{}
			if tc.val != nil {
				vals[UserFilesVar] = tc.val
			}
			res := mustConvert(t, evaluated(vals))
			if len(res.Hosts) != 1 {
				t.Fatalf("skipped = %+v", res.Skipped)
			}
			got := res.Hosts[0].UserFiles
			if (got == nil) != (tc.want == nil) || got != nil && (!slices.Equal(got.Users, tc.want.Users) ||
				got.Preset != tc.want.Preset || !slices.Equal(got.Paths, tc.want.Paths)) {
				t.Errorf("UserFiles = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestConvertUserFilesInvalid(t *testing.T) {
	for _, tc := range []struct {
		name string
		val  any
		want string
	}{
		{"text", "alice", UserFilesVar + " is not a mapping"},
		{"a list", []any{"alice"}, UserFilesVar + " is not a mapping"},
		{"unknown key", map[string]any{"users": []any{"alice"}, "pathes": []any{"x"}}, "has a key other than"},
		{"no users", map[string]any{"preset": false}, UserFilesVar + ".users must name at least one user"},
		{"empty users", map[string]any{"users": []any{}}, UserFilesVar + ".users must name at least one user"},
		{"users a text", map[string]any{"users": "alice"}, UserFilesVar + ".users must be a list of texts"},
		{"user a number", map[string]any{"users": []any{float64(7)}}, UserFilesVar + ".users must be a list of texts"},
		{"paths a text", map[string]any{"users": []any{"alice"}, "paths": ".bashrc"}, UserFilesVar + ".paths must be a list of texts"},
		{"preset a text", map[string]any{"users": []any{"alice"}, "preset": "no"}, UserFilesVar + ".preset must be true or false"},
		{"bad user name", map[string]any{"users": []any{"-alice"}}, UserFilesVar + " is not valid"},
		{"bad path", map[string]any{"users": []any{"alice"}, "paths": []any{"../etc/passwd"}}, UserFilesVar + " is not valid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := mustConvert(t, evaluated(map[string]any{UserFilesVar: tc.val}))
			s := skipOf(res, "h")
			if len(res.Hosts) != 0 || s.Kind != SkipFailed || !strings.Contains(s.Reason, tc.want) {
				t.Fatalf("hosts = %+v, skipped = %+v; want a skip with %q", res.Hosts, res.Skipped, tc.want)
			}
			// The report names the host and the variable, never the value.
			for _, secret := range []string{"../etc/passwd", "-alice", "pathes"} {
				if strings.Contains(s.Reason, secret) {
					t.Errorf("the reason repeats the value %q: %s", secret, s.Reason)
				}
			}
		})
	}
}

func TestUserFilesTemplateInASavedOutput(t *testing.T) {
	// A saved output has not been evaluated: a template in it is not read.
	for _, val := range []any{
		"{{ users }}",
		map[string]any{"users": []any{"{{ admin }}"}},
		map[string]any{"users": []any{"alice"}, "paths": []any{"{{ p }}"}},
	} {
		inv := &Inventory{Hosts: map[string]map[string]any{"h": {UserFilesVar: val}}, Groups: map[string]Group{}}
		res := mustConvert(t, inv)
		if s := skipOf(res, "h"); len(res.Hosts) != 0 || s.Kind != SkipFailed || !strings.Contains(s.Reason, "template") {
			t.Errorf("value %v: hosts = %+v, skipped = %+v", val, res.Hosts, res.Skipped)
		}
	}
	// The variable written out plainly is read from a saved output.
	inv := &Inventory{Hosts: map[string]map[string]any{"h": {UserFilesVar: map[string]any{"users": []any{"alice"}}}}, Groups: map[string]Group{}}
	if h := hostByName(mustConvert(t, inv), "h"); h == nil || h.UserFiles == nil || !slices.Equal(h.UserFiles.Users, []string{"alice"}) {
		t.Errorf("a saved output's variable was not read: %+v", h)
	}
}

func TestEvaluationAsksForUserFiles(t *testing.T) {
	args := strings.Join(evalArgs(Query{}), " ")
	if !strings.Contains(args, "'"+UserFilesVar+"': "+UserFilesVar+" | default(none)") {
		t.Errorf("the evaluation does not ask for %s:\n%s", UserFilesVar, args)
	}
}

func TestRenderWritesUserFiles(t *testing.T) {
	plain, err := renderHost(&Host{Name: "h", Inventory: "h", Address: "h"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain, "discovery") {
		t.Errorf("a host without user files has a discovery section:\n%s", plain)
	}
	h := &Host{Name: "h", Inventory: "h", Address: "h",
		UserFiles: &v1alpha1.UserFiles{Users: []string{"alice", "bob"}, Preset: false, Paths: []string{".config/app/*.conf"}}}
	text, err := renderHost(h)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := targets.Parse("import.yaml", []byte(GeneratedMarker+"\n---\n"+text))
	if err != nil || len(parsed) != 1 {
		t.Fatalf("the document does not read back: %v\n%s", err, text)
	}
	uf := parsed[0].Discovery.UserFiles
	if !slices.Equal(uf.Users, []string{"alice", "bob"}) || !uf.NoPreset || !slices.Equal(uf.Paths, []string{".config/app/*.conf"}) {
		t.Errorf("user files read back as %+v\n%s", uf, text)
	}
	if !readsBack(h, parsed[0]) {
		t.Error("readsBack refuses the target written for the host")
	}
	// A target that lost them, or holds others, is not what was meant.
	for name, uf := range map[string]*v1alpha1.UserFiles{
		"other users":  {Users: []string{"alice"}, Preset: false, Paths: []string{".config/app/*.conf"}},
		"other preset": {Users: []string{"alice", "bob"}, Preset: true, Paths: []string{".config/app/*.conf"}},
		"other paths":  {Users: []string{"alice", "bob"}, Preset: false},
		"none":         nil,
	} {
		other := *h
		other.UserFiles = uf
		if readsBack(&other, parsed[0]) {
			t.Errorf("readsBack accepts a target with %s", name)
		}
	}
}

func TestImportWritesUserFiles(t *testing.T) {
	h := Host{Name: "h", Inventory: "h", Address: "h", UserFiles: &v1alpha1.UserFiles{Users: []string{"alice"}, Preset: true}}
	m, err := Merge(nil, []Host{h}, "inventory", time.Unix(1700000000, 0), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(m.Content), "userFiles:") || !strings.Contains(string(m.Content), "- alice") {
		t.Errorf("the file does not carry the user files:\n%s", m.Content)
	}
	// A changed variable is an update of the host's document.
	h.UserFiles.Users = []string{"alice", "bob"}
	m2, err := Merge(m.Content, []Host{h}, "inventory", time.Unix(1700000000, 0), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !m2.Changed || !slices.Equal(m2.Updated, []string{"h"}) {
		t.Errorf("a changed variable is not an update: %+v", m2)
	}
}

func TestUserFilesSettings(t *testing.T) {
	if UserFilesSettings(nil) != nil {
		t.Error("no user files, some settings")
	}
	got := UserFilesSettings(&v1alpha1.UserFiles{Users: []string{"alice"}, Preset: true})
	if _, set := got["preset"]; set || got["paths"] != nil {
		t.Errorf("defaults are written: %v", got)
	}
	got = UserFilesSettings(&v1alpha1.UserFiles{Users: []string{"alice"}, Preset: false, Paths: []string{".x"}})
	if got["preset"] != false || !slices.Equal(got["paths"].([]string), []string{".x"}) {
		t.Errorf("settings = %v", got)
	}
}
