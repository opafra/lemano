// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansibleinv

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/connector"
)

// liveOptions are the options of an import from a live inventory, whose
// passwords can be asked of Ansible again.
func liveOptions(inventories ...string) Options {
	o := testOptions
	o.References, o.Inventories = true, inventories
	return o
}

func convertHost(t *testing.T, name string, vars map[string]any, opts Options) (*Host, *Result) {
	t.Helper()
	res, err := Convert(&Inventory{Hosts: map[string]map[string]any{name: vars}, Groups: map[string]Group{}}, opts)
	if err != nil {
		t.Fatal(err)
	}
	return hostByName(res, name), res
}

func TestPasswordVariablesBecomeReferences(t *testing.T) {
	const pw = "dummy-not-a-secret-pw" //nolint:gosec // G101: a made-up password for the test
	h, res := convertHost(t, "Web_01", map[string]any{
		"ansible_password":        pw,
		"ansible_become_password": map[string]any{"__ansible_vault": "$ANSIBLE_VAULT;1.1;AES256\nxx"},
	}, liveOptions("../inv/hosts.yml", "web,db,"))
	if h == nil {
		t.Fatalf("no host: %+v", res)
	}
	const want = "ansible://Web_01?inventory=../inv/hosts.yml&inventory=web,db,"
	if h.Password != want || h.SudoPassword != want {
		t.Errorf("password, sudoPassword = %q, %q; want %q for both", h.Password, h.SudoPassword, want)
	}
	if !slices.Equal(h.PasswordVars, []string{"ansible_password", "ansible_become_password"}) {
		t.Errorf("variables = %v", h.PasswordVars)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("warnings = %+v", res.Warnings)
	}
	if len(res.Referenced) != 2 || res.Referenced[0].Variable != "ansible_become_password" || res.Referenced[1].Variable != "ansible_password" ||
		!strings.Contains(res.Referenced[0].Message, "at each run") {
		t.Errorf("referenced = %+v", res.Referenced)
	}
	b, _ := json.Marshal(res)
	if strings.Contains(string(b), "dummy-not") || strings.Contains(fmt.Sprintf("%+v", res), "dummy-not") {
		t.Errorf("a value reached the result: %s", b)
	}
}

func TestPasswordReferenceNeedsNoInventoryWhenAnsibleHasADefault(t *testing.T) {
	h, _ := convertHost(t, "web", map[string]any{"ansible_ssh_pass": "x"}, liveOptions())
	if h.Password != "ansible://web" || h.SudoPassword != "" {
		t.Errorf("password, sudoPassword = %q, %q", h.Password, h.SudoPassword)
	}
}

func TestEveryAliasOfAPasswordIsNamed(t *testing.T) {
	h, _ := convertHost(t, "web", map[string]any{
		"ansible_ssh_pass": "a", "ansible_ssh_password": "b", "ansible_become_pass": "c",
	}, liveOptions("hosts"))
	// Named from the one Ansible prefers to the one it prefers least.
	if !slices.Equal(h.PasswordVars, []string{"ansible_ssh_password", "ansible_ssh_pass", "ansible_become_pass"}) {
		t.Errorf("variables = %v", h.PasswordVars)
	}
	h, _ = convertHost(t, "web", map[string]any{"ansible_sudo_pass": "x"}, liveOptions("hosts"))
	if h.SudoPassword == "" || !slices.Equal(h.PasswordVars, []string{"ansible_sudo_pass"}) {
		t.Errorf("ansible_sudo_pass, which Ansible's sudo plugin reads, gave %+v", h)
	}
}

func TestReferenceNamesTheConfigurationFile(t *testing.T) {
	o := liveOptions("hosts")
	o.Config = "../ansible/ansible.cfg"
	h, _ := convertHost(t, "web", map[string]any{"ansible_password": "x"}, o)
	if want := "ansible://web?config=../ansible/ansible.cfg&inventory=hosts"; h.Password != want {
		t.Errorf("password = %q, want %q", h.Password, want)
	}
}

func TestEmptyPasswordsAreIgnoredAsAnsibleIgnoresThem(t *testing.T) {
	h, res := convertHost(t, "web", map[string]any{"ansible_password": "", "ansible_become_password": nil}, liveOptions("hosts"))
	if h.Password != "" || h.SudoPassword != "" || len(res.Warnings) != 0 || len(res.Referenced) != 0 {
		t.Errorf("%+v, %+v", h, res)
	}
}

func TestSavedOutputGivesNoReferenceOnlyAWarning(t *testing.T) {
	h, res := convertHost(t, "web", map[string]any{"ansible_password": "x", "ansible_become_pass": "y"}, testOptions)
	if h.Password != "" || h.SudoPassword != "" || len(res.Referenced) != 0 {
		t.Errorf("%+v, %+v", h, res)
	}
	if got := warningsOf(res, "web"); !slices.Equal(got, []string{
		"ansible_become_pass: is set and is never stored", "ansible_password: is set and is never stored",
	}) {
		t.Errorf("warnings = %q", got)
	}
}

func TestSudoPasswordIsNotReferencedWhenThePrivilegeIsUser(t *testing.T) {
	h, res := convertHost(t, "web", map[string]any{"ansible_become": false, "ansible_become_password": "x", "ansible_password": "y"}, liveOptions("hosts"))
	if h.SudoPassword != "" || h.Password == "" || !h.PrivilegeUser {
		t.Errorf("%+v", h)
	}
	got := warningsOf(res, "web")
	if len(got) != 1 || !strings.HasPrefix(got[0], "ansible_become_password: is set and is never stored: the privilege is user") {
		t.Errorf("warnings = %q", got)
	}
}

func TestAHostNameAnsibleReadsAsAPatternGetsNoReference(t *testing.T) {
	// Hosts whose names are not valid target names are renamed; what
	// matters is that the reference never names the pattern.
	for _, name := range []string{"a:b", "web*", "a,b", "web 1", "x!y"} {
		h, res := convertHost(t, name, map[string]any{"ansible_password": "x"}, liveOptions("hosts"))
		if h == nil {
			continue // not importable at all is fine
		}
		if h.Password != "" || len(res.Referenced) != 0 {
			t.Errorf("host %q got the reference %q", name, h.Password)
		}
		if got := warningsOf(res, name); !strings.Contains(strings.Join(got, "|"), "reads as a pattern") {
			t.Errorf("host %q warnings = %q", name, got)
		}
	}
}

func TestOtherSecretVariablesAreStillOnlyNamed(t *testing.T) {
	h, res := convertHost(t, "web", map[string]any{
		"ansible_sudo_password": "x", "ansible_su_pass": "y", "ansible_private_key_passphrase": "z",
	}, liveOptions("hosts"))
	if h.Password != "" || h.SudoPassword != "" || len(res.Warnings) != 3 {
		t.Errorf("%+v, %+v", h, res.Warnings)
	}
}

func TestReferenceRendersAndReadsBack(t *testing.T) {
	h, _ := convertHost(t, "Web_01", map[string]any{"ansible_password": "x", "ansible_become_password": "y"}, liveOptions("inv/a b.yml"))
	text, err := renderHost(h)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "password: ansible://Web_01?inventory=inv/a%20b.yml") ||
		!strings.Contains(text, "sudoPassword: ansible://Web_01?inventory=inv/a%20b.yml") {
		t.Errorf("document:\n%s", text)
	}
}

func TestReferenceSource(t *testing.T) {
	for _, tc := range []struct{ inv, cwd, dir, want string }{
		{"inv/hosts.yml", "/work", "/work/targets", "../inv/hosts.yml"},
		{"inv/hosts.yml", "/work", "/work", "inv/hosts.yml"},
		{"/etc/ansible/hosts", "/work", "/work/targets", "../../etc/ansible/hosts"},
		{"inv", "/work", "", "/work/inv"},
		{"/etc/ansible/hosts", "/work", "", "/etc/ansible/hosts"},
		{"web,db,", "/work", "/work/targets", "web,db,"},
		{"~/inv", "/work", "/work/targets", "~/inv"},
		{"inv", "", "/work/targets", "inv"},
		{"./inv/../inv/h.yml", "/work", "/work", "inv/h.yml"},
	} {
		if got := referenceSource(tc.inv, tc.cwd, tc.dir); got != tc.want {
			t.Errorf("referenceSource(%q, %q, %q) = %q, want %q", tc.inv, tc.cwd, tc.dir, got, tc.want)
		}
	}
}

// TestReferenceSourceReadsBackAsTheSameFile checks that the source written
// relative to the target file's directory reaches the file the import ran
// against.
func TestReferenceSourceReadsBackAsTheSameFile(t *testing.T) {
	cwd, dir := "/work", "/work/targets/prod"
	src := referenceSource("inv/hosts.yml", cwd, dir)
	ref, err := connector.ParseSecretRef(connector.SecretRef{Kind: connector.SecretAnsible, Value: "web", Inventories: []string{src}}.String())
	if err != nil {
		t.Fatal(err)
	}
	if got := filepath.ToSlash(filepath.Join(dir, ref.Inventories[0])); got != "/work/inv/hosts.yml" {
		t.Errorf("the reference reaches %s", got)
	}
}
