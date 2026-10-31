// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/client"
	"github.com/opafra/lemano/internal/integrations/ansible"
)

// endFake holds two files: one every user can read, whose content differs
// from the role's, and one only some users can read.
type endFake struct{ checkFake }

func (f *endFake) GetObjects(_ context.Context, req v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error) {
	st := func(mode string) map[string]any { return map[string]any{"type": "file", "mode": mode} }
	return &v1alpha1.ObjectList{Target: req.Name, Generation: 3, Items: []v1alpha1.ObjectItem{
		{Kind: "File", ID: "/etc/app.conf", Status: st("0644")},
		{Kind: "File", ID: "/etc/motd", Status: st("0600")},
	}}, nil
}

func (f *endFake) GetContents(_ context.Context, req v1alpha1.ContentsRequest) (*v1alpha1.Contents, error) {
	held := map[string]string{"/etc/app.conf": "listen 9090\n", "/etc/motd": "Hello\n"}
	out := &v1alpha1.Contents{Target: req.Name, Files: map[string]v1alpha1.FileContent{}}
	for _, p := range req.Paths {
		if p == "/etc/motd" && req.Content == v1alpha1.ContentSafe {
			out.Files[p] = v1alpha1.FileContent{Reason: v1alpha1.ContentNotShownRestricted}
			continue
		}
		out.Files[p] = v1alpha1.FileContent{Data: []byte(held[p])}
	}
	return out, nil
}

var testKey = []byte("0123456789abcdef0123456789abcdef")

// endReport runs check-results end on a native run's results, with the
// key the plugin hands back (none when key is nil).
func endReport(t *testing.T, key []byte, format string) (out, hexKey string) {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "roles", "app", "files"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "roles", "app", "files", "app.conf"), []byte("listen 8080\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	place := filepath.Join(root, "roles", "app", "tasks", "main.yml")
	if key != nil {
		hexKey = hex.EncodeToString(key)
	}
	req := CheckRequest{
		Hosts: []RecordHost{{Host: "web1", Tasks: []ansible.TaskResult{
			{Name: "Write the config", Action: "ansible.builtin.copy", Role: "app", Changed: true, Path: place + ":3",
				Args: map[string]string{"src": "app.conf", "dest": "/etc/app.conf"}},
			{Name: "Write the motd", Action: "ansible.builtin.copy", Role: "app", Changed: true, Path: place + ":9",
				Args:        map[string]string{"dest": "/etc/motd", "mode": "0644"},
				ContentHMAC: ansible.ContentHMAC(testKey, []byte("Hello\n"))},
		}}},
		Playbooks:  []string{filepath.Join(root, "site.yml")},
		ContentKey: hexKey,
	}
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	a := &app{opts: Options{Stdin: bytes.NewReader(b), Stdout: &buf, Stderr: &bytes.Buffer{},
		NewClient: func() (client.Interface, error) { return &endFake{}, nil }}}
	cmd := a.checkResultsCommand()
	cmd.SetArgs([]string{"end", "-o", format})
	cmd.SetOut(&buf)
	cmd.SetContext(context.Background())
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	return buf.String(), hexKey
}

func endObjects(t *testing.T, out string) map[string]ansible.CheckedObject {
	t.Helper()
	var r CheckReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	objs := map[string]ansible.CheckedObject{}
	for _, o := range r.Hosts[0].Objects {
		objs[o.ID] = o
	}
	return objs
}

// With the run's key, the native comparison gives the content lines of
// lemano ansible check: the diff of a file every user can read, and
// nothing for a hidden file whose content did not change.
func TestCheckResultsEndWithKey(t *testing.T) {
	out, hexKey := endReport(t, testKey, "json")
	objs := endObjects(t, out)
	conf, motd := objs["File//etc/app.conf"], objs["File//etc/motd"]
	if !strings.Contains(conf.Diff, "-listen 8080") || !strings.Contains(conf.Diff, "+listen 9090") ||
		conf.ContentChanged == nil || !*conf.ContentChanged {
		t.Errorf("config: %+v", conf)
	}
	if motd.ContentChanged == nil || *motd.ContentChanged || motd.NotShown != "" || motd.Diff != "" {
		t.Errorf("motd: %+v", motd)
	}
	if strings.Contains(out, hexKey) || strings.Contains(out, string(testKey)) {
		t.Errorf("the key is in the output:\n%s", out)
	}
	text, _ := endReport(t, testKey, "")
	if strings.Contains(text, "content changed") || strings.Contains(text, "not compared") || !strings.Contains(text, "+listen 9090") {
		t.Errorf("text:\n%s", text)
	}
	if strings.Contains(text, hexKey) {
		t.Errorf("the key is in the text:\n%s", text)
	}
}

// Without a key the hidden file's content is not compared, and nothing
// else changes.
func TestCheckResultsEndWithoutKey(t *testing.T) {
	out, _ := endReport(t, nil, "json")
	objs := endObjects(t, out)
	motd, conf := objs["File//etc/motd"], objs["File//etc/app.conf"]
	if motd.ContentChanged != nil || !strings.HasPrefix(motd.NotShown, "content not compared (not shown: ") {
		t.Errorf("motd: %+v", motd)
	}
	if !strings.Contains(conf.Diff, "+listen 9090") {
		t.Errorf("config: %+v", conf)
	}
}

// A key that is not valid hex is ignored, as no key.
func TestCheckResultsEndBadKey(t *testing.T) {
	if decodeContentKey("not hex") != nil || decodeContentKey("") != nil {
		t.Error("a bad key was decoded")
	}
}
