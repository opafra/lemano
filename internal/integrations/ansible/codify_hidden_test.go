// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

// hiddenMotd is web1's host with the motd read only by some users, and
// what the store holds of it (read in memory, for the comparison).
func hiddenMotd(root, held string) CodifyHost {
	h := codifyHost(root, "web1", "8080")
	h.Hidden = map[string]v1alpha1.FileContent{"/etc/motd": {Data: []byte(held)}}
	return h
}

func motdFinding(t *testing.T, plan *CodifyPlan) Finding {
	t.Helper()
	for _, f := range plan.Findings {
		if f.ID == "File//etc/motd" {
			return f
		}
	}
	t.Fatalf("no finding for the motd in %+v", plan.Findings)
	return Finding{}
}

// secretLine is a marker no output may carry: the hidden content.
const secretLine = "hunter2-the-hidden-line"

func noSecret(t *testing.T, what, s string) {
	t.Helper()
	if strings.Contains(s, secretLine) {
		t.Errorf("%s carries the hidden content:\n%s", what, s)
	}
}

func codifyWith(t *testing.T, root string, h CodifyHost) (*CodifyPlan, string) {
	t.Helper()
	plan, err := Codify([]CodifyHost{h}, CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")}})
	if err != nil {
		t.Fatal(err)
	}
	return plan, CodifyText(plan, []CodifyHost{h}, []string{"site.yml"})
}

// A file only some users can read, whose content is the one the task
// writes, changed only in its mode: codify says nothing of its content.
func TestCodifyHiddenFileSameContent(t *testing.T) {
	root := codifyProject(t)
	plan, text := codifyWith(t, root, hiddenMotd(root, "Hello\n"))
	f := motdFinding(t, plan)
	if f.NotShown != "" || f.ContentChanged == nil || *f.ContentChanged {
		t.Errorf("finding = %+v, want no notShown and contentChanged false", f)
	}
	for _, s := range []string{"content changed", "content not compared"} {
		if strings.Contains(text, s) {
			t.Errorf("the preview says %q of a file whose content did not change:\n%s", s, text)
		}
	}
	j, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(j), `"contentChanged":false`) || strings.Contains(string(j), "notShown") {
		t.Errorf("json: %s", j)
	}
	if _, ok := plan.Files["roles/app/files/motd"]; ok {
		t.Error("the unchanged motd was replaced")
	}
}

// The same file with other content: changed, and the content is shown
// nowhere.
func TestCodifyHiddenFileDifferentContent(t *testing.T) {
	root := codifyProject(t)
	plan, text := codifyWith(t, root, hiddenMotd(root, "Hello\n"+secretLine+"\n"))
	f := motdFinding(t, plan)
	want := "content changed (not shown: only some users can read the file)"
	if f.NotShown != want || f.ContentChanged == nil || !*f.ContentChanged {
		t.Errorf("finding = %+v, want %q and contentChanged true", f, want)
	}
	if !strings.Contains(text, want) {
		t.Errorf("preview lacks %q:\n%s", want, text)
	}
	j, err := json.Marshal(plan.Findings)
	if err != nil {
		t.Fatal(err)
	}
	noSecret(t, "the preview", text)
	noSecret(t, "the json", string(j))
	noSecret(t, "the patch", Patch(plan))
	for p, fe := range plan.Files {
		noSecret(t, p, string(fe.New))
	}
}

// Without the content the store holds (not read), or for a template whose
// rendered content Ansible did not give, nothing is compared.
func TestCodifyHiddenFileNotCompared(t *testing.T) {
	root := codifyProject(t)
	h := hiddenMotd(root, secretLine)
	h.Hidden = nil
	plan, text := codifyWith(t, root, h)
	f := motdFinding(t, plan)
	want := "content not compared (not shown: only some users can read the file)"
	if f.NotShown != want || f.ContentChanged != nil {
		t.Errorf("finding = %+v, want %q and no contentChanged", f, want)
	}
	if !strings.Contains(text, want) || strings.Contains(text, "content changed") {
		t.Errorf("preview:\n%s", text)
	}

	// The role's side is a template whose content Ansible did not give.
	h = hiddenMotd(root, secretLine)
	h.Tasks[2].Action = "ansible.builtin.template"
	h.Tasks[2].After = ""
	plan, text = codifyWith(t, root, h)
	f = motdFinding(t, plan)
	if f.NotShown != want || f.ContentChanged != nil {
		t.Errorf("template finding = %+v, want %q", f, want)
	}
	noSecret(t, "the preview", text)
	noSecret(t, "the patch", Patch(plan))
}

// A copy of inline content is known by its hash alone.
func TestCodifyHiddenFileInlineContent(t *testing.T) {
	root := codifyProject(t)
	key := []byte("0123456789abcdef0123456789abcdef")
	a, a2 := ContentHMAC(key, []byte("a")), ContentHMAC(key, []byte("a"))
	if a != a2 || a == ContentHMAC(key, []byte("b")) || a == ContentHMAC([]byte("another key of 32 bytes, as random"), []byte("a")) {
		t.Fatal("ContentHMAC is not a keyed hash of its content")
	}
	for _, tc := range []struct {
		name, held string
		key        []byte
		mac        string
		changed    *bool
	}{
		{"same", "Hello\n", key, ContentHMAC(key, []byte("Hello\n")), ptr(false)},
		{"different", "Hello\n" + secretLine + "\n", key, ContentHMAC(key, []byte("Hello\n")), ptr(true)},
		{"no key", "Hello\n", nil, ContentHMAC(key, []byte("Hello\n")), nil},
		{"no hash", "Hello\n", key, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := hiddenMotd(root, tc.held)
			h.ContentKey = tc.key
			h.Tasks[2].Args = map[string]string{"dest": "/etc/motd", "mode": "0644"}
			h.Tasks[2].ContentHMAC = tc.mac
			plan, text := codifyWith(t, root, h)
			f := motdFinding(t, plan)
			if (f.ContentChanged == nil) != (tc.changed == nil) || tc.changed != nil && *f.ContentChanged != *tc.changed {
				t.Errorf("contentChanged = %v, want %v", f.ContentChanged, tc.changed)
			}
			if tc.changed == nil && !strings.Contains(text, "content not compared") {
				t.Errorf("preview lacks \"content not compared\":\n%s", text)
			}
			if got := strings.Contains(text, "content changed"); got != (tc.changed != nil && *tc.changed) {
				t.Errorf("preview says changed = %v:\n%s", got, text)
			}
			j, _ := json.Marshal(plan.Findings)
			for what, s := range map[string]string{"the preview": text, "the json": string(j), "the patch": Patch(plan)} {
				noSecret(t, what, s)
				for _, leak := range []string{string(key), hex.EncodeToString(key), tc.mac} {
					if leak != "" && strings.Contains(s, leak) {
						t.Errorf("%s carries %q", what, leak)
					}
				}
			}
		})
	}
}

// A role file encrypted with Ansible Vault is not compared to the
// server's content.
func TestCodifyHiddenFileVaultedSource(t *testing.T) {
	root := codifyProject(t)
	motd := filepath.Join(root, "roles", "app", "files", "motd")
	if err := os.WriteFile(motd, []byte("$ANSIBLE_VAULT;1.1;AES256\n6162\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	plan, _ := codifyWith(t, root, hiddenMotd(root, "Hello\n"))
	if f := motdFinding(t, plan); f.ContentChanged != nil || !strings.HasPrefix(f.NotShown, "content not compared") {
		t.Errorf("finding = %+v, want not compared", f)
	}
}

func TestAttachContentDiffsHiddenFile(t *testing.T) {
	root := codifyProject(t)
	playbooks := []string{filepath.Join(root, "site.yml")}
	for _, tc := range []struct {
		name, held, notShown string
		changed              *bool
	}{
		{"same", "Hello\n", "", ptr(false)},
		{"different", "Hello\n" + secretLine + "\n", "content changed (not shown: only some users can read the file)", ptr(true)},
		{"unknown", "", "content not compared (not shown: only some users can read the file)", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := hiddenMotd(root, tc.held)
			if tc.name == "unknown" {
				h.Hidden = nil
			}
			hosts := []CodifyHost{h}
			AttachContentDiffs(hosts, playbooks)
			var o *CheckedObject
			for i := range hosts[0].Check.Objects {
				if hosts[0].Check.Objects[i].ID == "File//etc/motd" {
					o = &hosts[0].Check.Objects[i]
				}
			}
			if o == nil {
				t.Fatal("no motd object")
			}
			if o.NotShown != tc.notShown || o.Diff != "" {
				t.Errorf("notShown = %q, diff = %q, want %q and no diff", o.NotShown, o.Diff, tc.notShown)
			}
			switch {
			case tc.changed == nil && o.ContentChanged != nil, tc.changed != nil && (o.ContentChanged == nil || *o.ContentChanged != *tc.changed):
				t.Errorf("contentChanged = %v, want %v", o.ContentChanged, tc.changed)
			}
			text := CheckText(playbooks, "", []HostCheck{hosts[0].Check}, nil, nil, nil, nil)
			j, err := json.Marshal(hosts[0].Check)
			if err != nil {
				t.Fatal(err)
			}
			noSecret(t, "the text", text)
			noSecret(t, "the json", string(j))
			if tc.notShown == "" && strings.Contains(text, "content ") {
				t.Errorf("the text says something of unchanged content:\n%s", text)
			}
			if tc.notShown != "" && !strings.Contains(text, tc.notShown) {
				t.Errorf("the text lacks %q:\n%s", tc.notShown, text)
			}
		})
	}
}

func ptr(b bool) *bool { return &b }
