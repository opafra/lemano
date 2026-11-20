// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/opafra/lemano/api/v1alpha1"
)

// orderHost is a host whose exported services are roles, with the
// given Service objects as its records.
func orderHost(roles []string, items ...v1alpha1.ObjectItem) *hostExport {
	h := &hostExport{roles: map[string]*roleHost{}, order: readUnitOrder(items)}
	for _, r := range roles {
		h.role(r).service = &serviceItem{Unit: r}
	}
	return h
}

func orderUnit(id string, after, before []any) v1alpha1.ObjectItem {
	st := map[string]any{"activeState": "active"}
	if after != nil {
		st["after"] = after
	}
	if before != nil {
		st["before"] = before
	}
	return obj("Service", id, st)
}

func TestServiceRoleOrder(t *testing.T) {
	cases := []struct {
		name        string
		hosts       []*hostExport
		want, names []string
	}{{
		name: "after",
		hosts: []*hostExport{orderHost([]string{"alpha", "beta"},
			orderUnit("alpha", []any{"beta.service"}, nil), orderUnit("beta", nil, nil))},
		want: []string{"beta", "alpha"},
	}, {
		name: "before",
		hosts: []*hostExport{orderHost([]string{"alpha", "beta"},
			orderUnit("beta", nil, []any{"alpha.service"}), orderUnit("alpha", nil, nil))},
		want: []string{"beta", "alpha"},
	}, {
		name: "through a service that is not exported",
		hosts: []*hostExport{orderHost([]string{"alpha", "beta"},
			orderUnit("alpha", []any{"middle.service"}, nil), orderUnit("middle", []any{"beta.service"}, nil), orderUnit("beta", nil, nil))},
		want: []string{"beta", "alpha"},
	}, {
		name: "unrelated roles by name",
		hosts: []*hostExport{orderHost([]string{"gamma", "alpha", "beta"},
			orderUnit("gamma", nil, []any{"alpha.service"}), orderUnit("beta", []any{"other.service"}, nil))},
		want: []string{"beta", "gamma", "alpha"},
	}, {
		name: "relations from two hosts",
		hosts: []*hostExport{
			orderHost([]string{"alpha", "beta"}, orderUnit("alpha", []any{"beta.service"}, nil)),
			orderHost([]string{"beta", "gamma"}, orderUnit("beta", []any{"gamma.service"}, nil)),
		},
		want: []string{"gamma", "beta", "alpha"},
	}, {
		name: "a cycle",
		hosts: []*hostExport{orderHost([]string{"alpha", "beta", "gamma", "zeta"},
			orderUnit("alpha", []any{"gamma.service"}, nil), orderUnit("gamma", []any{"beta.service"}, nil),
			orderUnit("beta", []any{"alpha.service", "zeta.service"}, nil))},
		want:  []string{"zeta", "alpha", "beta", "gamma"},
		names: []string{"alpha", "beta", "gamma"},
	}, {
		name:  "no ordering in the records",
		hosts: []*hostExport{orderHost([]string{"beta", "alpha"}, orderUnit("alpha", nil, nil), orderUnit("beta", nil, nil))},
		want:  []string{"alpha", "beta"},
		names: []string{"alpha", "beta"},
	}, {
		name: "one host without ordering",
		hosts: []*hostExport{
			orderHost([]string{"alpha", "beta"}, orderUnit("alpha", []any{"beta.service"}, nil)),
			orderHost([]string{"gamma"}, orderUnit("gamma", nil, nil)),
		},
		want:  []string{"beta", "alpha", "gamma"},
		names: []string{"gamma"},
	}}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var roles []string
			for _, h := range c.hosts {
				for r := range h.roles {
					if !slices.Contains(roles, r) {
						roles = append(roles, r)
					}
				}
			}
			got, names := serviceRoleOrder(roles, c.hosts)
			if !slices.Equal(got, c.want) {
				t.Errorf("order = %q, want %q", got, c.want)
			}
			if !slices.Equal(names, c.names) {
				t.Errorf("by name = %q, want %q", names, c.names)
			}
		})
	}
}

// A service's role stays between the files and the system settings, in
// the order of the units.
func TestRoleOrderServices(t *testing.T) {
	h := orderHost([]string{"alpha", "zz_check"}, orderUnit("alpha", []any{"zz_check.service"}, nil))
	got, names := roleOrder([]string{"alpha", roleFirewall, "zz_check", roleSSHServer, roleSystem, roleFiles, rolePackages}, []*hostExport{h})
	want := []string{rolePackages, roleFiles, "zz_check", "alpha", roleSystem, roleSSHServer, roleFirewall}
	if !slices.Equal(got, want) || names != nil {
		t.Errorf("roles = %q (by name %q), want %q", got, names, want)
	}
}

// siteRoles returns the roles of site.yml's play and the roles whose
// start step post_tasks imports, in their order.
func siteRoles(t *testing.T, p *Project) (roles, starts []string) {
	t.Helper()
	var site []struct {
		Roles []struct {
			Role string `yaml:"role"`
		} `yaml:"roles"`
		PostTasks []struct {
			Import struct {
				Name      string `yaml:"name"`
				TasksFrom string `yaml:"tasks_from"`
			} `yaml:"ansible.builtin.import_role"`
			Tags string `yaml:"tags"`
		} `yaml:"post_tasks"`
	}
	if err := yaml.Unmarshal(p.Files["site.yml"], &site); err != nil || len(site) != 1 {
		t.Fatalf("site.yml: %v\n%s", err, p.Files["site.yml"])
	}
	for _, r := range site[0].Roles {
		roles = append(roles, r.Role)
	}
	for _, s := range site[0].PostTasks {
		if s.Import.TasksFrom != startFile || s.Tags != "role_"+s.Import.Name {
			t.Errorf("post task %+v", s)
		}
		starts = append(starts, s.Import.Name)
	}
	return roles, starts
}

// The firewall's own unit exported as a service (with --all): its role,
// which installs the firewall's package, runs before the firewall role;
// only its start step and the others' come after every role, in the
// order of the units.
func TestExportStartsServicesAfterTheFirewall(t *testing.T) {
	h := fixtureHost("web1")
	h.Objects.Items = append(h.Objects.Items,
		obj("Package", "ufw", map[string]any{"version": "0.36", "manual": true, "origin": "http://deb.debian.org/debian bookworm/main"}),
		withOwner(file("/lib/systemd/system/ufw.service", "0644", "package", false), "ufw"),
		obj("Service", "ufw", map[string]any{"fragmentPath": "/lib/systemd/system/ufw.service", "unitFileState": "enabled",
			"activeState": "active", "before": []any{"nginx.service"}}),
	)
	p := mustExport(t, ExportOptions{All: true}, h)
	roles, starts := siteRoles(t, p)
	if want := []string{rolePackages, roleUsers, roleFiles, "cron", "ufw", "nginx", roleSystem, roleFirewall}; !slices.Equal(roles, want) {
		t.Errorf("roles = %q, want %q", roles, want)
	}
	if want := []string{"cron", "ufw", "nginx"}; !slices.Equal(starts, want) {
		t.Errorf("start steps = %q, want %q", starts, want)
	}
	if d := string(p.Files["roles/ufw/defaults/main.yml"]); !strings.Contains(d, "- ufw") {
		t.Errorf("the ufw role does not install the firewall's package:\n%s", d)
	}
	main, start := string(p.Files["roles/ufw/tasks/main.yml"]), string(p.Files["roles/ufw/tasks/start.yml"])
	if strings.Contains(main, "ufw_state") || !strings.Contains(main, "enabled:") {
		t.Errorf("roles/ufw/tasks/main.yml sets the state, or not the boot setting:\n%s", main)
	}
	if !strings.Contains(start, "state: '{{ ufw_state | default(omit, true) }}'") || strings.Contains(start, "enabled:") {
		t.Errorf("roles/ufw/tasks/start.yml:\n%s", start)
	}
	// A restart a file notifies before the start step restarts only what
	// already runs.
	hd := string(p.Files["roles/nginx/handlers/main.yml"])
	for _, s := range []string{"register: nginx_live", "listen: Restart nginx", "(nginx_live.status.ActiveState | default('')) == 'active'"} {
		if !strings.Contains(hd, s) {
			t.Errorf("nginx's handlers lack %q:\n%s", s, hd)
		}
	}
	if strings.Index(hd, "register: nginx_live") > strings.Index(hd, "state: restarted") {
		t.Errorf("the restart comes before the read of the live state:\n%s", hd)
	}
}

func TestExportReadmeNamesServicesOrderedByName(t *testing.T) {
	unitFile := "/etc/systemd/system/app.service"
	objs := []v1alpha1.ObjectItem{
		obj("Service", "app", map[string]any{"fragmentPath": unitFile, "activeState": "active", "unitFileState": "enabled"}),
		freshFile(unitFile, "0644", "none"),
	}
	export := func(items []v1alpha1.ObjectItem) *Project {
		p, err := Export([]ExportHost{{Host: "web1", Objects: &v1alpha1.ObjectList{Items: items},
			Contents: map[string]v1alpha1.FileContent{unitFile: {Data: []byte("[Service]\nExecStart=/bin/true\n")}}}}, ExportOptions{All: true})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := export(objs)
	if !slices.Equal(p.Summary.OrderedByName, []string{"app"}) || !strings.Contains(string(p.Files["README.md"]), "\n- app\n") {
		t.Errorf("by name = %q; README:\n%s", p.Summary.OrderedByName, p.Files["README.md"])
	}
	objs = append(objs, obj("Service", "other", map[string]any{"before": []any{"app.service"}}))
	p = export(objs)
	if p.Summary.OrderedByName != nil || strings.Contains(string(p.Files["README.md"]), "order of their names") {
		t.Errorf("by name = %q; README:\n%s", p.Summary.OrderedByName, p.Files["README.md"])
	}
}
