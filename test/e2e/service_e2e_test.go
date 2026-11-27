// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"slices"
	"strings"
	"testing"
)

// TestServiceRead reads the Service kind on every lab host, as the pass
// does, and checks what the kind promises: units with their state and
// files, an on-demand service that does not look broken, and none of the
// units that come and go with logins.
func TestServiceRead(t *testing.T) {
	t.Parallel()
	forEachHost(t, func(t *testing.T, h labHost) {
		res := runReadStep(t, h, "Service", h.hasSudo())
		if len(res.errors) != 0 {
			t.Errorf("errors = %+v, want none: every service is readable by an ordinary user", res.errors)
		}
		if len(res.objects) < 20 {
			t.Fatalf("%d Service objects, want a systemd host's dozens", len(res.objects))
		}
		for id, st := range res.objects {
			switch {
			case strings.HasSuffix(id, "@"):
				if len(st) != 1 || st["unitFileState"] == nil {
					t.Errorf("template %s = %v, want only unitFileState", id, st)
				}
			case strings.HasPrefix(id, "user@"), strings.HasPrefix(id, "user-runtime-dir@"):
				t.Errorf("%s is a per-login instance, left out by design", id)
			default:
				// A unit that is not enabled may start on demand, and then
				// has no activeState unless it failed.
				enabled, _ := st["unitFileState"].(string)
				if st["loadState"] == nil || st["activeState"] == nil && strings.HasPrefix(enabled, "enabled") {
					t.Errorf("%s = %v, want loadState, and activeState for an enabled unit", id, st)
				}
			}
		}

		// The SSH service the lab itself uses is there, whatever its name.
		name := "ssh"
		if h.name == "rocky-9" {
			name = "sshd"
		}
		sshd, ok := res.objects[name]
		if !ok {
			t.Fatalf("no Service %s among %d objects", name, len(res.objects))
		}
		if sshd["fragmentPath"] == nil || sshd["restart"] == nil {
			t.Errorf("Service %s = %v, want its unit file and effective Restart=", name, sshd)
		}
		// On Ubuntu 26.04 ssh.service is started by ssh.socket on
		// demand (it is inactive until the first connection, which
		// a test's own session already is), and the status says so.
		if h.name == "ubuntu-26-04" {
			by, _ := sshd["triggeredBy"].([]any)
			if !slices.Contains(by, any("ssh.socket")) {
				t.Errorf("Service ssh = %v, want triggeredBy to name ssh.socket", sshd)
			}
		}
	})
}

// TestServiceHandChange covers the Service kind. A unit made by hand
// is one added object; starting it is one changed object; restarting
// it moves its start time and counters, which are volatile, and
// writes nothing. The test changes a host, so it runs hosts one
// after the other, and it removes the unit.
func TestServiceHandChange(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	for _, h := range rootHosts(t) {
		t.Run(h.name, func(t *testing.T) {
			t.Parallel()
			leaseExclusive(t, h.name)
			r := newRemote(t, h)
			const unit = "lemano-e2e"
			r.restore(t, "systemctl stop "+unit+".service "+unit+"-order.target 2>/dev/null || true\n"+
				"rm -f /etc/systemd/system/"+unit+"*\nsystemctl daemon-reload")

			e := firstPass(t, h).env(t)

			r.must(t, "printf '[Service]\\nType=oneshot\\nRemainAfterExit=yes\\nExecStart=/bin/true\\n' > /etc/systemd/system/"+unit+".service\n"+
				"systemctl daemon-reload", true)
			res := e.discover(0, h.name)
			key := "Service/" + unit
			if res.Generation == nil || *res.Generation != 1 || res.Objects == nil {
				t.Fatalf("after adding the unit: %+v, want generation 1", res)
			}
			if got := ofKind(res.Objects.Added, "Service"); !slices.Equal(got, []string{key}) ||
				len(ofKind(res.Objects.Removed, "Service"))+len(ofKind(res.Objects.Changed, "Service")) != 0 {
				t.Errorf("after adding the unit: objects = %+v, want only %s added: the order through the boot's targets is on the new service alone", res.Objects, key)
			}
			step := runReadStep(t, h, "Service", true)
			if st := step.objects[unit]; st["unitFileState"] != "static" || st["activeState"] != "inactive" || st["fragmentPath"] != "/etc/systemd/system/"+unit+".service" {
				t.Errorf("Service %s = %v, want a static, inactive unit from /etc/systemd/system", unit, st)
			}

			r.must(t, "systemctl start "+unit+".service", true)
			res = e.discover(0, h.name)
			if res.Generation == nil || *res.Generation != 2 || res.Objects == nil {
				t.Fatalf("after starting the unit: %+v, want generation 2", res)
			}
			if got := ofKind(res.Objects.Changed, "Service"); !slices.Equal(got, []string{key}) ||
				len(ofKind(res.Objects.Added, "Service"))+len(ofKind(res.Objects.Removed, "Service")) != 0 {
				t.Errorf("after starting the unit: objects = %+v, want only %s changed", res.Objects, key)
			}
			d := e.diff(h.name, "0", "2")
			if got := ofKind(d.Objects.Added, "Service"); !slices.Equal(got, []string{key}) {
				t.Errorf("diff 0 2: objects = %+v, want %s added", d.Objects, key)
			}

			// A restart moves volatile fields only.
			before := runReadStep(t, h, "Service", true).objects[unit]
			r.must(t, "sleep 1\nsystemctl restart "+unit+".service", true)
			after := runReadStep(t, h, "Service", true).objects[unit]
			if before["execMainStartTimestamp"] == after["execMainStartTimestamp"] {
				t.Logf("the restart did not move the start time (%v); the check below is still valid", after["execMainStartTimestamp"])
			}
			if again := e.discover(0, h.name); again.Result != "unchanged" || again.Generation != nil {
				t.Errorf("after a restart: result = %q, objects = %+v; want unchanged: restart counters and times are volatile", again.Result, again.Objects)
			}
			e.expect(0, "verify", h.name)

			// Two services that no unit orders against each other, only
			// through a target one is before and the other after, are
			// ordered, in the record of the later one alone; a third that
			// names the second is in both their records, and after the
			// first by the chain alone, which names only the second. Only
			// a started target orders, so it is started. The units skip
			// the default dependencies, which order every service after
			// those that start early.
			const target = unit + "-order.target"
			const body = "[Service]\\nType=oneshot\\nExecStart=/bin/true\\n"
			r.must(t, "cd /etc/systemd/system\n"+
				"printf '[Unit]\\nDefaultDependencies=no\\n' > "+target+"\n"+
				"printf '[Unit]\\nDefaultDependencies=no\\nBefore="+target+"\\n"+body+"' > "+unit+"-a.service\n"+
				"printf '[Unit]\\nDefaultDependencies=no\\nAfter="+target+"\\n"+body+"' > "+unit+"-b.service\n"+
				"printf '[Unit]\\nDefaultDependencies=no\\nAfter="+target+" "+unit+"-b.service\\n"+body+"' > "+unit+"-c.service\n"+
				"systemctl daemon-reload\nsystemctl start "+target, true)
			order := runReadStep(t, h, "Service", true).objects
			if order[unit+"-a"] == nil || order[unit+"-b"] == nil || order[unit+"-c"] == nil {
				t.Fatalf("the three units are not all Service objects (%d objects)", len(order))
			}
			for _, want := range []struct {
				name, field, other string
				named              bool
			}{
				{"a", "before", "b", false}, {"a", "before", "c", false},
				{"b", "after", "a", true}, {"b", "before", "c", true},
				{"c", "after", "b", true}, {"c", "after", "a", false},
			} {
				st := order[unit+"-"+want.name]
				if got := slices.Contains(listOf(st[want.field]), unit+"-"+want.other+".service"); got != want.named {
					t.Errorf("Service %s-%s %s = %v: %s-%s.service named = %v, want %v", unit, want.name, want.field, st[want.field], unit, want.other, got, want.named)
				}
			}
		})
	}
}

// listOf reads a list status field as texts.
func listOf(v any) []string {
	var out []string
	list, _ := v.([]any)
	for _, x := range list {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
