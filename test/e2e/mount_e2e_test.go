// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"slices"
	"strings"
	"testing"
)

// TestMountRead reads the Mount kind on every lab host: the root is
// there, with usage, and the kernel's own filesystems and a container's
// bind mounts of files are not.
func TestMountRead(t *testing.T) {
	t.Parallel()
	forEachHost(t, func(t *testing.T, h labHost) {
		res := runReadStep(t, h, "Mount", h.hasSudo())
		if len(res.errors) != 0 {
			t.Errorf("errors = %+v, want none: mounts are readable by an ordinary user", res.errors)
		}
		root, ok := res.objects["/"]
		if !ok {
			t.Fatalf("no Mount / among %v", res.ids())
		}
		live, _ := root["live"].(map[string]any)
		usage, _ := root["usage"].(map[string]any)
		if root["mounted"] != true || live["device"] == nil || usage["sizeBytes"] == nil {
			t.Errorf("Mount / = %v, want mounted, with its device and usage", root)
		}
		for id := range res.objects {
			for _, noise := range []string{"/proc", "/sys", "/dev", "/run", "/etc/hosts", "/etc/hostname", "/etc/resolv.conf"} {
				if id == noise || strings.HasPrefix(id, noise+"/") {
					t.Errorf("Mount %s is noise, left out by design", id)
				}
			}
		}
	})
}

// TestMountHandChange is acceptance items 3 and 4 of L1.1 for the Mount
// kind. A line added to fstab is one added object; mounting it is one
// changed object; writing to the filesystem moves its usage, which is
// volatile, and writes nothing; unmounting it is one changed object. The
// test changes a host, so it runs hosts one after the other, and it puts
// fstab and the mount point back.
func TestMountHandChange(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	for _, h := range rootHosts(t) {
		t.Run(h.name, func(t *testing.T) {
			t.Parallel()
			leaseExclusive(t, h.name)
			r := newRemote(t, h)
			const dir = "/mnt/lemano-e2e"
			const saved = "/root/.fstab-lemano-e2e"
			r.restore(t, "umount "+dir+" 2>/dev/null || true\n"+
				"if [ -f "+saved+" ]; then cat "+saved+" > /etc/fstab; rm -f "+saved+"; else rm -f /etc/fstab; fi\n"+
				"rmdir "+dir+" 2>/dev/null || true")

			e := firstPass(t, h).env(t)

			key := "Mount/" + dir
			only := func(res discoverResult, gen int64, added, changed []string) {
				t.Helper()
				if res.Generation == nil || *res.Generation != gen || res.Objects == nil {
					t.Fatalf("pass = %+v, want generation %d", res, gen)
				}
				if !slices.Equal(ofKind(res.Objects.Added, "Mount"), added) || !slices.Equal(ofKind(res.Objects.Changed, "Mount"), changed) || len(ofKind(res.Objects.Removed, "Mount")) != 0 {
					t.Errorf("generation %d: objects = %+v, want Mount added %v, changed %v", gen, res.Objects, added, changed)
				}
			}

			r.must(t, "[ ! -f /etc/fstab ] || cp -p /etc/fstab "+saved+"\nmkdir -p "+dir+"\n"+
				"printf 'tmpfs %s tmpfs noauto,size=1m 0 0\\n' "+dir+" >> /etc/fstab", true)
			only(e.discover(0, h.name), 1, []string{key}, nil)
			st := runReadStep(t, h, "Mount", true).objects[dir]
			fstab, _ := st["fstab"].(map[string]any)
			if st["mounted"] != false || st["inFstab"] != true || fstab["fstype"] != "tmpfs" || fstab["options"] != "noauto,size=1m" || st["live"] != nil {
				t.Errorf("Mount %s = %v, want a line in fstab and nothing mounted", dir, st)
			}

			r.must(t, "mount "+dir, true)
			only(e.discover(0, h.name), 2, nil, []string{key})
			mounted := runReadStep(t, h, "Mount", true).objects[dir]
			live, _ := mounted["live"].(map[string]any)
			if mounted["mounted"] != true || live["fstype"] != "tmpfs" || !strings.Contains(live["options"].(string), "size=1024k") {
				t.Errorf("Mount %s = %v, want a tmpfs of 1 MiB mounted", dir, mounted)
			}

			// Acceptance item 4: usage moves, nothing is written.
			r.must(t, "dd if=/dev/zero of="+dir+"/data bs=1k count=300 2>/dev/null", true)
			used := func(st map[string]any) int64 {
				u, _ := st["usage"].(map[string]any)
				n, _ := u["usedBytes"].(int64)
				return n
			}
			if after := runReadStep(t, h, "Mount", true).objects[dir]; used(after) <= used(mounted) {
				t.Errorf("usedBytes = %v after writing 300 KiB, was %v; want more", used(after), used(mounted))
			}
			if again := e.discover(0, h.name); again.Result != "unchanged" || again.Generation != nil {
				t.Errorf("after writing to the filesystem: result = %q, objects = %+v; want unchanged: usage is volatile", again.Result, again.Objects)
			}

			r.must(t, "umount "+dir, true)
			only(e.discover(0, h.name), 3, nil, []string{key})
			e.expect(0, "verify", h.name)
		})
	}
}
