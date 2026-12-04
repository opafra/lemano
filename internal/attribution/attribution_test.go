// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package attribution

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/dnfhistory"
)

// secret stands for a password typed on a command line.
const secret = "hunter2-SECRET-MARKER"

// testSeal stands for the store's keyed hash.
func testSeal(s string) string {
	sum := sha256.Sum256([]byte("key:" + s))
	return "hmac-sha256:" + hex.EncodeToString(sum[:])
}

func ts(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return t
}

// Recorded on the lab hosts (26 Oct 2026): sudo.ws on Debian 12 and Rocky
// 9, sudo-rs on Ubuntu 26.04, and sshd's login message.
const journal = `1793038180.499042 debian-12 sudo[71]:   lemano : unable to resolve host debian-12: Temporary failure in name resolution
1793038180.514059 debian-12 sudo[71]:   lemano : PWD=/tmp ; USER=root ; COMMAND=/usr/bin/tee /etc/a4-test.conf
1793038180.515595 debian-12 sudo[71]: pam_unix(sudo:session): session opened for user root(uid=0) by (uid=1000)
1793038178.905047 rocky-9 sudo[108]:   alice : TTY=pts/0 ; PWD=/etc/nginx ; USER=root ; COMMAND=/bin/sh -c 'echo x > nginx.conf'
1793038166.031542 ubuntu-26-04 sudo[95]: lemano :  PWD=/tmp ; USER=root ; COMMAND=/usr/bin/env PASSWORD=` + secret + ` /usr/bin/touch /etc/secret.conf
1793038100.000001 ubuntu-26-04 sudo[90]:   bob : 3 incorrect password attempts ; TTY=pts/1 ; PWD=/home/bob ; USER=root ; COMMAND=/usr/bin/vim /etc/hosts
1793038170.25 debian-12 sshd-session[60]: Accepted publickey for alice from 172.18.0.1 port 51514 ssh2: ED25519 SHA256:abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG
1793038100 debian-12 sshd[50]: Accepted password for alice from 10.0.0.9 port 2222 ssh2
`

func TestParseJournal(t *testing.T) {
	cmds, logins := ParseJournal([]byte(journal))
	want := []CommandEvent{
		{At: time.Unix(1793038180, 514059000).UTC(), User: "lemano", RunAs: "root", PWD: "/tmp", Command: "/usr/bin/tee /etc/a4-test.conf"},
		{At: time.Unix(1793038178, 905047000).UTC(), User: "alice", RunAs: "root", PWD: "/etc/nginx", Command: "/bin/sh -c 'echo x > nginx.conf'"}, //nolint:gosec // a recorded sudo message, no credential
		{At: time.Unix(1793038166, 31542000).UTC(), User: "lemano", RunAs: "root", PWD: "/tmp", Command: "/usr/bin/env PASSWORD=" + secret + " /usr/bin/touch /etc/secret.conf"},
	}
	if diff := cmp.Diff(want, cmds); diff != "" {
		t.Errorf("commands (-want +got):\n%s", diff)
	}
	wantLogins := []LoginEvent{
		{At: time.Unix(1793038170, 250000000).UTC(), User: "alice", From: "172.18.0.1", Method: "publickey", Key: "SHA256:abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"},
		{At: time.Unix(1793038100, 0).UTC(), User: "alice", From: "10.0.0.9", Method: "password"},
	}
	if diff := cmp.Diff(wantLogins, logins); diff != "" {
		t.Errorf("logins (-want +got):\n%s", diff)
	}
}

// exportEntry writes one entry of the journal's export format, with a
// binary field for a value that holds a newline.
func exportEntry(fields ...string) string {
	var b strings.Builder
	for i := 0; i+1 < len(fields); i += 2 {
		name, value := fields[i], fields[i+1]
		if !strings.Contains(value, "\n") {
			b.WriteString(name + "=" + value + "\n")
			continue
		}
		var n [8]byte
		binary.LittleEndian.PutUint64(n[:], uint64(len(value)))
		b.WriteString(name + "\n" + string(n[:]) + value + "\n")
	}
	return b.String() + "\n"
}

func TestParseSudoExport(t *testing.T) {
	users := map[int64]string{0: "root", 1000: "lemano", 1001: "alice"}
	const cmd = "  lemano : PWD=/ ; USER=root ; COMMAND=/usr/bin/sed -i s/1/2/ /etc/a.conf"
	in := exportEntry("__REALTIME_TIMESTAMP", "1796410313311300", "_SOURCE_REALTIME_TIMESTAMP", "1796410313311264", "MESSAGE", cmd, "_UID", "1000") +
		// The journal kept the program: the journal source has it.
		exportEntry("__REALTIME_TIMESTAMP", "1796410313311400", "MESSAGE", cmd, "_UID", "1000", "_COMM", "sudo", "_EXE", "/usr/bin/sudo") +
		// Sent by another program that won the race: not sudo.
		exportEntry("__REALTIME_TIMESTAMP", "1796410313311500", "MESSAGE", cmd, "_UID", "1000", "_COMM", "logger") +
		// A user claiming a command for root, or for an unknown account.
		exportEntry("__REALTIME_TIMESTAMP", "1796410313311600", "MESSAGE", "root : PWD=/ ; USER=root ; COMMAND=/usr/bin/tee /etc/b.conf", "_UID", "1000") +
		exportEntry("__REALTIME_TIMESTAMP", "1796410313311700", "MESSAGE", "ghost : PWD=/ ; USER=root ; COMMAND=/usr/bin/tee /etc/b.conf", "_UID", "4242") +
		// Not a command that ran.
		exportEntry("__REALTIME_TIMESTAMP", "1796410313311800", "MESSAGE", "pam_unix(sudo:session): session closed for user root", "_UID", "1000") +
		// A value with a newline is a binary field.
		exportEntry("__REALTIME_TIMESTAMP", "1796410313311900", "MESSAGE", "alice : PWD=/ ; USER=root ; COMMAND=/usr/bin/printf a\nb", "_UID", "1001")
	// An entry cut short: its program may only have been cut.
	cut := strings.TrimSuffix(exportEntry("__REALTIME_TIMESTAMP", "1796410313312000", "MESSAGE", cmd, "_UID", "1000"), "\n")
	got := ParseSudoExport([]byte(in+cut), users)
	want := []CommandEvent{
		{At: time.UnixMicro(1796410313311264).UTC(), User: "lemano", RunAs: "root", PWD: "/", Command: "/usr/bin/sed -i s/1/2/ /etc/a.conf"},
		{At: time.UnixMicro(1796410313311900).UTC(), User: "alice", RunAs: "root", PWD: "/", Command: "/usr/bin/printf a\nb"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("commands (-want +got):\n%s", diff)
	}
	if got := ParseSudoExport([]byte("MESSAGE\n\xff\xff\xff\xff\xff\xff\xff\xff"), users); got != nil {
		t.Errorf("a field larger than the input gave %+v", got)
	}
}

func TestParsePackageLogs(t *testing.T) {
	zone := time.FixedZone("+0200", 2*3600)
	apt := `Start-Date: 2026-10-25  15:54:12
Commandline: apt-get install -y nginx
Requested-By: alice (1000)
Install: nginx:amd64 (1.22.1-9), libnginx-mod:amd64 (1.22.1-9, automatic)
Upgrade: tzdata:all (2024a-0, 2025b-0)
End-Date: 2026-10-25  15:54:20

Start-Date: 2026-10-25  16:00:00
Commandline: apt purge foo
Purge: foo:amd64 (1.0)
End-Date: 2026-10-25  16:00:01
`
	got := ParseAptHistory([]byte(apt), zone)
	uid := int64(1000)
	at := ts("2026-10-25T13:54:12Z")
	want := []PackageEvent{
		{Source: "apt", At: at, Name: "nginx", Arch: "amd64", Action: "install", Version: "1.22.1-9", User: "alice", UID: &uid, Program: "apt-get", Cmdline: "apt-get install -y nginx"},
		{Source: "apt", At: at, Name: "libnginx-mod", Arch: "amd64", Action: "install", Version: "1.22.1-9", User: "alice", UID: &uid, Program: "apt-get", Cmdline: "apt-get install -y nginx"},
		{Source: "apt", At: at, Name: "tzdata", Arch: "all", Action: "upgrade", Version: "2025b-0", User: "alice", UID: &uid, Program: "apt-get", Cmdline: "apt-get install -y nginx"},
		{Source: "apt", At: ts("2026-10-25T14:00:00Z"), Name: "foo", Arch: "amd64", Action: "purge", Program: "apt", Cmdline: "apt purge foo"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("apt (-want +got):\n%s", diff)
	}

	dpkg := `2026-10-26 18:03:05 startup archives unpack
2026-10-26 18:03:05 install lemano-e2e:all <none> 1.0
2026-10-26 18:03:05 status half-installed lemano-e2e:all 1.0
2026-10-26 18:04:00 upgrade lemano-e2e:all 1.0 1.1
2026-10-26 18:05:00 remove lemano-e2e:all 1.1 <none>
`
	gotDpkg := ParseDpkgLog([]byte(dpkg), time.UTC)
	wantDpkg := []PackageEvent{
		{Source: "dpkg", At: ts("2026-10-26T18:03:05Z"), Name: "lemano-e2e", Arch: "all", Action: "install", Version: "1.0"},
		{Source: "dpkg", At: ts("2026-10-26T18:04:00Z"), Name: "lemano-e2e", Arch: "all", Action: "upgrade", Version: "1.1"},
		{Source: "dpkg", At: ts("2026-10-26T18:05:00Z"), Name: "lemano-e2e", Arch: "all", Action: "remove"},
	}
	if diff := cmp.Diff(wantDpkg, gotDpkg); diff != "" {
		t.Errorf("dpkg (-want +got):\n%s", diff)
	}

	rpm := `2026-10-25T13:24:43+0000 SUBDEBUG Installed: nftables-1:1.0.9-9.el9_8.x86_64
2026-10-25T13:24:43+0000 INFO Created symlink /etc/systemd/system/x.service.
2026-10-25T15:24:43+0200 SUBDEBUG Erase: python3-gobject-base-noarch-3.40.1-6.el9.noarch
`
	gotRPM := ParseDnfRPMLog([]byte(rpm))
	wantRPM := []PackageEvent{
		{Source: "dnf-rpm", At: ts("2026-10-25T13:24:43Z"), Name: "nftables", Arch: "x86_64", Action: "install", Version: "1:1.0.9-9.el9_8"},
		{Source: "dnf-rpm", At: ts("2026-10-25T13:24:43Z"), Name: "python3-gobject-base-noarch", Arch: "noarch", Action: "remove", Version: "3.40.1-6.el9"},
	}
	if diff := cmp.Diff(wantRPM, gotRPM); diff != "" {
		t.Errorf("dnf rpm log (-want +got):\n%s", diff)
	}
}

func TestDnfEvents(t *testing.T) {
	got := DnfEvents([]dnfhistory.Transaction{{
		ID: 3, Begin: ts("2026-10-25T13:24:40Z"), End: ts("2026-10-25T13:24:44Z"), UID: 1000, Cmdline: "install cronie",
		Items: []dnfhistory.Item{
			{Package: dnfhistory.Package{Name: "cronie", Arch: "x86_64"}, Action: dnfhistory.ActionInstall},
			{Package: dnfhistory.Package{Name: "glibc", Arch: "x86_64"}, Action: dnfhistory.ActionUpgraded},
		},
	}, {ID: 4, End: ts("2026-10-25T14:00:00Z"), UID: -1, Items: []dnfhistory.Item{
		{Package: dnfhistory.Package{Name: "bash", Arch: "x86_64"}, Action: dnfhistory.ActionRemove},
	}}}, map[int64]string{1000: "alice"})
	uid := int64(1000)
	want := []PackageEvent{
		{Source: "dnf", At: ts("2026-10-25T13:24:44Z"), Name: "cronie", Arch: "x86_64", Action: "install", User: "alice", UID: &uid, Cmdline: "install cronie"},
		{Source: "dnf", At: ts("2026-10-25T14:00:00Z"), Name: "bash", Arch: "x86_64", Action: "remove"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("(-want +got):\n%s", diff)
	}
}

func TestParseAudit(t *testing.T) {
	audit := `type=SYSCALL msg=audit(1793038200.123:901): arch=c000003e syscall=257 success=yes exit=3 a0=ffffff9c items=2 ppid=1 pid=2 auid=1000 uid=0 gid=0 comm="vim" exe="/usr/bin/vim.basic" key="etc-watch"
type=CWD msg=audit(1793038200.123:901): cwd="/etc/nginx"
type=PATH msg=audit(1793038200.123:901): item=0 name="/etc/nginx/" inode=1 nametype=PARENT
type=PATH msg=audit(1793038200.123:901): item=1 name="nginx.conf" inode=2 nametype=CREATE
type=SYSCALL msg=audit(1793038201.000:902): arch=c000003e syscall=257 success=no exit=-13 auid=1001 uid=1001 comm="cat" exe="/usr/bin/cat" key=(null)
type=PATH msg=audit(1793038201.000:902): item=0 name="/etc/shadow" nametype=NORMAL
type=SYSCALL msg=audit(1793038202.000:903): arch=c000003e syscall=82 success=yes auid=4294967295 uid=0 comm="mv" exe="/usr/bin/mv" key=(null)
type=PATH msg=audit(1793038202.000:903): item=0 name=2F6574632F612062 nametype=DELETE
`
	got := ParseAudit([]byte(audit))
	if len(got) != 2 {
		t.Fatalf("events = %+v, want 2 (the failed call left out)", got)
	}
	e := got[0]
	if e.AUID == nil || *e.AUID != 1000 || e.Exe != "/usr/bin/vim.basic" || e.Comm != "vim" || e.Rule != "etc-watch" ||
		!cmp.Equal(e.Paths, []string{"/etc/nginx/", "/etc/nginx/nginx.conf"}) || !e.At.Equal(time.Unix(1793038200, 123000000)) {
		t.Errorf("first event = %+v", e)
	}
	if e := got[1]; e.AUID != nil || !cmp.Equal(e.Paths, []string{"/etc/a b"}) || e.Rule != "" {
		t.Errorf("second event = %+v", e)
	}
}

// changes is a set of objects a pass found changed, with the events of
// the period: the subject of the attribution tests.
func changes() Input {
	at := func(s int64) time.Time { return time.Unix(1793038000+s, 0).UTC() }
	cmds, logins := ParseJournal([]byte(journal))
	uid0 := int64(0)
	return Input{
		PassID: "pass-1",
		Window: Window{From: at(0), To: at(300)},
		Objects: []Object{
			{Kind: "Package", ID: "nginx", Statuses: []map[string]any{{"arch": "amd64", "version": "1.22.1-9"}}},
			{Kind: "File", ID: "/etc/nginx/mime.types", Statuses: []map[string]any{{"packageOwner": "nginx-common, nginx"}}},
			{Kind: "File", ID: "/etc/nginx/nginx.conf", Statuses: []map[string]any{{"packageOwner": "nginx-common"}}},
			{Kind: "File", ID: "/etc/a4-test.conf", Statuses: []map[string]any{{"type": "file"}}},
			{Kind: "File", ID: "/etc/secret.conf", Statuses: []map[string]any{{"type": "file"}}},
			{Kind: "File", ID: "/etc/hosts", Statuses: []map[string]any{{"type": "file"}}},
			{Kind: "Service", ID: "cron.service", Statuses: []map[string]any{{"fragmentPath": "/usr/lib/systemd/system/cron.service"}}},
			{Kind: "User", ID: "carol", Statuses: []map[string]any{{"uid": int64(1002)}}},
		},
		Events: Events{
			Packages: []PackageEvent{
				{Source: "apt", At: at(10), Name: "nginx", Arch: "amd64", Action: "install", Version: "1.22.1-9", User: "root", UID: &uid0, Program: "apt-get", Cmdline: "apt-get install nginx --password " + secret},
				// Before the window: the previous pass already saw it.
				{Source: "dpkg", At: at(-10), Name: "nginx-common", Arch: "all", Action: "upgrade"},
			},
			Commands: cmds,
			Logins:   logins,
			Audit: []AuditEvent{
				{At: at(200), Paths: []string{"/usr/lib/systemd/system/cron.service"}, Exe: "/usr/bin/systemctl", Rule: "units"},
			},
		},
		Users: map[int64]string{0: "root", 1000: "alice"},
		Seal:  testSeal,
	}
}

func TestAttribute(t *testing.T) {
	got := Attribute(changes())
	conf := map[string]v1alpha1.Confidence{}
	byID := map[string]v1alpha1.Attribution{}
	for _, a := range got {
		conf[a.ID] = a.Confidence
		byID[a.ID] = a
		if a.DetectedBy != "pass-1" {
			t.Errorf("%s: detectedBy %q", a.ID, a.DetectedBy)
		}
	}
	want := map[string]v1alpha1.Confidence{
		"Package/nginx":              v1alpha1.ConfidencePackage,
		"File//etc/nginx/mime.types": v1alpha1.ConfidencePackage,
		// nginx-common was upgraded before the window: not this change.
		// alice's sudo command names it, relative to its directory.
		"File//etc/nginx/nginx.conf": v1alpha1.ConfidenceEvidence,
		"File//etc/a4-test.conf":     v1alpha1.ConfidenceEvidence,
		"File//etc/secret.conf":      v1alpha1.ConfidenceEvidence,
		// Only a refused sudo names it.
		"File//etc/hosts":      v1alpha1.ConfidenceUnknown,
		"Service/cron.service": v1alpha1.ConfidenceEvidence,
		"User/carol":           v1alpha1.ConfidenceUnknown,
	}
	if diff := cmp.Diff(want, conf); diff != "" {
		t.Errorf("confidences (-want +got):\n%s", diff)
	}
	if len(got) != len(want) || got[0].ID != "Package/nginx" || got[7].ID != "User/carol" {
		t.Errorf("attributions not in the order of the objects: %v", got)
	}
	nginx := byID["File//etc/nginx/nginx.conf"].Evidence
	if len(nginx) != 2 || nginx[0].Source != "sshd" || nginx[0].User != "alice" || nginx[0].From != "172.18.0.1" ||
		nginx[1].Source != "sudo" || nginx[1].Program != "/bin/sh" || nginx[1].RunAs != "root" ||
		nginx[1].Command != testSeal("/bin/sh -c 'echo x > nginx.conf'") {
		t.Errorf("nginx.conf evidence = %+v, want alice's login then her sudo command, sealed", nginx)
	}
	if e := byID["File//etc/hosts"].Evidence; len(e) != 0 {
		t.Errorf("unknown change with evidence %+v", e)
	}
}

// TestNoCommandInClear: no command line, nor any part of one beyond its
// program, appears in an attribution.
func TestNoCommandInClear(t *testing.T) {
	b, err := json.Marshal(Attribute(changes()))
	if err != nil {
		t.Fatal(err)
	}
	for i, leak := range []string{secret, "PASSWORD", "--password", "echo x", "install nginx"} {
		if strings.Contains(string(b), leak) {
			// The text itself is not printed: it stands for a secret.
			t.Errorf("attribution holds part %d of a command line", i)
		}
	}
	if !strings.Contains(string(b), testSeal("/usr/bin/env PASSWORD="+secret+" /usr/bin/touch /etc/secret.conf")) {
		t.Error("the sudo command is not kept as its keyed hash")
	}
}

// TestWindow: a record outside the period between the two passes is
// never used, at either end.
func TestWindow(t *testing.T) {
	in := changes()
	in.Window.From = time.Unix(1793038181, 0)
	in.Window.To = time.Unix(1793038190, 0)
	for _, a := range Attribute(in) {
		if a.Confidence != v1alpha1.ConfidenceUnknown || len(a.Evidence) != 0 {
			t.Errorf("%s attributed from outside the window: %+v", a.ID, a)
		}
	}
	// Ends included.
	in = changes()
	in.Window.From = time.Unix(1793038180, 514059000)
	in.Window.To = in.Window.From
	for _, a := range Attribute(in) {
		if (a.ID == "File//etc/a4-test.conf") != (a.Confidence == v1alpha1.ConfidenceEvidence) {
			t.Errorf("%s: %s with a window of one instant", a.ID, a.Confidence)
		}
	}
}

func TestParseClock(t *testing.T) {
	c, err := ParseClock([]byte("1793038180\n+0200\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !c.Now.Equal(time.Unix(1793038180, 0)) {
		t.Errorf("now = %v", c.Now)
	}
	if _, off := time.Unix(0, 0).In(c.Zone).Zone(); off != 7200 {
		t.Errorf("offset = %d", off)
	}
	for _, bad := range []string{"", "x +0000", "1 +99999", "1"} {
		if _, err := ParseClock([]byte(bad)); err == nil {
			t.Errorf("ParseClock(%q) accepted", bad)
		}
	}
}

// TestParseClockZone checks that with the zone's name, a local time of
// the other season is read with that season's offset, and that a name
// that disagrees with the offset of now, or is not a zone name, falls
// back to that offset.
func TestParseClockZone(t *testing.T) {
	if _, err := time.LoadLocation("Europe/Paris"); err != nil {
		t.Skip("no time zone database:", err)
	}
	// 2026-11-07 12:00 UTC: Paris is at +0100 (winter time).
	const now = "1794052800"
	c, err := ParseClock([]byte(now + "\n+0100\nEurope/Paris\n"))
	if err != nil {
		t.Fatal(err)
	}
	// A dpkg line of July, written at 10:00 local summer time (+0200).
	ev := ParseDpkgLog([]byte("2026-07-01 10:00:00 install vim:amd64 <none> 2:9.1\n"), c.Zone)
	if len(ev) != 1 || !ev[0].At.Equal(time.Date(2026, 7, 1, 8, 0, 0, 0, time.UTC)) {
		t.Errorf("events = %+v, want one at 08:00 UTC", ev)
	}
	for _, in := range []string{now + "\n+0300\nEurope/Paris\n", now + "\n+0100\n../../etc/x\n", now + "\n+0100\nNo/Such_Zone\n"} {
		c, err := ParseClock([]byte(in))
		if err != nil {
			t.Fatal(err)
		}
		if c.Zone.String() == "Europe/Paris" || strings.Contains(c.Zone.String(), "/") {
			t.Errorf("ParseClock(%q) used zone %s, want the fixed offset", in, c.Zone)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(journal))
	f.Fuzz(func(_ *testing.T, b []byte) {
		ParseJournal(b)
		ParseAptHistory(b, time.UTC)
		ParseDpkgLog(b, time.UTC)
		ParseDnfRPMLog(b)
		ParseAudit(b)
		_, _ = ParseClock(b)
	})
}
