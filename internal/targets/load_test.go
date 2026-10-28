// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package targets

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/opafra/lemano/internal/connector"
)

// ignoreDir ignores the folder a target remembers of its file: the tests
// load files from places of their own.
var ignoreDir = cmpopts.IgnoreFields(Connector{}, "ReferenceDir")

func abs(t *testing.T, path ...string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join(path...))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func names(ts []Target) []string {
	var out []string
	for _, t := range ts {
		out = append(out, t.Name)
	}
	return out
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadFile(t *testing.T) {
	got, err := Load(context.Background(), filepath.Join("testdata", "valid", "web-07.yaml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := []Target{{
		Name:   "web-07",
		Labels: map[string]string{"env": "prod", "client": "acme", "role": "web", "site": "ams"},
		Connector: Connector{
			Type: "ssh", Host: "10.0.4.17", Port: 2222, User: "deploy",
			// Relative to the file's directory, not the working directory.
			Credential: "file:" + abs(t, "testdata", "valid", "keys", "web-07"),
			Timeouts:   connector.Timeouts{Connect: 5 * time.Second, Command: 90 * time.Second, Pass: 15 * time.Minute},
		},
		File: filepath.Join("testdata", "valid", "web-07.yaml"), Line: 4,
	}}
	if diff := cmp.Diff(withDefaultDiscovery(want), got, ignoreDir); diff != "" {
		t.Errorf("Load mismatch (-want +got):\n%s", diff)
	}
}

func TestLoadMultiDocumentFile(t *testing.T) {
	got, err := Load(context.Background(), filepath.Join("testdata", "valid", "multi.yaml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if diff := cmp.Diff([]string{"db-01", "db-02"}, names(got)); diff != "" {
		t.Errorf("names (-want +got):\n%s", diff)
	}
	if got[1].Connector.Credential != "env:DB_KEY" || got[1].Labels["role"] != "db" {
		t.Errorf("second target = %+v", got[1])
	}
}

func TestLoadTree(t *testing.T) {
	got, err := Load(context.Background(), filepath.Join("testdata", "tree"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	// Lexical order; the kustomization, the Kubernetes manifests, the Helm
	// values, the text file and the hidden directory are all left alone.
	if diff := cmp.Diff([]string{"db-01", "db-02", "web-07"}, names(got)); diff != "" {
		t.Errorf("names (-want +got):\n%s", diff)
	}
	web := got[2]
	if want := "file:" + abs(t, "testdata", "tree", "targets", "keys", "web-07"); web.Connector.Credential != want {
		t.Errorf("web-07 credential = %q, want %q", web.Connector.Credential, want)
	}
	// country: NO, in a flow mapping, stays the string "NO".
	if diff := cmp.Diff(map[string]string{"env": "prod", "role": "web", "country": "NO"}, web.Labels); diff != "" {
		t.Errorf("web-07 labels (-want +got):\n%s", diff)
	}
	if got[0].Connector.Credential != "env:DB_KEY" || got[1].Connector.Credential != "agent" {
		t.Errorf("credentials = %q, %q", got[0].Connector.Credential, got[1].Connector.Credential)
	}
}

func TestLoadToConnector(t *testing.T) {
	got, err := Load(context.Background(), filepath.Join("testdata", "valid", "web-07.yaml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := connector.Target{
		Name:       "web-07",
		Host:       "10.0.4.17",
		Port:       2222,
		User:       "deploy",
		Credential: "file:" + abs(t, "testdata", "valid", "keys", "web-07"),
		Timeouts:   connector.Timeouts{Connect: 5 * time.Second, Command: 90 * time.Second, Pass: 15 * time.Minute},
		SSHConfig:  true,
	}
	ct := got[0].ToConnector()
	if diff := cmp.Diff(want, ct, cmpopts.IgnoreFields(connector.Target{}, "ReferenceDir")); diff != "" {
		t.Errorf("ToConnector (-want +got):\n%s", diff)
	}
	if err := ct.Validate(); err != nil {
		t.Errorf("the connector rejects a loaded target: %v", err)
	}
	if cred, err := connector.ParseCredential(ct.Credential); err != nil || cred.Kind != connector.CredentialFile {
		t.Errorf("ParseCredential(%q) = %+v, %v", ct.Credential, cred, err)
	}
}

func TestLoadDuplicateNamesAcrossFiles(t *testing.T) {
	got, err := Load(context.Background(), filepath.Join("testdata", "dupes"))
	if err == nil {
		t.Fatalf("Load succeeded with %v", names(got))
	}
	if got != nil {
		t.Errorf("Load returned targets alongside an error")
	}
	var errs Errors
	if !errors.As(err, &errs) || len(errs) != 1 {
		t.Fatalf("want one error, got:\n%v", err)
	}
	a, b := filepath.Join("testdata", "dupes", "a.yaml"), filepath.Join("testdata", "dupes", "b.yaml")
	e := errs[0]
	if e.File != b || e.Line != 4 || e.Path != "metadata.name" || !strings.Contains(e.Message, a+":4") {
		t.Errorf("error = %q, want it in %s at line 4 and naming %s:4", e, b, a)
	}
}

func TestLoadReportsEveryProblemWithFileLineAndField(t *testing.T) {
	_, err := Load(context.Background(), filepath.Join("testdata", "invalid"))
	var errs Errors
	if !errors.As(err, &errs) {
		t.Fatalf("error is %v, want Errors", err)
	}
	dir := filepath.Join("testdata", "invalid")
	want := map[string]wantErr{
		"bad-version.yaml":     {4, 13, "apiVersion", "unsupported version"},
		"missing-host.yaml":    {9, 3, "spec.connector.host", "required field is missing"},
		"syntax.yaml":          {-1, 0, "", "invalid YAML"},
		"unknown-field.yaml":   {12, 5, "spec.connector.hots", "unknown field"},
		"unknown-kind.yaml":    {5, 7, "kind", "unknown kind"},
		"wrong-type-port.yaml": {12, 11, "spec.connector.port", `must be an integer, got "22"`},
	}
	if len(errs) != len(want) {
		t.Fatalf("got %d errors, want %d:\n%v", len(errs), len(want), err)
	}
	var order []string
	for _, e := range errs {
		name := filepath.Base(e.File)
		order = append(order, name)
		w, ok := want[name]
		if !ok || filepath.Dir(e.File) != dir {
			t.Errorf("unexpected error %q", e)
			continue
		}
		lineOK := e.Line == w.line || (w.line < 0 && e.Line > 0)
		if !lineOK || (w.col != 0 && e.Column != w.col) || e.Path != w.path || !strings.Contains(e.Message, w.msg) {
			t.Errorf("error %q, want line %d col %d path %q message containing %q", e, w.line, w.col, w.path, w.msg)
		}
	}
	// Files are read in lexical order, so the report is stable.
	wantOrder := []string{"bad-version.yaml", "missing-host.yaml", "syntax.yaml", "unknown-field.yaml", "unknown-kind.yaml", "wrong-type-port.yaml"}
	if diff := cmp.Diff(wantOrder, order); diff != "" {
		t.Errorf("order of files (-want +got):\n%s", diff)
	}
}

func TestLoadOneBadFileLoadsNothing(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a.yaml"), connDoc())
	write(t, filepath.Join(dir, "b.yaml"), "apiVersion: lemano.dev/v1alpha1\nkind: Nope\n")
	got, err := Load(context.Background(), dir)
	if err == nil || got != nil {
		t.Fatalf("Load = %v, %v; want no targets and an error", got, err)
	}
}

func TestLoadWhatItReads(t *testing.T) {
	dir := t.TempDir()
	other := strings.ReplaceAll(connDoc(), "name: t", "name: other")
	third := strings.ReplaceAll(connDoc(), "name: t", "name: third")
	write(t, filepath.Join(dir, "a.yaml"), connDoc())
	write(t, filepath.Join(dir, "sub", "deeper", "b.YML"), other)
	write(t, filepath.Join(dir, "c.txt"), strings.ReplaceAll(connDoc(), "name: t", "name: text"))
	write(t, filepath.Join(dir, ".git", "d.yaml"), strings.ReplaceAll(connDoc(), "name: t", "name: git"))
	write(t, filepath.Join(dir, "e.yaml.bak"), strings.ReplaceAll(connDoc(), "name: t", "name: backup"))
	write(t, filepath.Join(dir, "a-dir.yaml", "inside.yaml"), third)

	got, err := Load(context.Background(), dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	// A directory named like a YAML file is walked, not read as a file.
	if diff := cmp.Diff([]string{"third", "t", "other"}, names(got)); diff != "" {
		t.Errorf("names (-want +got):\n%s", diff)
	}

	// A file named on its own is read whatever its name.
	got, err = Load(context.Background(), filepath.Join(dir, "c.txt"))
	if err != nil || len(got) != 1 || got[0].Name != "text" {
		t.Errorf("Load(c.txt) = %v, %v", names(got), err)
	}
}

func TestLoadDoesNotFollowSymlinks(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "real", "a.yaml"), connDoc())
	if err := os.Symlink(filepath.Join(dir, "real", "a.yaml"), filepath.Join(dir, "link.yaml")); err != nil {
		t.Skipf("cannot create a symlink here: %v", err)
	}
	if err := os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "linkdir")); err != nil {
		t.Skipf("cannot create a symlink here: %v", err)
	}
	got, err := Load(context.Background(), dir)
	if err != nil {
		t.Fatalf("Load: %v (a followed link would be a duplicate name)", err)
	}
	if diff := cmp.Diff([]string{"t"}, names(got)); diff != "" {
		t.Errorf("names (-want +got):\n%s", diff)
	}
}

func TestLoadEmptyTreeIsNotAnError(t *testing.T) {
	got, err := Load(context.Background(), t.TempDir())
	if err != nil || len(got) != 0 {
		t.Errorf("Load = %v, %v; want no targets and no error", names(got), err)
	}
}

func TestLoadErrors(t *testing.T) {
	t.Run("missing path", func(t *testing.T) {
		_, err := Load(context.Background(), filepath.Join(t.TempDir(), "nope"))
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("error = %v, want one wrapping fs.ErrNotExist", err)
		}
	})
	t.Run("canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := Load(ctx, filepath.Join("testdata", "tree"))
		if !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v, want one wrapping context.Canceled", err)
		}
	})
	t.Run("file too large", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "big.yaml")
		write(t, path, "#"+strings.Repeat("x", MaxFileSize)+"\n")
		_, err := Load(context.Background(), path)
		var errs Errors
		if !errors.As(err, &errs) || len(errs) != 1 || errs[0].File != path || !strings.Contains(errs[0].Message, "file is larger") {
			t.Errorf("error = %v, want one 'file is larger' error for %s", err, path)
		}
	})
}
