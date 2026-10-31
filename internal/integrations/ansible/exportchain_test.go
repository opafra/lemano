// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"fmt"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

// Export selects through the check's chain: what came with the system
// image, what package scripts make and the files of a large unowned folder
// are not exported by default; --all exports them.
func TestExportUsesTheChain(t *testing.T) {
	const boot = 1_757_275_620
	h := fixtureHost("web1")
	h.Objects.Items = append(h.Objects.Items,
		obj("Package", "grub-pc", map[string]any{"version": "2.12", "manual": true, "firstInstalled": float64(boot - 86400)}),
		obj("Package", "docker-ce", map[string]any{"version": "27.0", "manual": true, "firstInstalled": float64(boot + 3600)}),
		file("/etc/default/grub", "0644", "none", false),
		obj("Package", "keyboard-configuration", map[string]any{"version": "1.2", "installedWithSystem": true}),
		file("/etc/default/keyboard", "0644", "none", false))
	for i := range 12 {
		h.Objects.Items = append(h.Objects.Items, file(fmt.Sprintf("/etc/appdata/f%02d", i), "0644", "none", false))
	}
	h.Contents["/etc/default/grub"] = v1alpha1.FileContent{Data: []byte("GRUB_TIMEOUT=5\n")}
	h.Contents["/etc/default/keyboard"] = v1alpha1.FileContent{Data: []byte("XKBLAYOUT=fr\n")}
	rules, err := BuiltinExplainRules()
	if err != nil {
		t.Fatal(err)
	}
	h.Explain = Explain{Rules: rules, Image: true, TimesRead: true, FirstBoot: boot, BirthTimes: true,
		ImageFiles: map[string]bool{"/etc/default/grub": true}}

	p := mustExport(t, ExportOptions{}, h)
	pkgs := string(p.Files["roles/packages/defaults/main.yml"])
	if strings.Contains(pkgs, "grub-pc") || !strings.Contains(pkgs, "docker-ce") {
		t.Errorf("packages:\n%s", pkgs)
	}
	for name, b := range p.Files {
		for _, s := range []string{"GRUB_TIMEOUT", "XKBLAYOUT", "/etc/appdata/f00"} {
			if strings.Contains(string(b), s) && name != "README.md" {
				t.Errorf("%s holds %q: explained objects are exported", name, s)
			}
		}
	}
	if readme := string(p.Files["README.md"]); !strings.Contains(readme, "File//etc/appdata: a folder of 12 files owned by no package: copy or deploy it by hand") {
		t.Errorf("README lacks the folder to copy by hand:\n%s", readme)
	}

	all := mustExport(t, ExportOptions{All: true}, h)
	if pkgs := string(all.Files["roles/packages/defaults/main.yml"]); !strings.Contains(pkgs, "grub-pc") {
		t.Errorf("--all: packages:\n%s", pkgs)
	}
	found := false
	for _, b := range all.Files {
		found = found || strings.Contains(string(b), "GRUB_TIMEOUT")
	}
	if !found {
		t.Error("--all does not export the image file")
	}
}
