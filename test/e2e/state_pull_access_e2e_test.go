// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/opafra/lemano/internal/kinds"
)

// decl names the account, the files and the table the test below adds to
// the host and takes away again.
const (
	declUser   = "lemanodecl"
	declSudoer = "/etc/sudoers.d/lemano-decl"
	declTable  = "lemano_decl"
	declSaved  = "/var/tmp/lemano-decl-ufw.tar"
	declSecret = "hunter2value-e2e"
)

// declToken is made when the test runs, so that the source holds no token
// of the form the rules look for.
var declToken = "ghp_" + strings.Repeat("a", 36)

// TestStatePullDeclaresAccessAndFirewall sets up on a host what a reader of
// a declaration looks for first, reads it and pulls the declaration: an
// authorized key with options, a forced command that holds a secret, a
// sudoers file of several rules with aliases, a line of /etc/crontab, ufw
// defaults, a limit rule, rules that name an interface and an nftables
// chain with a drop policy. Each is declared, in its own shape; what looks
// like a secret is left out, named, and never written.
//
// ufw is turned on in its configuration only, after its rules are written,
// so its rules are read but nothing is loaded into the kernel, which every
// container shares. The test puts every file back and takes the table out.
func TestStatePullDeclaresAccessAndFirewall(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	leaseExclusive(t, hostRevertUbuntu)
	r := newRevertCLI(t, hostRevertUbuntu, "", nil)
	h := r.h.with(t)
	set, err := kinds.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	h.cleanup("userdel -r " + declUser + " 2>/dev/null || true\n" +
		"rm -f " + declSudoer + " /tmp/lemano-decl-*\n" +
		"sed -i '/lemano-decl/d' /etc/crontab\n" +
		"nft delete table inet " + declTable + " 2>/dev/null || true\n" +
		"if [ -f " + declSaved + " ]; then rm -rf /etc/ufw; tar -C /etc -xpf " + declSaved + "; rm -f " + declSaved + "; fi")

	h.root("tar -C /etc -cpf " + declSaved + " ufw default/ufw")
	h.root("useradd -m -s /bin/sh " + declUser + " && install -d -m 0700 -o " + declUser + " -g " + declUser + " /home/" + declUser + "/.ssh\n" +
		"ssh-keygen -q -t ed25519 -N '' -C one -f /tmp/lemano-decl-k1 && ssh-keygen -q -t ed25519 -N '' -C two -f /tmp/lemano-decl-k2")
	blob := func(n string) string {
		return strings.TrimSpace(h.root("cut -d' ' -f2 /tmp/lemano-decl-k" + n + ".pub"))
	}
	one, two := blob("1"), blob("2")
	keys := "/home/" + declUser + "/.ssh/authorized_keys"
	h.root("{ printf '%s\\n' 'from=\"10.0.0.0/8\",no-pty,command=\"/usr/local/bin/lemano-decl-ok --flag\",environment=\"LEMANO_TZ=UTC\" ssh-ed25519 " + one + " decl@e2e'\n" +
		"printf '%s\\n' 'command=\"/usr/local/bin/lemano-decl-sync --password=" + declSecret + "\" ssh-ed25519 " + two + " decl-secret'\n" +
		"} > " + keys + " && chown " + declUser + ":" + declUser + " " + keys + " && chmod 0600 " + keys)

	h.root("cat > /tmp/lemano-decl-sudoers <<'EOF'\n" +
		"Defaults:" + declUser + " env_keep += \"LEMANO_DECL\"\n" +
		"User_Alias DECLADMINS = " + declUser + ", root\n" +
		"Cmnd_Alias DECLSVC = /usr/bin/systemctl restart ssh, /usr/bin/systemctl reload ssh\n" +
		"Cmnd_Alias DECLPUSH = /usr/local/bin/lemano-decl-push " + declToken + "\n" +
		"DECLADMINS ALL = (root) NOPASSWD: DECLSVC\n" +
		"%" + declUser + " ALL = (ALL:ALL) SETENV: /usr/bin/journalctl, DECLPUSH\n" +
		"EOF\n" +
		"visudo -cf /tmp/lemano-decl-sudoers && install -m 0440 -o root -g root /tmp/lemano-decl-sudoers " + declSudoer)
	h.root("printf '%s\\n' '29 4 * * * root /usr/local/bin/lemano-decl-cron --quiet' >> /etc/crontab")

	// ufw changes the kernel's firewall as soon as its configuration says
	// it is enabled, so its rules are written first, while it is off, and
	// the configuration is changed last, with no ufw command after it.
	h.root("ufw default reject incoming >/dev/null && ufw limit 2222/tcp >/dev/null && ufw allow in on lo >/dev/null && " +
		"ufw route allow proto tcp from 10.1.0.0/16 to any port 80 >/dev/null")
	h.root("nft -f - <<'EOF'\n" +
		"table inet " + declTable + " {\n" +
		"\tchain input {\n\t\ttype filter hook input priority 0; policy accept;\n" +
		"\t\tiifname \"lo\" accept\n\t\tct state established,related accept\n\t\ttcp dport 22 accept\n\t}\n" +
		"\tchain forward {\n\t\ttype filter hook forward priority 0; policy drop;\n\t}\n}\nEOF")
	h.root("sed -i 's/^ENABLED=.*/ENABLED=yes/' /etc/ufw/ufw.conf")

	r.discover()
	doc := r.e.expect(0, "state", "pull", hostRevertUbuntu).Stdout
	t.Logf("declaration (excerpt):\n%s", declExcerpt(doc))
	var d declarationOutput
	if err := yaml.Unmarshal([]byte(doc), &d); err != nil {
		t.Fatalf("not YAML: %v", err)
	}
	if strings.Contains(doc, declSecret) || strings.Contains(doc, declToken) || strings.Contains(doc, "hmac-sha256:") {
		t.Error("the declaration holds a secret or a keyed hash")
	}
	find := func(kind string, match func(declaredResource) bool) (declaredResource, bool) {
		for _, res := range d.expand() {
			if res.Kind == kind && match(res) {
				return res, true
			}
		}
		return declaredResource{}, false
	}
	for _, res := range d.expand() {
		k, ok := set.Get(res.Kind)
		if !ok {
			t.Errorf("unknown kind %s", res.Kind)
			continue
		}
		if err := k.ValidateSpec(res.Spec); err != nil {
			t.Errorf("%s %s: %v", res.Kind, res.Name, err)
		}
	}

	// The keys: the whole key with its comment and options; the one whose
	// forced command holds a secret keeps its key and loses that option.
	withKey := func(blob string) func(declaredResource) bool {
		return func(res declaredResource) bool {
			k, _ := res.Spec["key"].(string)
			return res.Spec["user"] == declUser && strings.HasSuffix(k, " "+blob)
		}
	}
	if res, ok := find("SshAuthorizedKey", withKey(one)); !ok {
		t.Error("the first key is not declared whole")
	} else {
		want := []any{`from="10.0.0.0/8"`, "no-pty", `command="/usr/local/bin/lemano-decl-ok --flag"`, `environment="LEMANO_TZ=UTC"`}
		if got, _ := res.Spec["options"].([]any); !equalAny(got, want) || res.Spec["comment"] != "decl@e2e" || res.Spec["key"] != "ssh-ed25519 "+one {
			t.Errorf("first key = %v, want its options %v", res.Spec, want)
		}
	}
	if res, ok := find("SshAuthorizedKey", withKey(two)); !ok {
		t.Error("the second key is not declared")
	} else if opts, _ := res.Spec["options"].([]any); len(opts) != 0 {
		t.Errorf("second key options = %v, want its secret command left out", opts)
	}
	if !strings.Contains(doc, "option command left out: its text was not kept (too long, looks like a secret, or read before texts were kept)") {
		t.Error("no comment names the forced command that was left out")
	}

	// The sudoers file: defaults, aliases and rules in the order of the file.
	if res, ok := find("SudoRule", func(res declaredResource) bool { return res.Name == declSudoer }); !ok {
		t.Error("the sudoers file is not declared")
	} else {
		rules, _ := res.Spec["rules"].([]any)
		aliases, _ := res.Spec["aliases"].([]any)
		defaults, _ := res.Spec["defaults"].([]any)
		if len(rules) != 2 || len(aliases) != 3 || len(defaults) != 1 || res.Spec["users"] != nil {
			t.Errorf("sudoers file = %v, want 1 Defaults line, 3 aliases and 2 rules", res.Spec)
		}
	}
	if !strings.Contains(doc, "alias DECLPUSH: 1 command left out: its text was not kept (too long, looks like a secret, or read before texts were kept)") {
		t.Error("no comment names the command that was left out of the alias")
	}

	// The system crontab.
	if res, ok := find("Cron", func(res declaredResource) bool {
		return res.Spec["command"] == "/usr/local/bin/lemano-decl-cron --quiet"
	}); !ok {
		t.Error("the line of /etc/crontab is not declared")
	} else if res.Spec["location"] != "crontab" || res.Spec["user"] != "root" || res.Spec["minute"] != "29" || res.Spec["hour"] != "4" {
		t.Errorf("crontab line = %v", res.Spec)
	}

	// Policies, limit and the rules the tuple cannot say.
	policy := func(name, want, direction string) {
		t.Helper()
		res, ok := find("FirewallRule", func(res declaredResource) bool { return res.Name == name })
		if !ok {
			t.Errorf("the default policy %s is not declared", name)
			return
		}
		if res.Spec["policy"] != want || res.Spec["direction"] != direction || res.Spec["action"] != nil {
			t.Errorf("%s = %v, want policy %s, direction %s", name, res.Spec, want, direction)
		}
	}
	policy("inet/"+declTable+"/forward/", "drop", "forward")
	policy("inet/"+declTable+"/input/", "accept", "in")
	policy("ufw/incoming/", "reject", "in")
	if _, ok := find("FirewallRule", func(res declaredResource) bool {
		return res.Spec["backend"] == "ufw" && res.Spec["action"] == "limit" && res.Spec["port"] == "2222"
	}); !ok {
		t.Error("the ufw limit rule is not declared with its action")
	}
	// ufw rules are written by fields, never by the tuple text ufw stores.
	if _, ok := find("FirewallRule", func(res declaredResource) bool {
		return res.Spec["backend"] == "ufw" && res.Spec["interface"] == "lo" && res.Spec["direction"] == "in" && res.Spec["expression"] == nil
	}); !ok {
		t.Error("the ufw rule on the loopback interface is not declared by its fields")
	}
	if _, ok := find("FirewallRule", func(res declaredResource) bool {
		return res.Spec["backend"] == "ufw" && res.Spec["route"] == true && res.Spec["port"] == "80" && res.Spec["source"] == "10.1.0.0/16"
	}); !ok {
		t.Error("the ufw route rule is not declared by its fields")
	}
	for _, res := range d.expand() {
		if res.Spec["backend"] == "ufw" && res.Spec["expression"] != nil {
			t.Errorf("%s: a ufw rule is declared by its tuple text: %v", res.Name, res.Spec)
		}
		// Docker's nat chains accept by default: counted.
		if strings.HasPrefix(res.Name, "ip/nat/") && strings.HasSuffix(res.Name, "/") {
			t.Errorf("%s: the default accept policy of a nat chain is declared", res.Name)
		}
	}
	if _, ok := find("FirewallRule", func(res declaredResource) bool {
		e, _ := res.Spec["expression"].(string)
		return strings.Contains(e, "ct state") && res.Spec["action"] == "accept"
	}); !ok {
		t.Error("the nftables rule on the connection state is not declared by its expression")
	}
	if strings.Contains(doc, "which a rule does not declare") {
		t.Error("the head still counts default policies")
	}
}

// equalAny reports whether two lists of values are equal.
func equalAny(a, b []any) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// declExcerpt keeps the head and the resources of the kinds the test above
// is about, for the log.
func declExcerpt(doc string) string {
	var out []string
	keep := false
	for _, l := range strings.Split(doc, "\n") {
		if strings.HasPrefix(l, "    - kind: ") {
			switch strings.TrimPrefix(l, "    - kind: ") {
			case "SshAuthorizedKey", "SudoRule", "Cron", "FirewallRule":
				keep = true
			default:
				keep = false
			}
		}
		if keep || strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}
