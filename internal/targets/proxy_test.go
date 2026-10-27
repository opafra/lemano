// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package targets

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestParseProxyFields(t *testing.T) {
	file := filepath.Join(t.TempDir(), "web.yaml")
	got, err := Parse(file, []byte(connDoc(
		"    proxyJump: ops@jump.example.com:2200,[2001:db8::1]",
		"    proxyCommand: \"\"")))
	if err == nil {
		t.Fatalf("an empty proxyCommand was accepted: %+v", got)
	}

	got, err = Parse(file, []byte(connDoc("    proxyJump: ops@jump.example.com:2200,[2001:db8::1]")))
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Connector.ProxyJump != "ops@jump.example.com:2200,[2001:db8::1]" || got[0].Connector.ProxyCommand != "" {
		t.Errorf("proxyJump = %q, proxyCommand = %q", got[0].Connector.ProxyJump, got[0].Connector.ProxyCommand)
	}

	got, err = Parse(file, []byte(connDoc("    proxyCommand: ssh -W %h:%p -q jump@bastion.example.com")))
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Connector.ProxyCommand != "ssh -W %h:%p -q jump@bastion.example.com" {
		t.Errorf("proxyCommand = %q", got[0].Connector.ProxyCommand)
	}

	// none turns a jump host off and leaves the command alone.
	got, err = Parse(file, []byte(connDoc("    proxyJump: none", "    proxyCommand: nc %h %p")))
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Connector.ProxyJump != "none" || got[0].Connector.ProxyCommand != "nc %h %p" {
		t.Errorf("got %+v", got[0].Connector)
	}
}

func TestParseProxyErrors(t *testing.T) {
	file := filepath.Join(t.TempDir(), "web.yaml")
	for _, tc := range []struct {
		name  string
		extra []string
		path  string
		msg   string
	}{
		{"empty hop", []string{"    proxyJump: a,,b"}, "spec.connector.proxyJump", "jump host 2"},
		{"option as host", []string{"    proxyJump: -oProxyCommand=x"}, "spec.connector.proxyJump", "jump host 1"},
		{"bad port", []string{"    proxyJump: h:99999"}, "spec.connector.proxyJump", "port"},
		{"bare ipv6", []string{"    proxyJump: 2001:db8::1"}, "spec.connector.proxyJump", "square brackets"},
		{"space", []string{"    proxyJump: \"a b\""}, "spec.connector.proxyJump", "space"},
		{"too many", []string{"    proxyJump: a,b,c,d,e,f,g,h,i"}, "spec.connector.proxyJump", "more than"},
		{"control character", []string{"    proxyCommand: \"nc %h\\n%p\""}, "spec.connector.proxyCommand", "control characters"},
		{"both", []string{"    proxyJump: bastion", "    proxyCommand: nc %h %p"}, "spec.connector.proxyCommand", "cannot be combined"},
		{"not a string", []string{"    proxyCommand: [nc, h]"}, "spec.connector.proxyCommand", "string"},
		{"jump too long", []string{"    proxyJump: " + strings.Repeat("a", 1025)}, "spec.connector.proxyJump", "at most"},
		{"refused by the connector", []string{"    proxyJump: ops@jump..example.com"}, "spec.connector.proxyJump", "the SSH connector accepts"},
	} {
		_, err := Parse(file, []byte(connDoc(tc.extra...)))
		if err == nil {
			t.Errorf("%s: accepted", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), tc.path) || !strings.Contains(err.Error(), tc.msg) {
			t.Errorf("%s: error %q lacks %q and %q", tc.name, err, tc.path, tc.msg)
		}
	}
}

func TestProxyCommandErrorsDoNotEchoTheCommand(t *testing.T) {
	file := filepath.Join(t.TempDir(), "web.yaml")
	const secret = "hunter2-do-not-leak"
	for _, extra := range [][]string{
		{"    proxyCommand: \"sshpass -p " + secret + " ssh -W %h:%p x\\n\""},
		{"    proxyJump: bastion", "    proxyCommand: sshpass -p " + secret + " ssh -W %h:%p x"},
	} {
		_, err := Parse(file, []byte(connDoc(extra...)))
		if err == nil {
			t.Fatal("accepted")
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error repeats the command: %v", err)
		}
	}
}

func TestParseProxyJump(t *testing.T) {
	got, err := ParseProxyJump("ops@jump.example.com:2200, ssh://[2001:db8::1]:22,10.0.0.1")
	if err == nil {
		t.Fatalf("a space after the comma was accepted: %v", got)
	}
	got, err = ParseProxyJump("ops@jump.example.com:2200,ssh://[2001:db8::1]:22,10.0.0.1,db_1,CORP\\ann.lee@gw,svc+ops%x@gw2")
	if err != nil {
		t.Fatal(err)
	}
	want := []JumpHop{
		{User: "ops", Host: "jump.example.com", Port: 2200},
		{Host: "2001:db8::1", Port: 22},
		{Host: "10.0.0.1"},
		{Host: "db_1"},
		{User: "CORP\\ann.lee", Host: "gw"},
		{User: "svc+ops%x", Host: "gw2"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("hops (-want +got):\n%s", diff)
	}
	var back []string
	for _, h := range got {
		back = append(back, h.String())
	}
	if s := strings.Join(back, ","); s != "ops@jump.example.com:2200,[2001:db8::1]:22,10.0.0.1,db_1,CORP\\ann.lee@gw,svc+ops%x@gw2" {
		t.Errorf("String round trip = %q", s)
	}

	if hops, err := ParseProxyJump("none"); err != nil || len(hops) != 0 {
		t.Errorf("none = %v, %v", hops, err)
	}
	for _, bad := range []string{"", ",", "-h", "a@", "@h", "a@b@c", "h:", "h:0", "[::1", "[::1]x", "[h]", "h/x", "-u@h", "a b@h", "a[b@h", "a:b@h", "a/b@h"} {
		if _, err := ParseProxyJump(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestToConnectorCarriesProxyFields(t *testing.T) {
	file := filepath.Join(t.TempDir(), "web.yaml")
	for _, tc := range []struct {
		extra         string
		jump, command string
	}{
		{"    proxyJump: ops@jump.example.com:2200", "ops@jump.example.com:2200", ""},
		{"    proxyCommand: nc %h %p", "", "nc %h %p"},
	} {
		got, err := Parse(file, []byte(connDoc(tc.extra)))
		if err != nil {
			t.Fatalf("%s: %v", tc.extra, err)
		}
		c := got[0].ToConnector()
		if c.ProxyJump != tc.jump || c.ProxyCommand != tc.command {
			t.Errorf("%s: connector target has proxyJump %q, proxyCommand %q", tc.extra, c.ProxyJump, c.ProxyCommand)
		}
	}
}
