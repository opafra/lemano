// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/integrations/ansible/command"
)

// swapFile is the swap file the test makes; a container cannot turn it
// on, so the lab covers what needs no activation.
const swapFile = "/var/lemano-e2e-swap"

// TestSwapRead reads the Swap kind on every lab host. The hosts are
// containers with no swap of their own: the swaps the kernel lists are
// the machine's that runs them, and are left out.
func TestSwapRead(t *testing.T) {
	t.Parallel()
	forEachHost(t, func(t *testing.T, h labHost) {
		res := runReadStep(t, h, "Swap", h.hasSudo())
		if len(res.errors) != 0 {
			t.Errorf("errors = %+v, want none", res.errors)
		}
		if len(res.objects) != 0 {
			t.Errorf("objects = %v, want none: the lab's hosts have no swap of their own", res.ids())
		}
	})
}

// TestSwapFile records a small swap file listed in fstab, finds it
// forgotten by a playbook that does not manage it, exports it, checks the
// host against the exported project (in sync), then removes it and
// checks again (missing). The host has Python, which the play's modules
// need.
func TestSwapFile(t *testing.T) {
	t.Parallel()
	requirePlaybook(t)
	lab := newRevertLab(t)
	leaseExclusive(t, hostRevertRocky)
	h := lab.host(t, hostRevertRocky, nil)
	const saved = "/root/.fstab-lemano-e2e-swap"
	h.cleanup(fmt.Sprintf(`rm -f %[1]s
if [ -f %[2]s ]; then cat %[2]s >/etc/fstab; rm -f %[2]s; else rm -f /etc/fstab; fi`, swapFile, saved))
	h.root(fmt.Sprintf(`[ ! -f /etc/fstab ] || cp -p /etc/fstab %[2]s
dd if=/dev/zero of=%[1]s bs=1M count=4 2>/dev/null
chmod 0600 %[1]s
mkswap %[1]s >/dev/null
printf '%%s none swap sw 0 0\n' %[1]s >>/etc/fstab`, swapFile, saved))

	e := newEnv(t)
	key := credentialPath(t, h.target.Credential)
	w := newRecordWorld(t, e, fmt.Sprintf("all:\n  vars:\n    ansible_user: lemano\n    ansible_ssh_private_key_file: %s\n  hosts:\n    rec:\n      ansible_host: %s\n", key, h.target.Host))
	e.setenv("ANSIBLE_CONFIG", filepath.Join(w.dir, "ansible.cfg"))
	e.setenv("ANSIBLE_NOCOLOR", "1")
	inv := filepath.Join(w.dir, "hosts.yml")
	w.write("one.yml", "- hosts: rec\n  gather_facts: false\n  tasks:\n    - name: Read the hostname\n      ansible.builtin.stat:\n        path: /etc/hostname\n")

	id := "Swap/" + swapFile
	r := e.expect(0, "ansible", "check", "--accept-new-host-key", filepath.Join(w.dir, "one.yml"), "-i", inv)
	t.Logf("lemano ansible check one.yml:\n%s", r.Stdout)
	if want := "  forgotten " + id + "  a swap in /etc/fstab"; !strings.Contains(r.Stdout, want) {
		t.Errorf("the check lacks %q", want)
	}

	out := filepath.Join(w.dir, "exported")
	e.expect(0, "ansible", "export", "-i", inv, "--limit", "rec", "--out", out)
	hv := readFile(t, filepath.Join(out, "host_vars", "rec.yml"))
	t.Logf("host_vars/rec.yml:\n%s", hv)
	for _, want := range []string{"path: " + swapFile, "size_mib: 4", "opts: sw"} {
		if !strings.Contains(hv, want) {
			t.Errorf("host_vars lack %q", want)
		}
	}
	tasks := readFile(t, filepath.Join(out, "roles", "system", "tasks", "main.yml"))
	for _, want := range []string{"creates: '{{ item.path }}'", "- mkswap", "- swapon", "fstype: swap"} {
		if !strings.Contains(tasks, want) {
			t.Errorf("the system role lacks %q:\n%s", want, tasks)
		}
	}

	state := func() string {
		t.Helper()
		rj := e.expect(0, "ansible", "check", filepath.Join(out, "site.yml"), "-i", inv, "--tags", "role_system", "-o", "json")
		var report command.CheckReport
		if err := json.Unmarshal([]byte(rj.Stdout), &report); err != nil {
			t.Fatalf("%v:\n%s", err, rj.Stdout)
		}
		return objectStates(t, report)[id]
	}
	if st := state(); st != "inSync" {
		t.Errorf("against the export: %s is %q, want inSync", id, st)
	}

	h.root(fmt.Sprintf(`sed -i '\|^%[1]s |d' /etc/fstab
rm -f %[1]s`, swapFile))
	if st := state(); st != "missing" {
		t.Errorf("after its removal: %s is %q, want missing", id, st)
	}
}
