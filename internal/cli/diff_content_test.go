// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

// contentDiff is a diff of a changed file with the fields of its record,
// the keyed hashes among them, and the given content entry.
func contentDiff(id string, c *v1alpha1.ContentChange) *v1alpha1.Diff {
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	d := &v1alpha1.Diff{
		Target: "web-07", From: 0, To: 1, FromTargetUID: "uid", ToTargetUID: "uid",
		Facts: []v1alpha1.FactChange{},
		Objects: v1alpha1.ObjectDiff{
			Added: []string{}, Removed: []string{}, Changed: []string{id},
			Fields: map[string][]v1alpha1.FieldChange{id: {
				{Path: "/status/content/ref", Op: "replace", From: raw(`"blob:hmac-sha256:aa"`), To: raw(`"blob:hmac-sha256:bb"`)},
				{Path: "/status/contentHash", Op: "replace", From: raw(`"hmac-sha256:aa"`), To: raw(`"hmac-sha256:bb"`)},
				{Path: "/status/mode", Op: "replace", From: raw(`"0644"`), To: raw(`"0640"`)},
				{Path: "/status/sha256Mac", Op: "replace", From: raw(`"hmac-sha256:cc"`), To: raw(`"hmac-sha256:dd"`)},
				{Path: "/status/size", Op: "replace", From: raw(`20`), To: raw(`33`)},
			}},
		},
	}
	if c != nil {
		d.Objects.Content = map[string]v1alpha1.ContentChange{id: *c}
	}
	return d
}

const hostsHunk = "@@ -1,3 +1,3 @@\n 127.0.0.1 localhost\n-::1 localhost\n+::1 localhost ip6-localhost\n 10.0.0.5 db\n"

func TestDiffShowsContent(t *testing.T) {
	var asked []v1alpha1.ContentMode
	fc := &fakeClient{t: t, diff: func(r v1alpha1.DiffRequest) (*v1alpha1.Diff, error) {
		asked = append(asked, r.Content)
		return contentDiff("File//etc/hosts", &v1alpha1.ContentChange{Unified: hostsHunk, Added: 1, Removed: 1}), nil
	}}
	code, stdout, _ := run(t, fc, "diff", "web-07", "0", "1")
	if code != ExitOK {
		t.Fatalf("exit code = %d", code)
	}
	want := `  ~ File//etc/hosts
      ~ status.mode: "0644" -> "0640"
      ~ status.size: 20 -> 33
      ~ content changed
        --- /etc/hosts (generation 0)
        +++ /etc/hosts (generation 1)
        @@ -1,3 +1,3 @@
         127.0.0.1 localhost
        -::1 localhost
        +::1 localhost ip6-localhost
         10.0.0.5 db
`
	if !strings.Contains(stdout, want) {
		t.Errorf("stdout lacks the content diff:\n%s\nwant:\n%s", stdout, want)
	}
	for _, hash := range []string{"hmac-sha256", "sha256Mac", "contentHash", "content.ref"} {
		if strings.Contains(stdout, hash) {
			t.Errorf("stdout shows %q, which the content line replaces:\n%s", hash, stdout)
		}
	}
	if len(asked) != 1 || asked[0] != v1alpha1.ContentSafe {
		t.Errorf("content asked for = %q, want one request for the safe mode", asked)
	}
}

// TestDiffContentFlags: which content each flag asks the engine for, in
// text and in JSON.
func TestDiffContentFlags(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want v1alpha1.ContentMode
		code int
	}{
		{"text, by default", nil, v1alpha1.ContentSafe, ExitOK},
		{"text, no content", []string{"--no-content"}, v1alpha1.ContentNone, ExitOK},
		{"text, show secrets", []string{"--show-secrets"}, v1alpha1.ContentAll, ExitOK},
		{"json, by default", []string{"-o", "json"}, v1alpha1.ContentSafe, ExitOK},
		{"yaml, by default", []string{"-o", "yaml"}, v1alpha1.ContentSafe, ExitOK},
		{"json, show secrets", []string{"-o", "json", "--show-secrets"}, v1alpha1.ContentAll, ExitOK},
		{"json, no content", []string{"-o", "json", "--no-content"}, v1alpha1.ContentNone, ExitOK},
		{"no content and show secrets", []string{"--no-content", "--show-secrets"}, "", ExitUsage},
		// The default shows what is safe; no flag asks for it.
		{"no flag asks for the default", []string{"--show-content"}, "", ExitUsage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var asked []v1alpha1.ContentMode
			fc := &fakeClient{t: t, diff: func(r v1alpha1.DiffRequest) (*v1alpha1.Diff, error) {
				asked = append(asked, r.Content)
				return contentDiff("File//etc/hosts", nil), nil
			}}
			code, _, _ := run(t, fc, append([]string{"diff", "web-07", "0", "1"}, tt.args...)...)
			if code != tt.code {
				t.Fatalf("exit code = %d, want %d", code, tt.code)
			}
			if tt.code != ExitOK {
				if len(asked) != 0 {
					t.Errorf("the engine was asked: %q", asked)
				}
				return
			}
			if len(asked) != 1 || asked[0] != tt.want {
				t.Errorf("content asked for = %q, want %q", asked, tt.want)
			}
		})
	}
}

func TestDiffContentNotShown(t *testing.T) {
	tests := []struct {
		reason string
		want   string
	}{
		{v1alpha1.ContentNotShownRestricted, "~ content changed (not shown: the file may hold secrets, it is not world-readable)"},
		{v1alpha1.ContentNotShownSensitive, "~ content changed (not shown: the file may hold secrets, it holds commands, keys or mount options that Lemano keeps sealed)"},
		{v1alpha1.ContentNotShownExcluded, "~ content changed (not shown: excluded by the target)"},
		{v1alpha1.ContentNotShownBinary, "~ content changed (not shown: binary content)"},
		{v1alpha1.ContentNotShownNotStored, "~ content changed (not shown: content not stored (oversize or not read))"},
	}
	for _, tt := range tests {
		t.Run(tt.reason, func(t *testing.T) {
			fc := &fakeClient{t: t, diff: func(v1alpha1.DiffRequest) (*v1alpha1.Diff, error) {
				return contentDiff("File//etc/app.conf", &v1alpha1.ContentChange{Reason: tt.reason}), nil
			}}
			_, stdout, _ := run(t, fc, "diff", "web-07", "0", "1")
			if !strings.Contains(stdout, "      "+tt.want+"\n") {
				t.Errorf("stdout lacks %q:\n%s", tt.want, stdout)
			}
			if strings.Contains(stdout, "hmac-sha256") {
				t.Errorf("stdout shows a keyed hash:\n%s", stdout)
			}
		})
	}
}

// TestDiffNoContent: with --no-content (or without the content in the
// result) a changed file says only that its content changed.
func TestDiffNoContent(t *testing.T) {
	fc := &fakeClient{t: t, diff: func(v1alpha1.DiffRequest) (*v1alpha1.Diff, error) {
		return contentDiff("File//etc/hosts", nil), nil
	}}
	_, stdout, _ := run(t, fc, "diff", "web-07", "0", "1", "--no-content")
	want := "  ~ File//etc/hosts\n      ~ status.mode: \"0644\" -> \"0640\"\n      ~ status.size: 20 -> 33\n      ~ content changed\n"
	if !strings.Contains(stdout, want) {
		t.Errorf("stdout lacks %q:\n%s", want, stdout)
	}
}

// TestDiffRestrictedContentIsNotAskedForByDefault: the content of a file
// that is not world-readable reaches the output only when --show-secrets
// asks for it. The fake client answers as the engine does.
func TestDiffRestrictedContentIsNotAskedForByDefault(t *testing.T) {
	const secret = "db_password=hunter2"
	fc := &fakeClient{t: t, diff: func(r v1alpha1.DiffRequest) (*v1alpha1.Diff, error) {
		switch r.Content {
		case v1alpha1.ContentNone:
			return contentDiff("File//etc/app/secret.conf", nil), nil
		case v1alpha1.ContentAll:
			return contentDiff("File//etc/app/secret.conf", &v1alpha1.ContentChange{
				Unified: "@@ -1 +1 @@\n-x\n+" + secret + "\n", Added: 1, Removed: 1,
			}), nil
		}
		return contentDiff("File//etc/app/secret.conf", &v1alpha1.ContentChange{Reason: v1alpha1.ContentNotShownRestricted}), nil
	}}
	for _, args := range [][]string{nil, {"--no-content"}, {"-o", "json"}, {"-o", "yaml"}} {
		_, stdout, stderr := run(t, fc, append([]string{"diff", "web-07", "0", "1"}, args...)...)
		if strings.Contains(stdout, secret) || strings.Contains(stderr, secret) {
			t.Errorf("args %v: the content of a restricted file is in the output:\n%s%s", args, stdout, stderr)
		}
	}
	_, stdout, _ := run(t, fc, "diff", "web-07", "0", "1", "--show-secrets")
	if !strings.Contains(stdout, "+"+secret+"\n") {
		t.Errorf("--show-secrets: the content is missing:\n%s", stdout)
	}
}

func TestDiffJSONContent(t *testing.T) {
	c := &v1alpha1.ContentChange{Unified: hostsHunk, Added: 1, Removed: 1}
	fc := &fakeClient{t: t, diff: func(r v1alpha1.DiffRequest) (*v1alpha1.Diff, error) {
		if r.Content == v1alpha1.ContentNone {
			return contentDiff("File//etc/hosts", nil), nil
		}
		return contentDiff("File//etc/hosts", c), nil
	}}
	_, stdout, _ := run(t, fc, "diff", "web-07", "0", "1", "-o", "json", "--no-content")
	if strings.Contains(stdout, "ip6-localhost") || strings.Contains(stdout, `"content": {`) {
		t.Errorf("json carries content with --no-content:\n%s", stdout)
	}
	if !strings.Contains(stdout, `"/status/sha256Mac"`) {
		t.Errorf("json lacks the field list of the changed file:\n%s", stdout)
	}
	// The content comes by default, as in the text.
	_, stdout, _ = run(t, fc, "diff", "web-07", "0", "1", "-o", "json")
	var got struct {
		Objects struct {
			Content map[string]struct {
				Unified string `json:"unified"`
				Added   int    `json:"added"`
				Removed int    `json:"removed"`
			} `json:"content"`
		} `json:"objects"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("json: %v\n%s", err, stdout)
	}
	if e := got.Objects.Content["File//etc/hosts"]; e.Unified != hostsHunk || e.Added != 1 || e.Removed != 1 {
		t.Errorf("json content = %+v, want the hunk and the counts", e)
	}
}

func TestDiffLongContentIsCut(t *testing.T) {
	fc := &fakeClient{t: t, diff: func(v1alpha1.DiffRequest) (*v1alpha1.Diff, error) {
		return contentDiff("File//etc/long", &v1alpha1.ContentChange{
			Unified: "@@ -1 +1 @@\n-a\n+b\n", Added: 500, Removed: 500, OmittedLines: 801,
		}), nil
	}}
	_, stdout, _ := run(t, fc, "diff", "web-07", "0", "1")
	want := "        ... 801 more lines not shown (500 added, 500 removed in all)\n"
	if !strings.Contains(stdout, want) {
		t.Errorf("stdout lacks %q:\n%s", want, stdout)
	}
}

// TestDiffContentControlCharacters: a file's content cannot write escape
// sequences to the terminal.
func TestDiffContentControlCharacters(t *testing.T) {
	fc := &fakeClient{t: t, diff: func(v1alpha1.DiffRequest) (*v1alpha1.Diff, error) {
		return contentDiff("File//etc/motd", &v1alpha1.ContentChange{
			Unified: "@@ -1 +1 @@\n-ok\n+\x1b[2J\x1b]0;title\x07 tab\there\r\n", Added: 1, Removed: 1,
		}), nil
	}}
	_, stdout, _ := run(t, fc, "diff", "web-07", "0", "1")
	if strings.ContainsAny(stdout, "\x1b\x07\r") {
		t.Errorf("stdout holds a control character: %q", stdout)
	}
	want := "+\\x1b[2J\\x1b]0;title\\x07 tab\there\\r\n"
	if !strings.Contains(stdout, want) {
		t.Errorf("stdout lacks %q:\n%q", want, stdout)
	}
}
