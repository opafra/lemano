// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
)

func TestHints(t *testing.T) {
	tasks := []TaskResult{
		{Name: "Deploy", Action: "ansible.builtin.template", Args: map[string]string{"dest": "/etc/nginx/nginx.conf"}, Changed: true},
		{Name: "Unchanged", Action: "ansible.builtin.copy", Args: map[string]string{"dest": "/etc/same.conf"}},
		{Name: "Packages", Action: "ansible.builtin.apt", Args: map[string]string{"name": "nginx,curl"}, Changed: true},
		{Name: "Service", Action: "ansible.builtin.systemd", Args: map[string]string{"name": "nginx"}, Changed: true},
		{Name: "Sysctl", Action: "ansible.posix.sysctl", Args: map[string]string{"name": "vm.swappiness", "sysctl_file": "/etc/sysctl.d/99-x.conf"}, Changed: true},
		{Name: "Other collection", Action: "acme.tools.user", Args: map[string]string{"name": "bob", "path": "/etc/acme"}, Changed: true},
		{Name: "", Action: "ansible.builtin.file", Args: map[string]string{"path": "/srv/app/"}, Changed: true},
		{Name: "Relative", Action: "ansible.builtin.copy", Args: map[string]string{"dest": "relative.conf"}, Changed: true},
		{Name: "User", Action: "user", Args: map[string]string{"name": "deploy"}, Changed: true},
	}
	want := []v1alpha1.RunHint{
		{Path: "/etc/nginx/nginx.conf", Note: "Deploy"},
		{Object: "Package/nginx", Note: "Packages"},
		{Object: "Package/curl", Note: "Packages"},
		{Object: "Service/nginx", Note: "Service"},
		{Object: "Service/nginx.service", Note: "Service"},
		{Path: "/etc/sysctl.d/99-x.conf", Note: "Sysctl"},
		{Object: "Sysctl/vm.swappiness", Note: "Sysctl"},
		{Path: "/etc/acme", Note: "Other collection"},
		{Path: "/srv/app", Note: "ansible.builtin.file"},
		{Object: "User/deploy", Note: "User"},
	}
	if diff := cmp.Diff(want, Hints(tasks)); diff != "" {
		t.Errorf("Hints (-want +got):\n%s", diff)
	}
}

func TestHostTargets(t *testing.T) {
	ts := []v1alpha1.Target{
		{Metadata: v1alpha1.ObjectMeta{Name: "web-1"}},
		{Metadata: v1alpha1.ObjectMeta{Name: "web-2-ab12", Labels: map[string]string{ImportedHostLabel: "Web_2"}}},
		{Metadata: v1alpha1.ObjectMeta{Name: "db", Labels: map[string]string{ImportedHostLabel: "db1"}}},
	}
	mapped, missing := HostTargets([]string{"web-1", "Web_2", "db1", "db", "nowhere", "web-1"}, ts)
	want := [][2]string{{"web-1", "web-1"}, {"Web_2", "web-2-ab12"}, {"db1", "db"}, {"db", "db"}}
	if !slices.Equal(mapped, want) || !slices.Equal(missing, []string{"nowhere"}) {
		t.Errorf("mapped %v, missing %v; want %v and [nowhere]", mapped, missing, want)
	}
}
