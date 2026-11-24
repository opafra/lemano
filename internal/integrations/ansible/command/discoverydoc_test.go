// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/targets"
)

// fullDiscovery is a stored discovery spec with every setting set to a
// value that is not the default.
func fullDiscovery() *v1alpha1.DiscoverySpec {
	return &v1alpha1.DiscoverySpec{
		Interval:             "30m0s",
		PackageCheckInterval: "12h0m0s",
		IncludePaths:         []string{"/opt/app"},
		ExcludePaths:         []string{"/var/cache"},
		ContentExcludePaths:  []string{"/etc/app/secret.conf"},
		AcceptNotRead:        []v1alpha1.AcceptNotRead{{Reason: "unsafeFolder", Paths: []string{"/etc/dokploy"}}},
		ContentLimit:         4096,
		AddedFileLimit:       2048,
		AddedFileCount:       77,
		UserFiles:            &v1alpha1.UserFiles{Users: []string{"alice"}, Preset: false, Paths: []string{".config/app"}},
	}
}

// loadTemporary writes the temporary target file for a stored target and
// loads it as the engine does.
func loadTemporary(t *testing.T, d *v1alpha1.DiscoverySpec, userFiles map[string]any) (map[string]any, targets.Target) {
	t.Helper()
	conn := map[string]any{"type": "ssh", "host": "web-07.example.com"}
	doc := targetDoc("web-07", nil, conn, d, userFiles)
	dir := t.TempDir()
	if err := writeTarget(dir, "web-07", doc); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "web-07.yaml")
	raw, err := os.ReadFile(file) //nolint:gosec // the file this test just wrote
	if err != nil {
		t.Fatal(err)
	}
	got, err := targets.Parse(file, raw)
	if err != nil || len(got) != 1 {
		t.Fatalf("the temporary target file does not load: %v (%d targets)", err, len(got))
	}
	spec, _ := doc["spec"].(map[string]any)
	disc, _ := spec["discovery"].(map[string]any)
	return disc, got[0]
}

// Every setting of the stored discovery spec reaches the temporary target:
// the test fails when a field of the spec is not set in fullDiscovery, or
// is dropped on the way, whatever its name.
func TestTemporaryTargetCarriesEveryDiscoverySetting(t *testing.T) {
	d := fullDiscovery()
	v := reflect.ValueOf(*d)
	for i := range v.NumField() {
		if v.Field(i).IsZero() {
			t.Fatalf("fullDiscovery leaves %s unset: set it, so that the test covers it", v.Type().Field(i).Name)
		}
	}
	disc, loaded := loadTemporary(t, d, nil)
	for i := range v.NumField() {
		name, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ",")
		if name == "" || name == "-" {
			t.Errorf("%s has no JSON name, so it cannot reach a target file", v.Type().Field(i).Name)
			continue
		}
		if _, ok := disc[name]; !ok {
			t.Errorf("the temporary target drops spec.discovery.%s", name)
		}
	}
	// What the engine reads from the loaded file is what was stored.
	want := targets.Discovery{
		Interval: 30 * time.Minute, PackageCheckInterval: 12 * time.Hour,
		IncludePaths: d.IncludePaths, ExcludePaths: d.ExcludePaths, ContentExcludePaths: d.ContentExcludePaths,
		AcceptNotRead:  []targets.AcceptNotRead{{Reason: "unsafeFolder", Paths: []string{"/etc/dokploy"}}},
		ContentLimit:   4096,
		AddedFileLimit: 2048, AddedFileCount: 77,
		UserFiles: targets.UserFiles{Users: []string{"alice"}, NoPreset: true, Paths: []string{".config/app"}},
	}
	if diff := cmp.Diff(want, loaded.Discovery); diff != "" {
		t.Errorf("loaded discovery settings (-stored +loaded):\n%s", diff)
	}
	// The whole document is plain JSON: it is a target file.
	if _, err := json.Marshal(disc); err != nil {
		t.Error(err)
	}
}

// The inventory's user files win over the stored ones; the rest stays.
func TestTemporaryTargetTakesTheInventorysUserFiles(t *testing.T) {
	inv := map[string]any{"users": []string{"bob"}}
	_, loaded := loadTemporary(t, fullDiscovery(), inv)
	if got := loaded.Discovery.UserFiles.Users; !reflect.DeepEqual(got, []string{"bob"}) {
		t.Errorf("user files = %v, want the inventory's bob", got)
	}
	if loaded.Discovery.PackageCheckInterval != 12*time.Hour || len(loaded.Discovery.AcceptNotRead) != 1 {
		t.Errorf("the other settings were lost: %+v", loaded.Discovery)
	}
}

// A target with no discovery settings and no inventory user files gets
// none: the loader's defaults apply.
func TestTemporaryTargetWithoutDiscoverySettings(t *testing.T) {
	doc := targetDoc("web-07", nil, map[string]any{"type": "ssh", "host": "h"}, nil, nil)
	if spec, _ := doc["spec"].(map[string]any); spec["discovery"] != nil {
		t.Errorf("discovery = %v, want none", spec["discovery"])
	}
	// A stored copy with only defaults states no zero content limit.
	if disc := discoveryDoc(&v1alpha1.DiscoverySpec{Interval: "1h0m0s"}, nil); disc["contentLimit"] != nil || disc["interval"] != "1h0m0s" {
		t.Errorf("discovery = %v", disc)
	}
}
