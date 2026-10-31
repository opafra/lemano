// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

func TestBuiltinExplainRules(t *testing.T) {
	rules, err := BuiltinExplainRules()
	if err != nil || len(rules) == 0 {
		t.Fatalf("rules %v, %v", rules, err)
	}
}

func TestParseExplainRulesRefuses(t *testing.T) {
	for name, src := range map[string]string{
		"format":        "format: 2\nrules: []\n",
		"no package":    "format: 1\nrules:\n  - files: [/etc/x]\n",
		"no files":      "format: 1\nrules:\n  - package: p\n",
		"relative":      "format: 1\nrules:\n  - package: p\n    files: [etc/x]\n",
		"bad glob":      "format: 1\nrules:\n  - package: p\n    files: ['/etc/[x']\n",
		"unknown field": "format: 1\nrules:\n  - package: p\n    host: web1\n    files: [/etc/x]\n",
	} {
		if _, err := ParseExplainRules([]byte(src)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestLoadExplainRules(t *testing.T) {
	dir := t.TempDir()
	if r, err := LoadExplainRules(filepath.Join(dir, "none")); err != nil || r != nil {
		t.Errorf("missing folder: %v %v", r, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mine.yaml"), []byte("format: 1\nrules:\n  - package: myagent\n    files: [/etc/myagent/state-*]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := LoadExplainRules(dir)
	if err != nil || len(r) != 1 || r[0].Package != "myagent" {
		t.Errorf("rules %+v, %v", r, err)
	}
}

// The chain for a file no package owns: a rule of an installed package
// explains it; a rule of a package that is not installed does not; a file
// next to the files of one package is listed, with that package named;
// next to the files of several, without.
func TestExplainChain(t *testing.T) {
	unowned := func(p string) v1alpha1.ObjectItem {
		return obj("File", p, map[string]any{"type": "file", "ownership": "none"})
	}
	owned := func(p, owner string) v1alpha1.ObjectItem {
		return obj("File", p, map[string]any{"type": "file", "ownership": "package", "packageOwner": owner})
	}
	items := []v1alpha1.ObjectItem{
		obj("Package", "console-setup", map[string]any{}),
		obj("Package", "xml-core", map[string]any{}), obj("Package", "locales", map[string]any{}),
		unowned("/etc/xml/catalog"), unowned("/etc/locale.gen"), unowned("/etc/xml/polkitd.xml"),
		unowned("/etc/console-setup/cached_UTF-8_del.kmap.gz"),
		unowned("/etc/apparmor.d/local/usr.bin.man"),
		owned("/etc/nginx/nginx.conf", "nginx"), owned("/etc/nginx/mime.types", "nginx"),
		unowned("/etc/nginx/site.conf"),
		owned("/etc/shared/a", "pkg-a"), owned("/etc/shared/b", "pkg-b"),
		unowned("/etc/shared/c"),
		owned("/etc/both/a", "pkg-a, pkg-b"), unowned("/etc/both/c"),
		obj("ContainerMount", "web/etc/nginx/conf.d", map[string]any{"container": "web", "project": "shop", "source": "/etc/shop/nginx", "destination": "/etc/nginx/conf.d"}),
		unowned("/etc/shop/nginx/site.conf"), unowned("/etc/shop/nginxold/x.conf"),
	}
	rules, err := BuiltinExplainRules()
	if err != nil {
		t.Fatal(err)
	}
	ex := newExplainer(Explain{Rules: rules}, items)
	want := map[string]struct {
		listed bool
		reason string
	}{
		"/etc/console-setup/cached_UTF-8_del.kmap.gz": {false, "made by the scripts of the package console-setup"},
		"/etc/apparmor.d/local/usr.bin.man":           {true, reasonUnowned},
		"/etc/xml/catalog":                            {false, "made by the scripts of the package xml-core"},
		"/etc/locale.gen":                             {false, "made by the scripts of the package locales"},
		"/etc/xml/polkitd.xml":                        {true, reasonUnowned},
		"/etc/nginx/site.conf":                        {true, "owned by no package, added next to the files of the package nginx"},
		"/etc/shared/c":                               {true, reasonUnowned},
		"/etc/both/c":                                 {true, reasonUnowned},
		"/etc/shop/nginx/site.conf":                   {false, "used by the container web (compose project shop)"},
		"/etc/shop/nginxold/x.conf":                   {true, reasonUnowned},
	}
	for i := range items {
		it := &items[i]
		w, ok := want[it.ID]
		if !ok {
			continue
		}
		listed, reason := meaningfulAt(it, nil, ex)
		if listed != w.listed || reason != w.reason {
			t.Errorf("%s: %v %q, want %v %q", it.ID, listed, reason, w.listed, w.reason)
		}
	}
	// The folder rule still sees a file added next to a package's files
	// as owned by no package.
	if !strings.HasPrefix(want["/etc/nginx/site.conf"].reason, reasonUnowned) {
		t.Error("the added file's reason does not start with the unowned reason")
	}
}
