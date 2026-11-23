// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/integrations/ansible/command"
)

// The hand changes of TestSystemImage on revert-image.
const (
	imageDir     = "/etc/lemano-image"
	imagePackage = "lemano-image-probe"
)

// TestSystemImage installs a package and writes a file on a revert host
// after its first boot (the lab's container started after its image was
// built), next to the packages and files of the image, and compares the
// host with a run's results: the package and the file are forgotten,
// what came with the image is counted as part of it. The host is put
// back. It has a host of its own: a file changed there after the first
// boot, by any other test, would no longer count as the image's.
func TestSystemImage(t *testing.T) {
	t.Parallel()
	leaseExclusive(t, hostRevertImage)
	r := newRevertCLI(t, hostRevertImage, "", nil)
	r.h.cleanup(fmt.Sprintf("dpkg -P %[1]s >/dev/null 2>&1 || true\nsed -i '/%[1]s/d' /var/log/dpkg.log\nrm -rf %[2]s /tmp/lemano-image-deb /usr/local/bin/docker", imagePackage, imageDir))
	r.h.root(fmt.Sprintf(`set -e
d=/tmp/lemano-image-deb
rm -rf "$d" && mkdir -p "$d/p/DEBIAN" "$d/p/usr/share/doc/%[1]s"
printf 'Package: %[1]s\nVersion: 1.0\nArchitecture: all\nMaintainer: t <t@example.com>\nPriority: optional\nSection: misc\nDescription: probe\n' >"$d/p/DEBIAN/control"
printf 'probe\n' >"$d/p/usr/share/doc/%[1]s/README"
dpkg-deb --build "$d/p" "$d/p.deb" >/dev/null
dpkg -i "$d/p.deb" >/dev/null
mkdir -p %[2]s/app && printf 'added = yes\n' >%[2]s/new.conf
printf 'a\n' >%[2]s/app/a.conf && printf 'b\n' >%[2]s/app/b.conf
# A container engine that lists one container with a bind mount of
# %[2]s/app, as docker container inspect would.
cat >/usr/local/bin/docker <<'EOF'
#!/bin/sh
case "$1 $2" in
"container ls") echo 0123456789ab ;;
"container inspect") printf '/web\tshop\t%[2]s/app\t/app\n' ;;
*) exit 1 ;;
esac
EOF
chmod 0755 /usr/local/bin/docker
apt-mark showmanual | grep -qx %[1]s`, imagePackage, imageDir))
	// The pass a check takes first: its volatile values say which files
	// came with the image, as the plugin hands them back to the check.
	out := decode[v1alpha1.DiscoverResponse](t, r.e.expect(0, "discover", r.name, "-f", r.e.targetsDir, "-o", "json"))
	if len(out.Results) != 1 || out.Results[0].Volatile == nil {
		t.Fatalf("discover: %+v", out.Results)
	}
	var image []string
	birth := false
	for id, v := range out.Results[0].Volatile.Objects {
		p, ok := strings.CutPrefix(id, "File/")
		if !ok {
			continue
		}
		if _, has := v["birthTime"]; has {
			birth = true
		}
		if b, _ := v["beforeFirstBoot"].(bool); b {
			image = append(image, p)
		}
	}
	// Times are never stored: the record of a file holds none.
	if recs := r.e.records("File//etc/environment"); recs["File//etc/environment"]["birthTime"] != nil {
		t.Errorf("a file's birth time is stored: %v", recs["File//etc/environment"])
	}
	// The first boot comes with the pass too, never stored.
	fb, _ := out.Results[0].Volatile.Facts["firstBoot"].(float64)
	if fb <= 0 {
		t.Fatalf("the pass reports no first boot: %v", out.Results[0].Volatile.Facts)
	}
	if facts := r.e.target(r.name); strings.Contains(fmt.Sprint(facts), "firstBoot") {
		t.Errorf("the target's stored facts hold the first boot: %+v", facts)
	}
	read, err := json.Marshal([]command.RecordHostResult{{Host: r.name, Target: r.name, Recorded: true, ImageFiles: image, BirthTimes: birth, FirstBoot: int64(fb)}})
	if err != nil {
		t.Fatal(err)
	}
	req := fmt.Sprintf(`{"playbooks":["site.yml"],"read":%s,"hosts":[{"host":%q,"tasks":[{"name":"Write the host name","action":"ansible.builtin.copy","args":{"dest":"/etc/hostname"}}]}]}`, read, r.name)
	end := func(format ...string) string {
		t.Helper()
		args := append([]string{"ansible", "check-results", "end"}, format...)
		cmd := r.e.command(t.Context(), args)
		cmd.Stdin = strings.NewReader(req)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("lemano %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	text := end()
	t.Logf("lemano ansible check-results end:\n%s", text)
	for _, want := range []string{
		"  forgotten Package/" + imagePackage + "  installed by hand (not as a dependency)\n",
		"  forgotten File/" + imageDir + "/new.conf  owned by no package\n",
		"Package (part of the system image (first installed before the first boot))",
		"File (part of the system image (created and last changed before the first boot))",
		"File (used by the container web (compose project shop))",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the comparison lacks %q", want)
		}
	}
	if strings.Contains(text, imageDir+"/app/") {
		t.Error("a file a container uses is listed")
	}
	var report command.CheckReport
	if err := json.Unmarshal([]byte(end("-o", "json")), &report); err != nil {
		t.Fatal(err)
	}
	listed := objectStates(t, report)
	for id := range listed {
		if strings.HasPrefix(id, "Package/") && id != "Package/"+imagePackage {
			t.Errorf("%s, from the image, is listed", id)
		}
	}

	// The forgotten section of this host, as JSON, against the golden
	// file: what is listed and why, and what is counted, by reason. The
	// lab's own key is written as a placeholder.
	golden := forgottenGolden(t, report)
	t.Logf("the forgotten section:\n%s", golden)
	if want := readFile(t, filepath.Join(repoRoot, "test", "e2e", "testdata", "forgotten-revert-image.json")); golden != want {
		t.Errorf("the forgotten section differs from testdata/forgotten-revert-image.json")
	}
}

// forgottenGolden is the forgotten section of a check's single host, as
// indented JSON: the forgotten objects with their reasons, the folders,
// and the counted objects by kind and reason.
func forgottenGolden(t *testing.T, r command.CheckReport) string {
	t.Helper()
	type entry struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	}
	out := struct {
		Forgotten []entry `json:"forgotten"`
		Folders   any     `json:"forgottenFolders"`
		NotListed any     `json:"notListed"`
	}{Forgotten: []entry{}}
	key := regexp.MustCompile(`SHA256:[A-Za-z0-9+/]+`)
	for _, o := range r.Hosts[0].Objects {
		if o.State == "forgotten" {
			out.Forgotten = append(out.Forgotten, entry{key.ReplaceAllString(o.ID, "SHA256:<key>"), o.Reason})
		}
	}
	sort.Slice(out.Forgotten, func(i, j int) bool { return out.Forgotten[i].ID < out.Forgotten[j].ID })
	// The counts of packages, and of the files the chain explains or that
	// are the distribution's own sources; the
	// others (kernel settings, firewall rules) follow the lab's kernel.
	var counted []any
	for _, n := range r.Hosts[0].NotListed {
		if n.Kind == "Package" || n.Kind == "File" && (strings.HasPrefix(n.Reason, "part of the system image") ||
			strings.HasPrefix(n.Reason, "used by the container") || strings.HasPrefix(n.Reason, "made by the scripts") ||
			strings.HasPrefix(n.Reason, "a source of the distribution")) {
			counted = append(counted, n)
		}
	}
	out.Folders, out.NotListed = r.Hosts[0].Folders, counted
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}
