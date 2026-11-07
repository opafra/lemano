// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/client"
	"github.com/opafra/lemano/internal/integrations/ansible"
)

// exportFake is a store whose target web1 holds a package and two files,
// one of them a secret.
type exportFake struct {
	checkFake
	asked v1alpha1.ContentMode
}

func (f *exportFake) GetTarget(_ context.Context, _ v1alpha1.GetTargetRequest) (*v1alpha1.Target, error) {
	return &v1alpha1.Target{}, nil
}

func (f *exportFake) GetObjects(_ context.Context, req v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error) {
	file := func(p, mode string) v1alpha1.ObjectItem {
		return v1alpha1.ObjectItem{Kind: "File", ID: p, Status: map[string]any{"type": "file", "owner": "root", "group": "root",
			"mode": mode, "ownership": "none"}}
	}
	return &v1alpha1.ObjectList{Target: req.Name, Generation: 3, Items: []v1alpha1.ObjectItem{
		file("/etc/app.conf", "0644"), file("/etc/app.secret", "0600"),
		{Kind: "Package", ID: "htop", Status: map[string]any{"manual": true, "origin": "repo"}},
	}}, nil
}

func (f *exportFake) GetContents(_ context.Context, req v1alpha1.ContentsRequest) (*v1alpha1.Contents, error) {
	f.asked = req.Content
	out := &v1alpha1.Contents{Target: req.Name, Generation: 3, Files: map[string]v1alpha1.FileContent{
		"/etc/app.conf":   {Data: []byte("a=1\n")},
		"/etc/app.secret": {Reason: v1alpha1.ContentNotShownRestricted},
	}}
	if req.Content == v1alpha1.ContentAll {
		out.Files["/etc/app.secret"] = v1alpha1.FileContent{Data: []byte("token=s3cr3t\n")}
	}
	return out, nil
}

func exportApp(f *exportFake, hosts ...string) (*app, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	return &app{opts: Options{
		Stdout: &out, Stderr: &errOut,
		NewClient: func() (client.Interface, error) { return f, nil },
		ReadInventory: func(context.Context, ansible.Query, string, string) (*ansible.Result, error) {
			r := &ansible.Result{}
			for _, h := range hosts {
				r.Hosts = append(r.Hosts, ansible.Host{Name: h, Inventory: h, Address: "10.0.0.1"})
			}
			return r, nil
		},
		ReadPassword: func(string) ([]byte, error) { return []byte("pw"), nil },
	}}, &out, &errOut
}

func TestExportWritesTheProject(t *testing.T) {
	f := &exportFake{}
	a, out, _ := exportApp(f, "web1")
	dir := filepath.Join(t.TempDir(), "project")
	if err := a.runExport(t.Context(), exportFlags{out: dir, output: outputTable}); err != nil {
		t.Fatalf("export: %v", err)
	}
	if f.asked != v1alpha1.ContentSafe {
		t.Errorf("content asked = %q, want safe without --with-secrets", f.asked)
	}
	for _, n := range []string{"site.yml", "inventory.yml", "README.md", "roles/files/files/etc/app.conf", "roles/packages/tasks/main.yml"} {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}
	text := out.String()
	for _, s := range []string{"exported 1 host into " + dir, "roles: packages, files", "secrets: 1 file left as variables", "next: ansible-playbook -i"} {
		if !strings.Contains(text, s) {
			t.Errorf("output lacks %q:\n%s", s, text)
		}
	}
}

func TestExportWithSecrets(t *testing.T) {
	f := &exportFake{}
	a, out, _ := exportApp(f, "web1")
	dir := filepath.Join(t.TempDir(), "project")
	if err := a.runExport(t.Context(), exportFlags{out: dir, output: outputTable, withSecrets: true}); err != nil {
		t.Fatalf("export: %v", err)
	}
	if f.asked != v1alpha1.ContentAll {
		t.Errorf("content asked = %q, want all", f.asked)
	}
	hv, err := os.ReadFile(filepath.Join(dir, "host_vars", "web1.yml")) //nolint:gosec // a file of the test's own folder
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(hv, []byte("!vault |")) || bytes.Contains(hv, []byte("s3cr3t")) {
		t.Errorf("host_vars:\n%s", hv)
	}
	if !strings.Contains(out.String(), "secrets: 1 file encrypted with Ansible Vault") {
		t.Errorf("output:\n%s", out)
	}
}

func TestExportRefusesAFolderInUse(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a, _, _ := exportApp(&exportFake{}, "web1")
	if err := a.runExport(t.Context(), exportFlags{out: dir, output: outputTable}); exitCode(err) != ExitUsage {
		t.Errorf("a folder that is not empty gave %v, want a usage error", err)
	}
	if err := a.runExport(t.Context(), exportFlags{output: outputTable}); exitCode(err) != ExitUsage {
		t.Errorf("no --out gave %v, want a usage error", err)
	}
}

// The vault options decrypt the inventory the export reads; the password
// file also encrypts the secrets with --with-secrets.
func TestExportReadsTheInventoryWithTheVaultOptions(t *testing.T) {
	a, _, _ := exportApp(&exportFake{}, "web1")
	var got ansible.Query
	read := a.opts.ReadInventory
	a.opts.ReadInventory = func(ctx context.Context, q ansible.Query, cwd, home string) (*ansible.Result, error) {
		got = q
		return read(ctx, q, cwd, home)
	}
	f := exportFlags{out: filepath.Join(t.TempDir(), "project"), output: outputTable, vaultFile: "pw", vaultIDs: []string{"p@pw"}}
	if err := a.runExport(t.Context(), f); err != nil {
		t.Fatalf("export: %v", err)
	}
	if len(got.VaultPasswordFiles) != 1 || got.VaultPasswordFiles[0] != "pw" || len(got.VaultIDs) != 1 || got.VaultIDs[0] != "p@pw" {
		t.Errorf("the inventory was read with %+v", got)
	}
}

func TestExportHostWithoutTarget(t *testing.T) {
	a, _, errOut := exportApp(&exportFake{}, "web1", "db9")
	dir := filepath.Join(t.TempDir(), "project")
	err := a.runExport(t.Context(), exportFlags{out: dir, output: outputTable})
	if exitCode(err) != ExitPartial {
		t.Errorf("exit %d, want %d", exitCode(err), ExitPartial)
	}
	if !strings.Contains(errOut.String(), "db9 not exported: no target; run lemano ansible discover first") {
		t.Errorf("stderr:\n%s", errOut)
	}
}

func TestVaultPasswordFile(t *testing.T) {
	a, _, _ := exportApp(&exportFake{})
	p := filepath.Join(t.TempDir(), "pw")
	if err := os.WriteFile(p, []byte("hunter2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := a.vaultPassword(p)
	if err != nil || string(got) != "hunter2" {
		t.Errorf("vaultPassword = %q, %v", got, err)
	}
	asks := 0
	a.opts.ReadPassword = func(string) ([]byte, error) {
		asks++
		return []byte(strconv.Itoa(asks)), nil
	}
	if _, err := a.vaultPassword(""); exitCode(err) != ExitUsage {
		t.Errorf("passwords that differ gave %v", err)
	}
}

func TestHeldBackNamesOnlyThePresentCategories(t *testing.T) {
	sv := func(roles ...string) []ansible.SecretVar {
		var out []ansible.SecretVar
		for _, r := range roles {
			out = append(out, ansible.SecretVar{Role: r})
		}
		return out
	}
	for _, c := range []struct {
		in   []ansible.SecretVar
		want string
	}{
		{sv("files"), ""},
		{sv("firewall"), ", including firewall configuration"},
		{sv("ssh_server"), ", including SSH configuration"},
		{sv("firewall", "files", "ssh_server"), ", including firewall and SSH configuration"},
	} {
		if got := heldBack(c.in); got != c.want {
			t.Errorf("heldBack = %q, want %q", got, c.want)
		}
	}
}
