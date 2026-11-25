// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/testutil"
)

func cronIn(file, user, command string, id byte) testutil.Object {
	return testutil.Object{Kind: "Cron", ID: file + "/" + strings.Repeat(string(id), 64), Fields: [][2]string{
		{"source", "cron.d"}, {"user", user}, {"file", file}, {"schedule", "0 3 * * *"}, {"command", command},
	}}
}

func sudoRuleIn(file, command string) testutil.Object {
	return testutil.Object{Kind: "SudoRule", ID: file, Fields: [][2]string{
		{"entries", "1"}, {"rules.0.users.0", "alice"}, {"rules.0.hosts.0", "ALL"}, {"rules.0.nopasswd", "false"}, {"rules.0.commands.0", command},
	}}
}

func commandsHarness(t *testing.T) *harness {
	t.Helper()
	h := newBuiltinHarness(t)
	h.host("web-07", inventory(
		fileWithMode("/etc/cron.d/backup", "0644", []byte("x\n")),
		fileWithMode("/etc/cron.d/private", "0600", []byte("x\n")),
		fileWithMode("/etc/cron.d/leaky", "0644", []byte("x\n")),
		fileWithMode("/etc/sudoers.d/readable", "0644", []byte("x\n")),
		fileWithMode("/etc/sudoers.d/ops", "0440", []byte("x\n")),
		cronIn("/etc/cron.d/backup", "root", "/usr/local/bin/backup --all", 'a'),
		cronIn("/etc/cron.d/private", "root", "/usr/local/bin/private-job", 'b'),
		cronIn("/etc/cron.d/leaky", "root", "/usr/local/bin/sync --password=hunter2-value", 'c'),
		sudoRuleIn("/etc/sudoers.d/readable", "/usr/bin/systemctl restart nginx"),
		sudoRuleIn("/etc/sudoers.d/ops", "/usr/bin/systemctl restart app"),
	), contentResponse(
		testutil.Content{Path: "/etc/cron.d/backup", Data: []byte("x\n")},
		testutil.Content{Path: "/etc/cron.d/private", Data: []byte("x\n")},
		testutil.Content{Path: "/etc/cron.d/leaky", Data: []byte("x\n")},
		testutil.Content{Path: "/etc/sudoers.d/readable", Data: []byte("x\n")},
		testutil.Content{Path: "/etc/sudoers.d/ops", Data: []byte("x\n")},
	))
	h.discoverFull(t, target("web-07", nil))
	return h
}

func declaredCron(t *testing.T, d *v1alpha1.Declaration, file string) v1alpha1.DeclaredResource {
	t.Helper()
	for _, r := range resources(d) {
		if r.Kind == "Cron" && strings.HasPrefix(r.Name, file+"/") {
			return r
		}
	}
	t.Fatalf("no cron of %s", file)
	return v1alpha1.DeclaredResource{}
}

// A command is written when the file that holds it is readable by every
// user and the text looks like no secret; any other is left out, with the
// reason.
func TestDeclarationShowsCommandsOfReadableFiles(t *testing.T) {
	h := commandsHarness(t)
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	if got := declaredCron(t, d, "/etc/cron.d/backup").Spec["command"]; got != "/usr/local/bin/backup --all" {
		t.Errorf("command of a world-readable file = %v", got)
	}
	private := declaredCron(t, d, "/etc/cron.d/private")
	if _, ok := private.Spec["command"]; ok {
		t.Errorf("command of a 0600 file is written: %v", private.Spec)
	}
	if got := strings.Join(private.Comments, "\n"); !strings.Contains(got, "command left out: /etc/cron.d/private is not readable by every user") {
		t.Errorf("comments of the private cron = %q", got)
	}
	leaky := declaredCron(t, d, "/etc/cron.d/leaky")
	if _, ok := leaky.Spec["command"]; ok {
		t.Errorf("a command that looks like a secret is written: %v", leaky.Spec)
	}
	if got := strings.Join(leaky.Comments, "\n"); !strings.Contains(got, "command left out: its text was not kept (too long, looks like a secret, or read before texts were kept)") || strings.Contains(got, "hunter2") {
		t.Errorf("comments of the leaky cron = %q", got)
	}
	b, _ := json.Marshal(d)
	all := string(b) + strings.Join(d.Head, "\n")
	for _, r := range resources(d) {
		all += strings.Join(r.Comments, "\n")
	}
	for _, secret := range []string{"hunter2", "hmac-sha256"} {
		if strings.Contains(all, secret) {
			t.Errorf("the declaration holds %q", secret)
		}
	}
}

// The commands of a sudo rule are written whoever can read the file that
// holds them, as the commands of a change's cause are shown, unless they
// look like a secret.
func TestDeclarationShowsSudoCommands(t *testing.T) {
	h := commandsHarness(t)
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{
		"/etc/sudoers.d/readable": "/usr/bin/systemctl restart nginx",
		"/etc/sudoers.d/ops":      "/usr/bin/systemctl restart app",
	} {
		r := resourceOf(t, d, "SudoRule", file)
		if got, _ := r.Spec["commands"].([]any); len(got) != 1 || got[0] != want {
			t.Errorf("%s: commands = %v", file, r.Spec)
		}
		if len(r.Comments) != 0 {
			t.Errorf("%s: comments = %v", file, r.Comments)
		}
	}
	// A command that looks like a secret is left out with the reason.
	h = newBuiltinHarness(t)
	h.host("web-07", inventory(sudoRuleIn("/etc/sudoers.d/leaky", "/usr/local/bin/sync --password=hunter2-value")))
	h.discoverFull(t, target("web-07", nil))
	d, err = h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	leaky := resourceOf(t, d, "SudoRule", "/etc/sudoers.d/leaky")
	if _, ok := leaky.Spec["commands"]; ok {
		t.Errorf("a command that looks like a secret is written: %v", leaky.Spec)
	}
	if got := strings.Join(leaky.Comments, "\n"); !strings.Contains(got, "commands left out: its text was not kept (too long, looks like a secret, or read before texts were kept)") || strings.Contains(got, "hunter2") {
		t.Errorf("comments = %q", got)
	}
}

// A command whose text was not kept (a text too long to keep stands for
// a record read before texts were kept) is left out, and the declaration
// says so.
func TestDeclarationCommandNotKept(t *testing.T) {
	h := newBuiltinHarness(t)
	h.host("web-07", inventory(
		fileWithMode("/etc/cron.d/long", "0644", []byte("x\n")),
		cronIn("/etc/cron.d/long", "root", "echo "+strings.Repeat("a", 70<<10), 'd'),
	), contentResponse(testutil.Content{Path: "/etc/cron.d/long", Data: []byte("x\n")}))
	h.discoverFull(t, target("web-07", nil))
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	long := declaredCron(t, d, "/etc/cron.d/long")
	if _, ok := long.Spec["command"]; ok {
		t.Errorf("a command without its kept text is written")
	}
	if got := strings.Join(long.Comments, "\n"); !strings.Contains(got, "command left out: its text was not kept (too long, looks like a secret, or read before texts were kept)") {
		t.Errorf("comments = %q", got)
	}
}

// The options of a mount in the table are written when the table is
// readable by every user, and not otherwise.
func TestDeclarationMountOptionsFollowTheTable(t *testing.T) {
	for _, c := range []struct {
		mode string
		want bool
	}{{"0644", true}, {"0600", false}} {
		h := newBuiltinHarness(t)
		h.host("web-07", inventory(
			fileWithMode("/etc/fstab", c.mode, []byte("x\n")),
			testutil.Object{Kind: "Mount", ID: "/data", Fields: [][2]string{
				{"inFstab", "true"}, {"mounted", "true"},
				{"fstab.device", "/dev/sdb1"}, {"fstab.fstype", "ext4"}, {"fstab.options", "noatime,nodev"}, {"fstab.dump", "0"}, {"fstab.pass", "2"},
				{"live.device", "/dev/sdb1"}, {"live.fstype", "ext4"}, {"live.options", "rw,noatime,nodev"},
			}},
		), contentResponse(testutil.Content{Path: "/etc/fstab", Data: []byte("x\n")}))
		h.discoverFull(t, target("web-07", nil))
		d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
		if err != nil {
			t.Fatal(err)
		}
		m := resourceOf(t, d, "Mount", "/data")
		got, shown := m.Spec["options"]
		if shown != c.want || shown && got != "noatime,nodev" {
			t.Errorf("fstab mode %s: options = %v, shown %v, want shown %v", c.mode, got, shown, c.want)
		}
		if !c.want && !strings.Contains(strings.Join(m.Comments, "\n"), "options left out: /etc/fstab is not readable by every user") {
			t.Errorf("comments = %v", m.Comments)
		}
	}
}

func firewall(chain, expression string, extra ...[2]string) testutil.Object {
	fields := [][2]string{{"backend", "nftables"}, {"entry", "rule"}, {"family", "ip"}, {"table", "filter"}, {"chain", chain}, {"expression", expression}}
	return testutil.Object{Kind: "FirewallRule", ID: "ip/filter/" + chain + "/" + strings.ReplaceAll(expression, " ", "-"), Fields: append(fields, extra...)}
}

// Rules a container engine creates are counted in the head, not listed;
// the state still lists them, and a rule of the administrator's is
// declared.
func TestDeclarationCountsContainerEngineRules(t *testing.T) {
	h := newBuiltinHarness(t)
	h.host("web-07", inventory(
		firewall("input", "tcp dport 22", [2]string{"action", "accept"}, [2]string{"comment", "ssh"}),
		firewall("DOCKER", "iifname != docker0 tcp dport 8080", [2]string{"action", "accept"}),
		firewall("FORWARD", "oifname docker0 jump DOCKER", [2]string{"action", "jump"}),
		firewall("FORWARD", "jump DOCKER-USER", [2]string{"action", "jump"}),
		firewall("DOCKER-USER", "tcp dport 3306 drop", [2]string{"action", "drop"}),
		firewall("NETAVARK-1D8721804F16F", "ip saddr 10.89.0.0/24", [2]string{"action", "accept"}),
		firewall("NETAVARK_FORWARD", "ct state established", [2]string{"action", "accept"}),
		firewall("input", "jump KUBE-FIREWALL", [2]string{"action", "jump"}),
		testutil.Object{Kind: "FirewallRule", ID: "ip/docker-bridges/filter-FORWARD/", Fields: [][2]string{
			{"backend", "nftables"}, {"entry", "policy"}, {"family", "ip"}, {"table", "docker-bridges"}, {"chain", "filter-FORWARD"}, {"policy", "accept"},
		}},
	))
	h.discoverFull(t, target("web-07", nil))
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, r := range resources(d) {
		if r.Kind == "FirewallRule" {
			kept = append(kept, strings.TrimPrefix(r.Name, "ip/filter/"))
		}
	}
	if len(kept) != 5 {
		t.Errorf("declared firewall rules = %v, want the administrator's: ssh, the DOCKER-USER chain's rule, and the rules of engines that are not listed (netavark, KUBE)", kept)
	}
	head := strings.Join(d.Head, "\n")
	if !strings.Contains(head, "FirewallRule 4: declared by the container engine, not on the host") {
		t.Errorf("head does not count the engine's rules:\n%s", head)
	}
	if l := readableObjects(t, h, "FirewallRule"); len(l.Items) != 9 {
		t.Errorf("state lists %d firewall rules, want all 9", len(l.Items))
	}
}
