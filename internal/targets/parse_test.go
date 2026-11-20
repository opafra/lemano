// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package targets

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/files"
)

const (
	apiLine  = "apiVersion: lemano.dev/v1alpha1"
	kindLine = "kind: Target"
)

// lines joins YAML lines, so that a test reads one line per argument and
// its expected line numbers can be counted.
func lines(ss ...string) string { return strings.Join(ss, "\n") + "\n" }

// connDoc is a valid target with extra connector lines appended. Line 8 is
// the host, so extra lines start at line 9 and are indented four spaces.
func connDoc(extra ...string) string {
	return lines(append([]string{
		apiLine, kindLine, "metadata:", "  name: t", "spec:", "  connector:", "    type: ssh", "    host: h",
	}, extra...)...)
}

// metaDoc is a valid target with extra metadata lines, which start at
// line 5 and are indented two spaces.
func metaDoc(meta ...string) string {
	head := []string{apiLine, kindLine, "metadata:", "  name: t"}
	tail := []string{"spec:", "  connector:", "    type: ssh", "    host: h"}
	return lines(append(append(head, meta...), tail...)...)
}

var defaultTimeouts = connector.Timeouts{}.WithDefaults()

// withDefaultDiscovery returns ts with the default content limit and
// privilege where none is set, as Parse fills them in.
// allDefaulted is Connector.Defaulted for a file that states no port, user
// or credential.
var allDefaulted = []string{SettingPort, SettingUser, SettingCredential}

func withDefaultDiscovery(ts []Target) []Target {
	out := make([]Target, len(ts))
	for i, t := range ts {
		if t.Discovery.PackageCheckInterval == 0 {
			t.Discovery.PackageCheckInterval = DefaultPackageCheckInterval
		}
		if t.Discovery.Interval == 0 {
			t.Discovery.Interval = DefaultInterval
		}
		if t.Discovery.ContentLimit == 0 {
			t.Discovery.ContentLimit = files.DefaultContentLimit
		}
		if t.Discovery.AddedFileLimit == 0 {
			t.Discovery.AddedFileLimit = files.DefaultAddedFileLimit
		}
		if t.Discovery.AddedFileCount == 0 {
			t.Discovery.AddedFileCount = files.DefaultAddedFileCount
		}
		if t.Connector.Privilege == "" {
			t.Connector.Privilege = PrivilegeRoot
		}
		// Every case here reads the ssh configuration: the default.
		t.Connector.SSHConfig = true
		out[i] = t
	}
	return out
}

func TestParseDiscovery(t *testing.T) {
	file := filepath.Join(t.TempDir(), "web.yaml")
	doc := lines(apiLine, kindLine, "metadata:", "  name: t", "spec:",
		"  connector:", "    type: ssh", "    host: h",
		"  discovery:",
		"    includePaths: [/opt/app/etc, /srv/conf/app.ini]",
		"    excludePaths: [/etc/secret, '/etc/*.bak']",
		"    contentExcludePaths: [/etc/app/token, '/etc/ssl/private/*.key']",
		"    acceptNotRead:",
		"      - reason: unsafeFolder",
		"        paths: [/etc/app, '/etc/x*']",
		"      - reason: permissionDenied",
		"        paths: [/etc/private]",
		"    interval: 30m",
		"    packageCheckInterval: 168h",
		"    contentLimit: 512Ki",
		"    addedFileLimit: 64Ki",
		"    addedFileCount: 50",
		"    userFiles:",
		"      users: [alice, deploy]",
		"      preset: false",
		"      paths: [.config/nvim/init.lua, '.config/tmux/*']")
	got, err := Parse(file, []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	want := Discovery{
		IncludePaths:        []string{"/opt/app/etc", "/srv/conf/app.ini"},
		ExcludePaths:        []string{"/etc/secret", "/etc/*.bak"},
		ContentExcludePaths: []string{"/etc/app/token", "/etc/ssl/private/*.key"},
		AcceptNotRead: []AcceptNotRead{
			{Reason: "unsafeFolder", Paths: []string{"/etc/app", "/etc/x*"}},
			{Reason: "permissionDenied", Paths: []string{"/etc/private"}},
		},
		Interval:             30 * time.Minute,
		PackageCheckInterval: 168 * time.Hour,
		ContentLimit:         512 << 10,
		AddedFileLimit:       64 << 10,
		AddedFileCount:       50,
		UserFiles: UserFiles{Users: []string{"alice", "deploy"}, NoPreset: true,
			Paths: []string{".config/nvim/init.lua", ".config/tmux/*"}},
	}
	if diff := cmp.Diff(want, got[0].Discovery); diff != "" {
		t.Errorf("discovery (-want +got):\n%s", diff)
	}

	for _, tc := range []struct{ name, line, msg string }{
		{"relative include", "    includePaths: [etc/app]", "spec.discovery.includePaths"},
		{"root exclude", "    excludePaths: [/]", "spec.discovery.excludePaths"},
		{"trailing slash", "    excludePaths: [/etc/]", "spec.discovery.excludePaths"},
		{"control character", "    excludePaths: [\"/etc/a\\tb\"]", "spec.discovery.excludePaths"},
		{"relative content exclude", "    contentExcludePaths: [etc/app]", "spec.discovery.contentExcludePaths"},
		{"interval too short", "    interval: 30s", "spec.discovery.interval"},
		{"interval too long", "    interval: 8761h", "spec.discovery.interval"},
		{"interval zero", "    interval: 0s", "spec.discovery.interval"},
		{"interval not a duration", "    interval: hourly", "spec.discovery.interval"},
		{"interval a number", "    interval: 3600", "spec.discovery.interval"},
		{"limit too large", "    contentLimit: 51M", "spec.discovery.contentLimit"},
		{"limit zero", "    contentLimit: \"0\"", "spec.discovery.contentLimit"},
		{"limit unit", "    contentLimit: 1GB", "spec.discovery.contentLimit"},
		{"unknown field", "    paths: [/etc]", "spec.discovery"},
		{"accept a step failure", "    acceptNotRead: [{reason: stepFailed, paths: [/etc]}]", "spec.discovery.acceptNotRead"},
		{"accept an unknown reason", "    acceptNotRead: [{reason: whatever, paths: [/etc]}]", "spec.discovery.acceptNotRead"},
		{"accept a race", "    acceptNotRead: [{reason: vanished, paths: [/etc]}]", "spec.discovery.acceptNotRead"},
		{"accept without paths", "    acceptNotRead: [{reason: unsafeFolder}]", "spec.discovery.acceptNotRead"},
		{"accept a relative path", "    acceptNotRead: [{reason: unsafeFolder, paths: [etc/app]}]", "spec.discovery.acceptNotRead"},
		{"added count zero", "    addedFileCount: 0", "spec.discovery.addedFileCount"},
		{"added count too large", "    addedFileCount: 20001", "spec.discovery.addedFileCount"},
		{"added limit unit", "    addedFileLimit: 1GB", "spec.discovery.addedFileLimit"},
		{"user files without users", "    userFiles: {paths: [.vimrc]}", "spec.discovery.userFiles"},
		{"user files no user", "    userFiles: {users: []}", "spec.discovery.userFiles"},
		{"user files every user", "    userFiles: {users: ['*']}", "spec.discovery.userFiles.users"},
		{"user path absolute", "    userFiles: {users: [alice], paths: [/etc/passwd]}", "spec.discovery.userFiles.paths"},
		{"user path up", "    userFiles: {users: [alice], paths: [../bob/.bashrc]}", "spec.discovery.userFiles.paths"},
		{"user path inner up", "    userFiles: {users: [alice], paths: [.config/../../bob]}", "spec.discovery.userFiles.paths"},
	} {
		in := lines(apiLine, kindLine, "metadata:", "  name: t", "spec:",
			"  connector:", "    type: ssh", "    host: h", "  discovery:", tc.line)
		_, err := Parse(file, []byte(in))
		if err == nil {
			t.Errorf("%s: accepted", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), tc.msg) {
			t.Errorf("%s: error %q does not name %s", tc.name, err, tc.msg)
		}
	}
}

func TestParseValid(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "targets", "web.yaml")

	tests := []struct {
		name  string
		input string
		want  []Target
	}{
		{
			name:  "minimal target takes every default",
			input: connDoc(),
			want: []Target{{
				Name:   "t",
				Labels: map[string]string{},
				Connector: Connector{
					Type: "ssh", Host: "h", Port: 22, User: "lemano", Credential: "agent",
					Timeouts: defaultTimeouts, Defaulted: allDefaulted,
				},
				File: file, Line: 1,
			}},
		},
		{
			name: "every field",
			input: lines(
				"# a comment",
				apiLine,
				kindLine,
				"metadata:",
				"  name: web-07",
				"  labels: { env: prod, site: ams }",
				"spec:",
				"  connector:",
				"    type: ssh",
				"    host: web-07.example.com",
				"    port: 2222",
				"    user: deploy",
				"    credential: env:WEB_KEY",
				"    privilege: user",
				"    timeouts: { connect: 5s, command: 1m30s, pass: 1h }",
			),
			want: []Target{{
				Name:   "web-07",
				Labels: map[string]string{"env": "prod", "site": "ams"},
				Connector: Connector{ //nolint:gosec // G101: Credential is a reference such as env:WEB_KEY, not a secret
					Type: "ssh", Host: "web-07.example.com", Port: 2222, User: "deploy", Credential: "env:WEB_KEY",
					Timeouts:  connector.Timeouts{Connect: 5 * time.Second, Command: 90 * time.Second, Pass: time.Hour},
					Privilege: PrivilegeUser,
				},
				File: file, Line: 2,
			}},
		},
		{
			name: "a timeout left out takes its default",
			input: connDoc(
				"    timeouts:",
				"      pass: 30m",
			),
			want: []Target{{
				Name:   "t",
				Labels: map[string]string{},
				Connector: Connector{
					Type: "ssh", Host: "h", Port: 22, User: "lemano", Credential: "agent",
					Timeouts:  connector.Timeouts{Connect: connector.DefaultConnectTimeout, Command: connector.DefaultCommandTimeout, Pass: 30 * time.Minute},
					Defaulted: allDefaulted,
				},
				File: file, Line: 1,
			}},
		},
		{
			name: "anchors and aliases expand",
			input: metaDoc(
				"  labels:",
				"    a: &v prod",
				"    b: *v",
			),
			want: []Target{{
				Name:   "t",
				Labels: map[string]string{"a": "prod", "b": "prod"},
				Connector: Connector{
					Type: "ssh", Host: "h", Port: 22, User: "lemano", Credential: "agent",
					Timeouts: defaultTimeouts, Defaulted: allDefaulted,
				},
				File: file, Line: 1,
			}},
		},
		{
			name: "several documents, other groups skipped",
			input: lines(
				"apiVersion: v1", "kind: ConfigMap", "data: { a: b }",
				"---",
				apiLine, kindLine, "metadata: { name: a }", "spec: { connector: { type: ssh, host: a } }",
				"---",
				"apiVersion: apps/v1", "kind: Deployment",
				"---",
				apiLine, kindLine, "metadata: { name: b }", "spec: { connector: { type: ssh, host: b } }",
			),
			want: []Target{
				{
					Name: "a", Labels: map[string]string{},
					Connector: Connector{Type: "ssh", Host: "a", Port: 22, User: "lemano", Credential: "agent", Timeouts: defaultTimeouts, Defaulted: allDefaulted},
					File:      file, Line: 5,
				},
				{
					Name: "b", Labels: map[string]string{},
					Connector: Connector{Type: "ssh", Host: "b", Port: 22, User: "lemano", Credential: "agent", Timeouts: defaultTimeouts, Defaulted: allDefaulted},
					File:      file, Line: 13,
				},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(file, []byte(tc.input))
			if err != nil {
				t.Fatalf("Parse: unexpected error:\n%v", err)
			}
			if diff := cmp.Diff(withDefaultDiscovery(tc.want), got, cmpopts.EquateEmpty(), ignoreDir); diff != "" {
				t.Errorf("Parse mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestParseIgnoresOtherDocuments(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{"empty file", ""},
		{"only a comment", "# nothing here\n"},
		{"only separators", "---\n---\n"},
		{"a scalar document", "hello\n"},
		{"a list document", "- a\n- b\n"},
		{"a mapping without apiVersion", "kind: Target\nmetadata: { name: x }\n"},
		{"core Kubernetes group", "apiVersion: v1\nkind: ConfigMap\n"},
		{"another group", "apiVersion: apps/v1\nkind: Deployment\n"},
		{"kustomization", "apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\n"},
		{"a group that only starts with lemano.dev", "apiVersion: lemano.dev.example.com/v1\nkind: Target\n"},
		{"a group that only ends with lemano.dev", "apiVersion: example.lemano.dev/v1\nkind: Target\n"},
		{"apiVersion is not a scalar", "apiVersion: [lemano.dev/v1alpha1]\nkind: Target\n"},
		{"another group's Target with junk in it", "apiVersion: example.com/v1\nkind: Target\nspec: 12\nmetadata: [x]\n"},
		{"a numeric apiVersion", "apiVersion: 12\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse("t.yaml", []byte(tc.input))
			if err != nil {
				t.Fatalf("Parse: unexpected error:\n%v", err)
			}
			if len(got) != 0 {
				t.Errorf("Parse returned %d targets, want none", len(got))
			}
		})
	}
}

// wantErr is one expected problem. A zero column matches any column, and a
// negative line any line from 1 up.
type wantErr struct {
	line, col int
	path, msg string
}

func checkErrors(t *testing.T, err error, want []wantErr) {
	t.Helper()
	var errs Errors
	if !errors.As(err, &errs) {
		t.Fatalf("error is %v (%T), want Errors", err, err)
	}
	var first *Error
	if !errors.As(err, &first) {
		t.Fatalf("errors.As cannot find an *Error in %v", err)
	}
	if len(errs) != len(want) {
		t.Fatalf("got %d errors, want %d:\n%v", len(errs), len(want), err)
	}
	for i, w := range want {
		e := errs[i]
		lineOK := e.Line == w.line || (w.line < 0 && e.Line > 0)
		if !lineOK || (w.col != 0 && e.Column != w.col) || e.Path != w.path || !strings.Contains(e.Message, w.msg) {
			t.Errorf("error %d is %q, want line %d col %d path %q message containing %q", i, e, w.line, w.col, w.path, w.msg)
		}
		if e.File != "t.yaml" {
			t.Errorf("error %d is in file %q, want t.yaml", i, e.File)
		}
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []wantErr
	}{
		{
			name:  "missing required field in a nested object",
			input: lines(apiLine, kindLine, "metadata:", "  name: t", "spec:", "  connector:", "    type: ssh"),
			want:  []wantErr{{6, 3, "spec.connector.host", "required field is missing"}},
		},
		{
			name:  "missing top-level fields",
			input: lines(apiLine, kindLine),
			want: []wantErr{
				{1, 1, "metadata", "required field is missing"},
				{1, 1, "spec", "required field is missing"},
			},
		},
		{
			name:  "missing name",
			input: lines(apiLine, kindLine, "metadata: { labels: { a: b } }", "spec: { connector: { type: ssh, host: h } }"),
			want:  []wantErr{{3, 1, "metadata.name", "required field is missing"}},
		},
		{
			name:  "a quoted number is not an integer",
			input: connDoc(`    port: "22"`),
			want:  []wantErr{{9, 11, "spec.connector.port", `must be an integer, got "22"`}},
		},
		{
			name:  "port out of range",
			input: connDoc("    port: 0"),
			want:  []wantErr{{9, 11, "spec.connector.port", "must be at least 1, got 0"}},
		},
		{
			name:  "port too large",
			input: connDoc("    port: 70000"),
			want:  []wantErr{{9, 11, "spec.connector.port", "must be at most 65535, got 70000"}},
		},
		{
			name:  "unknown field in the connector",
			input: connDoc("    hots: x"),
			want:  []wantErr{{9, 5, "spec.connector.hots", "unknown field"}},
		},
		{
			name:  "unknown top-level field",
			input: connDoc("status: {}"),
			want:  []wantErr{{9, 1, "status", "unknown field"}},
		},
		{
			name:  "duplicate key",
			input: connDoc("    host: other"),
			want:  []wantErr{{9, 5, "spec.connector.host", "duplicate key; first defined on line 8"}},
		},
		{
			name:  "reserved derived label",
			input: metaDoc("  labels:", "    os: debian"),
			want:  []wantErr{{6, 5, "metadata.labels.os", "Reserved: Lemano sets this label"}},
		},
		{
			name:  "invalid label value",
			input: metaDoc("  labels:", "    env: -prod"),
			want:  []wantErr{{6, 10, "metadata.labels.env", "is not valid"}},
		},
		{
			name:  "invalid label name",
			input: metaDoc("  labels:", `    "a b": c`),
			want:  []wantErr{{6, 5, `metadata.labels["a b"]`, "invalid name"}},
		},
		{
			name:  "labels is a list",
			input: metaDoc("  labels: [a]"),
			want:  []wantErr{{5, 11, "metadata.labels", "must be a mapping, got a list"}},
		},
		{
			name:  "a label value that is a mapping",
			input: metaDoc("  labels:", "    env: { a: b }"),
			want:  []wantErr{{6, 10, "metadata.labels.env", "must be a string, got a mapping"}},
		},
		{
			name:  "invalid name",
			input: lines(apiLine, kindLine, "metadata:", "  name: Web_01", "spec: { connector: { type: ssh, host: h } }"),
			want:  []wantErr{{4, 9, "metadata.name", "is not valid"}},
		},
		{
			name:  "metadata is a scalar",
			input: lines(apiLine, kindLine, "metadata: x", "spec: { connector: { type: ssh, host: h } }"),
			want:  []wantErr{{3, 11, "metadata", `must be a mapping, got "x"`}},
		},
		{
			name:  "connector is empty",
			input: lines(apiLine, kindLine, "metadata: { name: t }", "spec:", "  connector:"),
			want:  []wantErr{{5, 0, "spec.connector", "must be a mapping, got an empty value"}},
		},
		{
			name:  "unknown connector type",
			input: lines(apiLine, kindLine, "metadata: { name: t }", "spec:", "  connector:", "    type: telnet", "    host: h"),
			want:  []wantErr{{6, 11, "spec.connector.type", ""}},
		},
		{
			name:  "unknown privilege",
			input: connDoc("    privilege: admin"),
			want:  []wantErr{{9, 16, "spec.connector.privilege", ""}},
		},
		{
			name:  "duration without a unit",
			input: connDoc("    timeouts:", "      connect: 10"),
			want:  []wantErr{{10, 16, "spec.connector.timeouts.connect", "is not valid"}},
		},
		{
			name:  "negative duration",
			input: connDoc("    timeouts:", "      command: -5s"),
			want:  []wantErr{{10, 16, "spec.connector.timeouts.command", "is not valid"}},
		},
		{
			name:  "zero duration",
			input: connDoc("    timeouts:", "      pass: 0s"),
			want:  []wantErr{{10, 13, "spec.connector.timeouts.pass", "must be positive"}},
		},
		{
			name:  "unknown timeout",
			input: connDoc("    timeouts:", "      idle: 5s"),
			want:  []wantErr{{10, 7, "spec.connector.timeouts.idle", "unknown field"}},
		},
		{
			name:  "credential that is not a reference",
			input: connDoc("    credential: hunter2"),
			want:  []wantErr{{9, 5, "spec.connector.credential", "credential reference is not one of"}},
		},
		{
			name:  "credential with an empty file path",
			input: connDoc("    credential: 'file:'"),
			want:  []wantErr{{9, 5, "spec.connector.credential", "needs a path"}},
		},
		{
			name:  "host with a space",
			input: lines(apiLine, kindLine, "metadata: { name: t }", "spec:", "  connector:", "    type: ssh", `    host: "a b"`),
			want:  []wantErr{{7, 5, "spec.connector.host", "only letters, digits"}},
		},
		{
			name:  "user with a space",
			input: connDoc(`    user: "a b"`),
			want:  []wantErr{{9, 5, "spec.connector.user", "whitespace"}},
		},
		{
			name:  "explicit tag",
			input: lines(apiLine, kindLine, "metadata: { name: t }", "spec:", "  connector:", "    type: ssh", "    host: !!str h"),
			want:  []wantErr{{7, 0, "spec.connector.host", "explicit YAML tags"}},
		},
		{
			name: "several problems come in line order",
			input: lines(
				apiLine, kindLine, "metadata:", "  name: Web", "spec:", "  connector:", "    type: ftp", "    host: h", "    port: 0",
			),
			want: []wantErr{
				{4, 9, "metadata.name", "is not valid"},
				{7, 11, "spec.connector.type", ""},
				{9, 11, "spec.connector.port", "must be at least 1, got 0"},
			},
		},
		{
			name:  "unknown kind in the lemano.dev group",
			input: lines(apiLine, "kind: Spec", "metadata: { name: t }"),
			want:  []wantErr{{2, 7, "kind", `unknown kind "Spec" in group lemano.dev`}},
		},
		{
			name:  "missing kind",
			input: lines(apiLine, "metadata: { name: t }"),
			want:  []wantErr{{1, 1, "kind", "required field is missing"}},
		},
		{
			name:  "unsupported version",
			input: lines("apiVersion: lemano.dev/v1", kindLine),
			want:  []wantErr{{1, 13, "apiVersion", `unsupported version "lemano.dev/v1"`}},
		},
		{
			name:  "the same name twice in one file",
			input: connDoc() + "---\n" + connDoc(),
			want:  []wantErr{{10, 1, "metadata.name", `target "t" is already declared in t.yaml:1`}},
		},
		{
			name:  "syntax error",
			input: lines(apiLine, kindLine, "metadata: [unclosed", "spec:"),
			want:  []wantErr{{-1, 0, "", "invalid YAML"}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse("t.yaml", []byte(tc.input))
			if err == nil {
				t.Fatalf("Parse succeeded with %d targets, want errors", len(got))
			}
			if got != nil {
				t.Errorf("Parse returned targets alongside an error: %v", got)
			}
			checkErrors(t, err, tc.want)
		})
	}
}

func TestErrorString(t *testing.T) {
	tests := []struct {
		err  Error
		want string
	}{
		{Error{File: "a.yaml", Line: 3, Column: 5, Path: "spec.connector.port", Message: "must be an integer"}, "a.yaml:3:5: spec.connector.port: must be an integer"},
		{Error{File: "a.yaml", Line: 3, Message: "bad"}, "a.yaml:3: bad"},
		{Error{File: "a.yaml", Message: "cannot read"}, "a.yaml: cannot read"},
		{Error{File: "a.yaml", Line: 1, Column: 1, Path: "kind", Message: "x"}, "a.yaml:1:1: kind: x"},
	}
	for _, tc := range tests {
		if got := tc.err.Error(); got != tc.want {
			t.Errorf("Error() = %q, want %q", got, tc.want)
		}
	}
	es := Errors{{File: "a", Message: "one"}, {File: "b", Message: "two"}}
	if got, want := es.Error(), "a: one\nb: two"; got != want {
		t.Errorf("Errors.Error() = %q, want %q", got, want)
	}
}

// The traps of YAML 1.1: with types taken from the schema, none of these
// values changes meaning, quoted or not.
func TestYAMLTrapsClosed(t *testing.T) {
	values := []string{
		"NO", "No", "no", "YES", "Yes", "yes", "ON", "On", "on", "OFF", "Off", "off",
		"Y", "y", "N", "n", "true", "false", "True", "null", "Null", "1.10", "0123", "1e3", "0x1F", "0o17", "1_000", "12:30", "1:20:30",
	}
	for _, v := range values {
		for _, form := range []struct{ name, text string }{{"plain", v}, {"double-quoted", `"` + v + `"`}, {"single-quoted", `'` + v + `'`}} {
			t.Run(form.name+" "+v, func(t *testing.T) {
				// A user is any string without whitespace, so it takes every
				// value, including the sexagesimal numbers of YAML 1.1.
				got, err := Parse("t.yaml", []byte(connDoc("    user: "+form.text)))
				if err != nil {
					t.Fatalf("Parse: %v", err)
				}
				if got[0].Connector.User != v {
					t.Errorf("user = %q, want %q", got[0].Connector.User, v)
				}
				if strings.Contains(v, ":") {
					return // not a valid label or host name
				}
				// A label name, a label value and a host keep the text as
				// written too.
				input := lines(
					apiLine, kindLine,
					"metadata:", "  name: t",
					"  labels:", "    country: "+form.text, "    "+form.text+": key",
					"spec:", "  connector:", "    type: ssh", "    host: "+form.text,
				)
				got, err = Parse("t.yaml", []byte(input))
				if err != nil {
					t.Fatalf("Parse: %v", err)
				}
				tg := got[0]
				if tg.Labels["country"] != v {
					t.Errorf("label value = %q, want %q", tg.Labels["country"], v)
				}
				if tg.Labels[v] != "key" {
					t.Errorf("label name %q is missing from %v", v, tg.Labels)
				}
				if tg.Connector.Host != v {
					t.Errorf("host = %q, want %q", tg.Connector.Host, v)
				}
			})
		}
	}
}

func TestYAMLTrapsLabelsHostUser(t *testing.T) {
	input := lines(
		apiLine, kindLine,
		"metadata:",
		"  name: web",
		"  labels:",
		"    country: NO",
		"    state: off",
		"    version: 1.10",
		"    answer: yes",
		"spec:",
		"  connector:",
		"    type: ssh",
		"    host: 0123",
		"    user: yes",
	)
	got, err := Parse("t.yaml", []byte(input))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	wantLabels := map[string]string{"country": "NO", "state": "off", "version": "1.10", "answer": "yes"}
	if diff := cmp.Diff(wantLabels, got[0].Labels); diff != "" {
		t.Errorf("labels (-want +got):\n%s", diff)
	}
	if got[0].Connector.Host != "0123" {
		t.Errorf("host = %q, want \"0123\"", got[0].Connector.Host)
	}
	if got[0].Connector.User != "yes" {
		t.Errorf("user = %q, want \"yes\"", got[0].Connector.User)
	}
}

// A number field takes only the plain YAML 1.2 forms, so nothing is guessed.
func TestIntegerFieldTakesOnlyPlainDecimal(t *testing.T) {
	tests := []struct {
		text string
		want int // 0 means an error is expected
	}{
		{"22", 22},
		{"2222", 2222},
		{"+22", 22},
		{"0022", 22},
		{`"22"`, 0},
		{`'22'`, 0},
		{"0x16", 0},
		{"0o26", 0},
		{"22.0", 0},
		{"2e1", 0},
		{"yes", 0},
		{"true", 0},
		{"~", 0},
		{"", 0},
		{"1_000", 0},
		{"--5", 0},
		{"99999999999999999999", 0},
	}
	for _, tc := range tests {
		t.Run(tc.text, func(t *testing.T) {
			got, err := Parse("t.yaml", []byte(connDoc("    port: "+tc.text)))
			if tc.want == 0 {
				if err == nil {
					t.Fatalf("port %s parsed as %d, want an error", tc.text, got[0].Connector.Port)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if got[0].Connector.Port != tc.want {
				t.Errorf("port = %d, want %d", got[0].Connector.Port, tc.want)
			}
		})
	}
}

func TestCredentialForms(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "targets", "web.yaml")
	abs := filepath.Join(base, "elsewhere", "key")
	tests := []struct {
		name string
		text string // the credential line's value; empty means the line is left out
		want string
	}{
		{"left out is the agent", "", "agent"},
		{"agent", "agent", "agent"},
		{"empty is the agent", `""`, "agent"},
		{"env", "env:WEB_KEY", "env:WEB_KEY"},
		{"secret", "secret://ssh/lemano", "secret://ssh/lemano"},
		{"relative file", "file:keys/web", "file:" + filepath.Join(base, "targets", "keys", "web")},
		{"relative file going up", "file:../keys/web", "file:" + filepath.Join(base, "keys", "web")},
		{"dot-relative file", "file:./web", "file:" + filepath.Join(base, "targets", "web")},
		{"absolute file stays", "file:" + abs, "file:" + abs},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var extra []string
			if tc.text != "" {
				extra = []string{"    credential: " + tc.text}
			}
			got, err := Parse(file, []byte(connDoc(extra...)))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if got[0].Connector.Credential != tc.want {
				t.Errorf("credential = %q, want %q", got[0].Connector.Credential, tc.want)
			}
		})
	}
}

func TestCredentialErrorsDoNotEchoTheInput(t *testing.T) {
	for _, bad := range []string{"hunter2", "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPassphraseHere", "env:1BAD", "secret://a/../b", "FILE:/x"} {
		_, err := Parse("t.yaml", []byte(connDoc("    credential: '"+bad+"'")))
		if err == nil {
			t.Errorf("credential %q was accepted", bad)
			continue
		}
		if strings.Contains(err.Error(), bad) {
			t.Errorf("error repeats the credential %q: %v", bad, err)
		}
	}
}

// pem builds private key marker text without writing it out in this file,
// which secret scanners would flag.
func pem(body string) string {
	return "-----" + "BEGIN OPENSSH PRIVATE" + " KEY-----\\n" + body + "\\n-----" + "END OPENSSH PRIVATE" + " KEY-----"
}

func TestInlineSecretsAreRejected(t *testing.T) {
	const body = "bm90LWEtcmVhbC1rZXktanVzdC1hLXRlc3Q"
	block := pem(body)
	tests := []struct {
		name  string
		input string
		path  string
	}{
		{"credential", connDoc(`    credential: "` + block + `"`), "spec.connector.credential"},
		{"credential as a block scalar", connDoc("    credential: |", "      -----"+"BEGIN OPENSSH PRIVATE"+" KEY-----", "      "+body, "      -----"+"END OPENSSH PRIVATE"+" KEY-----"), "spec.connector.credential"},
		{"host", lines(apiLine, kindLine, "metadata: { name: t }", "spec:", "  connector:", "    type: ssh", `    host: "`+block+`"`), "spec.connector.host"},
		{"user", connDoc(`    user: "` + block + `"`), "spec.connector.user"},
		{"label value", metaDoc("  labels:", `    k: "`+block+`"`), "metadata.labels.k"},
		{"label name", metaDoc("  labels:", `    "`+block+`": v`), "metadata.labels"},
		{"unknown field", connDoc(`    other: "` + block + `"`), "spec.connector.other"},
		{"kind", lines(apiLine, `kind: "`+block+`"`), "kind"},
		{"base64 of an OpenSSH key body", connDoc("    credential: b3BlbnNzaC1rZXktdjEAAAAABG5vbmU"), "spec.connector.credential"},
		{"an age identity", connDoc("    credential: AGE-SECRET-KEY-1QQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQ"), "spec.connector.credential"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse("t.yaml", []byte(tc.input))
			if err == nil {
				t.Fatal("Parse accepted an inline secret")
			}
			var errs Errors
			if !errors.As(err, &errs) || len(errs) != 1 {
				t.Fatalf("want exactly one error, got:\n%v", err)
			}
			if errs[0].Message != secretMessage {
				t.Errorf("message = %q, want the secret message", errs[0].Message)
			}
			if !strings.HasPrefix(errs[0].Path, tc.path) {
				t.Errorf("path = %q, want it to start with %q", errs[0].Path, tc.path)
			}
			for _, leak := range []string{body, "OPENSSH", "b3BlbnNz", "QQQQ"} {
				if strings.Contains(err.Error(), leak) {
					t.Errorf("error repeats secret material %q: %v", leak, err)
				}
			}
		})
	}
}

func TestParseLimits(t *testing.T) {
	t.Run("file too large", func(t *testing.T) {
		data := []byte("# " + strings.Repeat("x", MaxFileSize) + "\n")
		_, err := Parse("t.yaml", data)
		checkErrors(t, err, []wantErr{{0, 0, "", "file is larger than"}})
	})
	t.Run("a file at the limit is read", func(t *testing.T) {
		data := []byte("#" + strings.Repeat("x", MaxFileSize-2) + "\n")
		if len(data) != MaxFileSize {
			t.Fatalf("test data is %d bytes", len(data))
		}
		if _, err := Parse("t.yaml", data); err != nil {
			t.Fatalf("Parse: %v", err)
		}
	})
	t.Run("too many documents", func(t *testing.T) {
		data := []byte(strings.Repeat("a: 1\n---\n", MaxDocuments+1))
		_, err := Parse("t.yaml", data)
		checkErrors(t, err, []wantErr{{-1, 0, "", "more than 1000 documents"}})
	})
	t.Run("exactly the most documents", func(t *testing.T) {
		data := []byte(strings.Repeat("a: 1\n---\n", MaxDocuments-1) + "a: 1\n")
		got, err := Parse("t.yaml", data)
		if err != nil || len(got) != 0 {
			t.Fatalf("Parse = %v, %v; want no targets and no error", got, err)
		}
	})
	t.Run("alias bomb in a target", func(t *testing.T) {
		start := time.Now()
		_, err := Parse("t.yaml", []byte(connDoc(aliasBomb("    ", 12, 9)...)))
		if err == nil || !strings.Contains(err.Error(), "expands") {
			t.Fatalf("want an expansion error, got %v", err)
		}
		// Expanding this bomb would take hours: a bound of seconds tells
		// that it was refused, with room for a loaded test machine.
		if d := time.Since(start); d > 30*time.Second {
			t.Errorf("took %s to refuse an alias bomb", d)
		}
	})
	t.Run("alias bomb in another group's document is never expanded", func(t *testing.T) {
		data := "apiVersion: v1\nkind: ConfigMap\n" + strings.Join(aliasBomb("", 12, 9), "\n") + "\n"
		got, err := Parse("t.yaml", []byte(data))
		if err != nil || len(got) != 0 {
			t.Fatalf("Parse = %v, %v; want no targets and no error", got, err)
		}
	})
	t.Run("deep nesting", func(t *testing.T) {
		deep := strings.Repeat("[", 500) + strings.Repeat("]", 500)
		_, err := Parse("t.yaml", []byte(connDoc("    other: "+deep)))
		if err == nil {
			t.Fatal("deep nesting accepted")
		}
	})
	t.Run("nesting at the limit", func(t *testing.T) {
		// The target's own mapping levels count against the depth too.
		n := MaxDepth - 6
		deep := strings.Repeat("[", n) + strings.Repeat("]", n)
		_, err := Parse("t.yaml", []byte(connDoc("    other: "+deep)))
		// The field is unknown, so the document is invalid, but only for
		// that reason.
		checkErrors(t, err, []wantErr{{9, 5, "spec.connector.other", "unknown field"}})
	})
}

// aliasBomb returns lines, indented by indent, that define depth anchors,
// each a list of width aliases to the one before: width^depth values once
// expanded.
func aliasBomb(indent string, depth, width int) []string {
	out := []string{indent + "other:", indent + "  l0: &a0 [x, x, x, x, x, x, x, x, x]"}
	for i := 1; i < depth; i++ {
		refs := make([]string, width)
		for j := range refs {
			refs[j] = fmt.Sprintf("*a%d", i-1)
		}
		out = append(out, fmt.Sprintf("%s  l%d: &a%d [%s]", indent, i, i, strings.Join(refs, ", ")))
	}
	return out
}

func TestUserFilesRelativePaths(t *testing.T) {
	if got := (UserFiles{Paths: []string{".vimrc"}}).RelativePaths(); got != nil {
		t.Errorf("without users: %v, want none", got)
	}
	if got := (UserFiles{Users: []string{"a"}, NoPreset: true, Paths: []string{".x"}}).RelativePaths(); !slices.Equal(got, []string{".x"}) {
		t.Errorf("preset off: %v, want .x alone", got)
	}
	got := (UserFiles{Users: []string{"a"}, Paths: []string{".bashrc", ".x"}}).RelativePaths()
	if want := append(slices.Clone(files.UserFilesPreset), ".x"); !slices.Equal(got, want) {
		t.Errorf("preset on: %v, want %v", got, want)
	}
}
