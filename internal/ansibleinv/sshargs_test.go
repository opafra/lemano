// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansibleinv

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
)

func TestSplitWords(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"  \t\n ", nil},
		{"-C -q", []string{"-C", "-q"}},
		{`-o ProxyCommand="ssh -W %h:%p -q user@gw"`, []string{"-o", "ProxyCommand=ssh -W %h:%p -q user@gw"}},
		{`-o 'ProxyCommand=ssh -W "%h:%p" gw'`, []string{"-o", `ProxyCommand=ssh -W "%h:%p" gw`}},
		{`"a b"c 'd e'f`, []string{"a bc", "d ef"}},
		{`a\ b c`, []string{"a b", "c"}},
		{`"a\"b" "c\$d" "e\nf"`, []string{`a"b`, "c$d", `e\nf`}},
		{`'a\b'`, []string{`a\b`}},
		{"a \\\n b", []string{"a", "b"}},
		{`"" x`, []string{"", "x"}},
		{`-o  ProxyJump=a   -J b`, []string{"-o", "ProxyJump=a", "-J", "b"}},
	} {
		got, err := splitWords(tc.in)
		if err != nil {
			t.Errorf("%q: %v", tc.in, err)
			continue
		}
		if diff := cmp.Diff(tc.want, got, cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("%q (-want +got):\n%s", tc.in, diff)
		}
	}
	for _, bad := range []string{`"abc`, `'abc`, `abc\`, `a "b 'c" d'`} {
		if _, err := splitWords(bad); err == nil {
			t.Errorf("%q: accepted", bad)
		}
	}
}

func TestParseSSHArgs(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want sshOptions
	}{
		{"nothing", "", sshOptions{}},
		{"jump flag", "-J ops@jump:2200", sshOptions{ProxyJump: "ops@jump:2200"}},
		{"jump flag attached", "-Jops@jump", sshOptions{ProxyJump: "ops@jump"}},
		{"jump option with =", "-o ProxyJump=ops@jump", sshOptions{ProxyJump: "ops@jump"}},
		{"jump option with a space", `-o "ProxyJump ops@jump"`, sshOptions{ProxyJump: "ops@jump"}},
		{"jump option attached", "-oProxyJump=jump", sshOptions{ProxyJump: "jump"}},
		{"keyword in any case", "-o proxyjump=jump", sshOptions{ProxyJump: "jump"}},
		{"proxy command as Ansible documents it", `-o ProxyCommand="ssh -W %h:%p -q user@gateway"`, sshOptions{ProxyCommand: "ssh -W %h:%p -q user@gateway"}},
		{"proxy command quoted inside", `-o 'ProxyCommand="nc -X 5 %h %p"'`, sshOptions{ProxyCommand: "nc -X 5 %h %p"}},
		{"first proxy option wins: jump", "-J a -o ProxyCommand=nc", sshOptions{ProxyJump: "a", NotImported: []notImported{{"ProxyCommand", reasonCompetes}}}},
		{"first proxy option wins: command", "-o ProxyCommand=nc -J a", sshOptions{ProxyCommand: "nc", NotImported: []notImported{{"ProxyJump", reasonCompetes}}}},
		{"repeated jump", "-J a -J b", sshOptions{ProxyJump: "a", NotImported: []notImported{{"ProxyJump", reasonRepeated}}}},
		{"host key options are never honoured", "-o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null", sshOptions{NotImported: []notImported{
			{"StrictHostKeyChecking", reasonPinning}, {"UserKnownHostsFile", reasonPinning},
		}}},
		{"other options listed by name only", "-C -o ControlMaster=auto -p 2200 -i /secret/key -q -o IdentityFile=/x -4", sshOptions{NotImported: []notImported{
			{"-C", reasonUnsupported}, {"ControlMaster", reasonUnsupported}, {"-p", reasonUnsupported},
			{"-i", reasonUnsupported}, {"-q", reasonUnsupported}, {"IdentityFile", reasonUnsupported}, {"-4", reasonUnsupported},
		}}},
		{"empty proxy values are not proxies", "-o ProxyJump= -o ProxyCommand", sshOptions{NotImported: []notImported{
			{"ProxyJump", reasonUnsupported}, {"ProxyCommand", reasonUnsupported},
		}}},
		{"a positional argument", "host", sshOptions{NotImported: []notImported{{"a positional argument", reasonUnsupported}}}},
		{"unnamed option", `-o "$(x)=1"`, sshOptions{NotImported: []notImported{{"an unnamed option", reasonUnsupported}}}},
	} {
		got, err := parseSSHArgs(tc.in)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if diff := cmp.Diff(tc.want, got, cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("%s (-want +got):\n%s", tc.name, diff)
		}
	}
}

func TestParseSSHArgsErrors(t *testing.T) {
	const secret = "hunter2-do-not-leak"
	for _, in := range []string{"-o 'ProxyCommand=" + secret, "-J", "-o", "-W"} {
		_, err := parseSSHArgs(in)
		if err == nil {
			t.Errorf("%q accepted", in)
			continue
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error repeats the arguments: %v", err)
		}
	}
}

func TestParseSSHArgsNeverReturnsValuesOfOtherOptions(t *testing.T) {
	got, err := parseSSHArgs("-o SendEnv=token-value-do-not-leak -o ProxyCommand=nc -p 1234 -i /keys/do-not-leak")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(func() (all []string) {
		for _, n := range got.NotImported {
			all = append(all, n.Option, n.Reason)
		}
		return
	}(), " "), "do-not-leak") {
		t.Errorf("a value of an option that is not imported was kept: %+v", got.NotImported)
	}
}
