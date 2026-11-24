// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package attribution

import (
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

func firewallInput(objs []Object, cmds ...CommandEvent) Input {
	return Input{
		PassID:  "pass-1",
		Window:  Window{From: ts("2026-11-24T10:00:00Z"), To: ts("2026-11-24T11:00:00Z")},
		Objects: objs,
		Events:  Events{Commands: cmds},
		Seal:    testSeal,
	}
}

func sudoAt(at, user, cmd string) CommandEvent {
	return CommandEvent{At: ts(at), User: user, RunAs: "root", Command: cmd}
}

// A firewall rule is attributed to the firewall tool a user ran in the
// period, not to another command, and not to one outside the period.
func TestFirewallRuleAttribution(t *testing.T) {
	rule := Object{Kind: "FirewallRule", ID: "in/tcp/8080/", Statuses: []map[string]any{
		{"backend": "ufw", "entry": "rule", "direction": "in", "protocol": "tcp", "port": "8080", "action": "accept"},
	}}
	got := Attribute(firewallInput([]Object{rule},
		sudoAt("2026-11-24T10:10:00Z", "alice", "/usr/sbin/ufw allow 8080/tcp"),
		sudoAt("2026-11-24T10:20:00Z", "bob", "/usr/bin/apt-get install nginx"),
		sudoAt("2026-11-24T10:30:00Z", "carol", "/usr/sbin/ufw allow 9090/tcp"),
		sudoAt("2026-11-24T09:00:00Z", "dave", "/usr/sbin/ufw allow 8080/tcp"),
	))
	a := got[0]
	if a.Confidence != v1alpha1.ConfidenceEvidence || len(a.Evidence) != 1 || a.Evidence[0].User != "alice" {
		t.Errorf("attribution = %+v, want alice's ufw command alone", a)
	}
}

// Without a command that names the rule, every firewall tool run in the
// period is evidence; a command of another program never is.
func TestFirewallRuleAttributionWithoutDetail(t *testing.T) {
	rule := Object{Kind: "FirewallRule", ID: "inet/filter/input/47a905839f68", Statuses: []map[string]any{
		{"backend": "nftables", "entry": "rule", "expression": "ip saddr 10.0.0.0/8 drop"},
	}}
	for _, tool := range FirewallTools {
		got := Attribute(firewallInput([]Object{rule}, sudoAt("2026-11-24T10:10:00Z", "alice", "/usr/sbin/"+tool+" something")))
		if got[0].Confidence != v1alpha1.ConfidenceEvidence {
			t.Errorf("%s: attribution = %+v, want evidence", tool, got[0])
		}
	}
	got := Attribute(firewallInput([]Object{rule}, sudoAt("2026-11-24T10:10:00Z", "bob", "/usr/bin/systemctl restart nginx")))
	if got[0].Confidence != v1alpha1.ConfidenceUnknown {
		t.Errorf("a non-firewall command attributed the rule: %+v", got[0])
	}
	// The tool is the program, not a word of another command's line.
	got = Attribute(firewallInput([]Object{rule}, sudoAt("2026-11-24T10:10:00Z", "bob", "/usr/bin/echo ufw")))
	if got[0].Confidence != v1alpha1.ConfidenceUnknown {
		t.Errorf("a command that only names ufw attributed the rule: %+v", got[0])
	}
}

// Keep receives the text of each sudo command with its keyed hash, and
// of no other record.
func TestKeepSudoCommands(t *testing.T) {
	file := Object{Kind: "File", ID: "/etc/a.conf", Statuses: []map[string]any{{"mode": "0644"}}}
	in := firewallInput([]Object{file},
		sudoAt("2026-11-24T10:10:00Z", "alice", "/usr/bin/sed -i s/a/b/ /etc/a.conf"))
	in.Events.Packages = []PackageEvent{{Source: "apt", At: ts("2026-11-24T10:05:00Z"), Name: "x", Action: "install", Cmdline: "apt-get install x"}}
	kept := map[string]string{}
	in.Keep = func(sealed, text string) { kept[sealed] = text }
	Attribute(in)
	want := "/usr/bin/sed -i s/a/b/ /etc/a.conf"
	if len(kept) != 1 || kept[testSeal(want)] != want {
		t.Errorf("kept = %v, want the sudo command alone under its keyed hash", kept)
	}
}
