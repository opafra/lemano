// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package attribution

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/opafra/lemano/internal/dnfhistory"
)

// PackageEvent is one package operation a package manager logged.
type PackageEvent struct {
	Source string
	At     time.Time
	// Name is the package's name; Arch its architecture when the log
	// gives one.
	Name, Arch string
	Action     string
	// Version is the version after the operation, when the log gives it.
	Version string
	// User and UID are who asked, when the log says.
	User string
	UID  *int64
	// Program and Cmdline are the command that ran it, when the log
	// gives it. Cmdline is sensitive.
	Program, Cmdline string
}

// CommandEvent is one command run through sudo.
type CommandEvent struct {
	At    time.Time
	User  string
	RunAs string
	// PWD is the directory it ran in.
	PWD string
	// Command is the command line as sudo logged it. It is sensitive.
	Command string
}

// LoginEvent is one SSH login.
type LoginEvent struct {
	At                      time.Time
	User, From, Method, Key string
}

// AuditEvent is one system call auditd recorded, with the paths it
// touched.
type AuditEvent struct {
	At time.Time
	// AUID is the login user ID (the user who logged in, whatever they
	// became since); nil when unset.
	AUID      *int64
	Exe, Comm string
	Rule      string
	Paths     []string
	serial    string
	cwd       string
}

// Events are the records read from a host for one period.
type Events struct {
	Packages []PackageEvent
	Commands []CommandEvent
	Logins   []LoginEvent
	Audit    []AuditEvent
}

// Clock is the host's time when the evidence script ran, and its offset
// from UTC, which the logs that write local times use.
type Clock struct {
	Now  time.Time
	Zone *time.Location
}

// ParseClock reads the clock source: seconds since the epoch, then the
// UTC offset as date +%z prints it, and optionally the name of the host's
// time zone (Europe/Paris). With a name this machine's time zone database
// knows, local times are read in that zone, so that a log line of another
// season gets its own offset; otherwise in today's offset.
func ParseClock(b []byte) (Clock, error) {
	f := strings.Fields(string(b))
	if len(f) != 2 && len(f) != 3 {
		return Clock{}, errors.New("the host's clock was not received")
	}
	secs, err := strconv.ParseInt(f[0], 10, 64)
	if err != nil {
		return Clock{}, errors.New("the host's clock is not a number of seconds")
	}
	off, err := time.Parse("-0700", f[1])
	if err != nil {
		return Clock{}, errors.New("the host's UTC offset is not valid")
	}
	_, offset := off.Zone()
	now := time.Unix(secs, 0).UTC()
	if len(f) == 3 && zoneName.MatchString(f[2]) {
		// The zone must agree with the offset the host printed now: a
		// zone this machine knows by another rule is not used.
		if loc, err := time.LoadLocation(f[2]); err == nil {
			if _, o := now.In(loc).Zone(); o == offset {
				return Clock{Now: now, Zone: loc}, nil
			}
		}
	}
	return Clock{Now: now, Zone: time.FixedZone(f[1], offset)}, nil
}

// zoneName is a time zone name of the zoneinfo database: parts of
// letters, digits, "_", "+" and "-" joined by "/", never "..".
var zoneName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+)*$`)

// lines calls fn for each line of b.
func lines(b []byte, fn func(string)) {
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		fn(sc.Text())
	}
}

// aptPackage is one package of an apt history line: name:arch (version)
// or name:arch (old, new) or name:arch (version, automatic).
var aptPackage = regexp.MustCompile(`([^\s,()]+) \(([^)]*)\)`)

// ParseAptHistory reads apt's history log: entries of Start-Date,
// Commandline, Requested-By and the lists of packages each action
// changed. Local times are read in zone.
func ParseAptHistory(b []byte, zone *time.Location) []PackageEvent {
	var (
		out                    []PackageEvent
		at                     time.Time
		ok                     bool
		cmdline, program, user string
		uid                    *int64
	)
	lines(b, func(line string) {
		key, value, found := strings.Cut(line, ": ")
		if !found {
			return
		}
		switch key {
		case "Start-Date":
			t, err := time.ParseInLocation("2006-01-02  15:04:05", value, zone)
			at, ok = t.UTC(), err == nil
			cmdline, program, user, uid = "", "", "", nil
		case "Commandline":
			cmdline = value
			program, _, _ = strings.Cut(value, " ")
		case "Requested-By":
			// "alice (1000)"
			name, rest, _ := strings.Cut(value, " (")
			user = name
			if n, err := strconv.ParseInt(strings.TrimSuffix(rest, ")"), 10, 64); err == nil {
				uid = &n
			}
		case "Install", "Upgrade", "Remove", "Purge", "Downgrade", "Reinstall":
			if !ok {
				return
			}
			for _, m := range aptPackage.FindAllStringSubmatch(value, -1) {
				name, arch, _ := strings.Cut(m[1], ":")
				versions := strings.Split(m[2], ", ")
				version := versions[0]
				if key == "Upgrade" || key == "Downgrade" {
					version = versions[len(versions)-1]
				}
				if version == "automatic" {
					version = ""
				}
				if key == "Remove" || key == "Purge" {
					version = ""
				}
				out = append(out, PackageEvent{
					Source: "apt", At: at, Name: name, Arch: arch, Action: strings.ToLower(key),
					Version: version, User: user, UID: uid, Program: program, Cmdline: cmdline,
				})
			}
		}
	})
	return out
}

// ParseDpkgLog reads dpkg's log: lines "DATE TIME ACTION PKG:ARCH OLD NEW"
// for the actions install, upgrade, remove and purge. Local times are
// read in zone.
func ParseDpkgLog(b []byte, zone *time.Location) []PackageEvent {
	var out []PackageEvent
	lines(b, func(line string) {
		f := strings.Fields(line)
		if len(f) < 6 {
			return
		}
		switch f[2] {
		case "install", "upgrade", "remove", "purge":
		default:
			return
		}
		t, err := time.ParseInLocation("2006-01-02 15:04:05", f[0]+" "+f[1], zone)
		if err != nil {
			return
		}
		name, arch, _ := strings.Cut(f[3], ":")
		version := f[5]
		if version == "<none>" {
			version = ""
		}
		out = append(out, PackageEvent{Source: "dpkg", At: t.UTC(), Name: name, Arch: arch, Action: f[2], Version: version})
	})
	return out
}

// dnfRPMLine is one line of dnf's rpm log: "2026-10-25T13:24:43+0000
// SUBDEBUG Installed: nftables-1:1.0.9-9.el9_8.x86_64".
var dnfRPMLine = regexp.MustCompile(`^(\S+) SUBDEBUG ([A-Za-z]+): (\S+)$`)

// ParseDnfRPMLog reads dnf's rpm log.
func ParseDnfRPMLog(b []byte) []PackageEvent {
	var out []PackageEvent
	lines(b, func(line string) {
		m := dnfRPMLine.FindStringSubmatch(line)
		if m == nil {
			return
		}
		t, err := time.Parse("2006-01-02T15:04:05-0700", m[1])
		if err != nil {
			return
		}
		name, version, arch, ok := splitNEVRA(m[3])
		if !ok {
			return
		}
		action := strings.ToLower(m[2])
		switch action {
		case "installed":
			action = "install"
		case "erase", "erased":
			action = "remove"
		}
		out = append(out, PackageEvent{Source: "dnf-rpm", At: t.UTC(), Name: name, Arch: arch, Action: action, Version: version})
	})
	return out
}

// splitNEVRA splits name-[epoch:]version-release.arch.
func splitNEVRA(s string) (name, version, arch string, ok bool) {
	dot := strings.LastIndexByte(s, '.')
	if dot <= 0 {
		return "", "", "", false
	}
	nevr := s[:dot]
	arch = s[dot+1:]
	r := strings.LastIndexByte(nevr, '-')
	if r <= 0 {
		return "", "", "", false
	}
	v := strings.LastIndexByte(nevr[:r], '-')
	if v <= 0 {
		return "", "", "", false
	}
	return nevr[:v], nevr[v+1:], arch, true
}

// DnfEvents turns dnf's transactions into package events, with the user
// name of each transaction's login user when users knows it.
func DnfEvents(ts []dnfhistory.Transaction, users map[int64]string) []PackageEvent {
	var out []PackageEvent
	for _, t := range ts {
		var uid *int64
		user := ""
		if t.UID >= 0 {
			n := t.UID
			uid = &n
			user = users[n]
		}
		for _, it := range t.Items {
			action := it.Action.String()
			if action == "" || it.Action == dnfhistory.ActionUpgraded || it.Action == dnfhistory.ActionDowngraded ||
				it.Action == dnfhistory.ActionObsoleted || it.Action == dnfhistory.ActionReinstalled {
				// The replaced version: the item of the new version says it.
				continue
			}
			out = append(out, PackageEvent{
				Source: "dnf", At: t.End, Name: it.Name, Arch: it.Arch, Action: action,
				User: user, UID: uid, Cmdline: t.Cmdline,
			})
		}
	}
	return out
}

// journalLine is one line of journalctl -o short-unix: seconds since the
// epoch with a fraction, the host name, the identifier with the process
// ID, and the message.
var journalLine = regexp.MustCompile(`^(\d+)(?:\.(\d{1,9}))? \S+ ([A-Za-z0-9_.-]+)\[\d+\]: (.*)$`)

// sshdAccepted is sshd's message for a successful login.
var sshdAccepted = regexp.MustCompile(`^Accepted (\S+) for (\S+) from (\S+) port \d+ [^\s:]+(?:: \S+ (\S+))?`)

// ParseJournal reads the sudo and sshd messages of the journal.
func ParseJournal(b []byte) (cmds []CommandEvent, logins []LoginEvent) {
	lines(b, func(line string) {
		m := journalLine.FindStringSubmatch(line)
		if m == nil {
			return
		}
		secs, _ := strconv.ParseInt(m[1], 10, 64)
		nanos := int64(0)
		if m[2] != "" {
			frac := m[2] + strings.Repeat("0", 9-len(m[2]))
			nanos, _ = strconv.ParseInt(frac, 10, 64)
		}
		at := time.Unix(secs, nanos).UTC()
		switch m[3] {
		case "sudo":
			if c, ok := parseSudo(m[4]); ok {
				c.At = at
				cmds = append(cmds, c)
			}
		case "sshd", "sshd-session":
			if a := sshdAccepted.FindStringSubmatch(m[4]); a != nil {
				logins = append(logins, LoginEvent{At: at, Method: a[1], User: a[2], From: a[3], Key: a[4]})
			}
		}
	})
	return cmds, logins
}

// ParseSudoExport reads the messages logged under sudo's name, in the
// journal's export format, and returns the commands of those that lost
// their program: the journal reads a sender's program from its process,
// which may have exited before its message was stored. Such a message is
// kept only when the user it names is the one who sent it (_UID, given
// by the kernel), so that a user can claim no command for another. A
// message that kept its program is read from the journal source.
func ParseSudoExport(b []byte, users map[int64]string) []CommandEvent {
	var cmds []CommandEvent
	exportEntries(b, func(f map[string]string) {
		if _, ok := f["_COMM"]; ok {
			return
		}
		if _, ok := f["_EXE"]; ok {
			return
		}
		uid, err := strconv.ParseInt(f["_UID"], 10, 64)
		if err != nil {
			return
		}
		c, ok := parseSudo(f["MESSAGE"])
		if !ok || users[uid] != c.User {
			return
		}
		ts := f["_SOURCE_REALTIME_TIMESTAMP"]
		if ts == "" {
			ts = f["__REALTIME_TIMESTAMP"]
		}
		usec, err := strconv.ParseInt(ts, 10, 64)
		if err != nil {
			return
		}
		c.At = time.UnixMicro(usec).UTC()
		cmds = append(cmds, c)
	})
	return cmds
}

// exportEntries calls fn with the fields of each entry of the journal's
// export format: entries end with an empty line; a field is NAME=value
// on one line, or, when its value is binary, NAME on a line, the value's
// size as 64-bit little-endian, the value and a newline. An entry
// without its empty line, cut short, is dropped: a field it lacks may
// only have been cut.
func exportEntries(b []byte, fn func(map[string]string)) {
	f := map[string]string{}
	for len(b) > 0 {
		line, rest, found := bytes.Cut(b, []byte{'\n'})
		if !found {
			return
		}
		if len(line) == 0 {
			if len(f) > 0 {
				fn(f)
				f = map[string]string{}
			}
			b = rest
			continue
		}
		if name, value, ok := bytes.Cut(line, []byte{'='}); ok {
			f[string(name)] = string(value)
			b = rest
			continue
		}
		if len(rest) < 8 {
			return
		}
		n := binary.LittleEndian.Uint64(rest[:8])
		rest = rest[8:]
		if n >= uint64(len(rest)) || rest[n] != '\n' {
			return
		}
		f[string(line)] = string(rest[:n])
		b = rest[n+1:]
	}
}

// parseSudo reads sudo's message for a command it ran:
//
//	alice : TTY=pts/0 ; PWD=/home/alice ; USER=root ; COMMAND=/usr/bin/vim /etc/hosts
//
// A message that begins with anything but these fields (a refused
// command, a wrong password) is not a command that ran.
func parseSudo(msg string) (CommandEvent, bool) {
	user, rest, ok := strings.Cut(strings.TrimSpace(msg), " : ")
	if !ok || user == "" || strings.ContainsAny(user, " \t") {
		return CommandEvent{}, false
	}
	rest = strings.TrimSpace(rest)
	if !strings.HasPrefix(rest, "TTY=") && !strings.HasPrefix(rest, "PWD=") {
		return CommandEvent{}, false
	}
	c := CommandEvent{User: user}
	for rest != "" {
		if cmd, found := strings.CutPrefix(rest, "COMMAND="); found {
			c.Command = cmd
			return c, c.Command != ""
		}
		field, next, found := strings.Cut(rest, " ; ")
		if !found {
			return CommandEvent{}, false
		}
		key, value, _ := strings.Cut(field, "=")
		switch key {
		case "PWD":
			c.PWD = value
		case "USER":
			c.RunAs = value
		}
		rest = next
	}
	return CommandEvent{}, false
}

// auditField finds key=value in an audit record: a quoted string, a hex
// string (auditd's encoding of a value with special characters), or a
// bare word.
func auditField(rec, key string) (string, bool) {
	i := 0
	for {
		j := strings.Index(rec[i:], key+"=")
		if j < 0 {
			return "", false
		}
		j += i
		if j == 0 || rec[j-1] == ' ' {
			v := rec[j+len(key)+1:]
			if strings.HasPrefix(v, `"`) {
				end := strings.IndexByte(v[1:], '"')
				if end < 0 {
					return "", false
				}
				return v[1 : end+1], true
			}
			if end := strings.IndexAny(v, " \x1d"); end >= 0 {
				v = v[:end]
			}
			return v, true
		}
		i = j + len(key) + 1
	}
}

// auditPath decodes a PATH name: quoted, or hex for a name with special
// characters; (null) for none.
func auditPath(rec string) (string, bool) {
	v, ok := auditField(rec, "name")
	if !ok || v == "(null)" || v == "" {
		return "", false
	}
	j := strings.Index(rec, "name=")
	if rec[j+5] != '"' {
		b, err := hex.DecodeString(v)
		if err != nil {
			return "", false
		}
		v = string(b)
	}
	return v, true
}

// auditStamp reads msg=audit(SECONDS.MILLIS:SERIAL).
var auditStamp = regexp.MustCompile(`^type=([A-Z]+) msg=audit\((\d+)\.(\d+):(\d+)\):`)

// ParseAudit reads auditd's SYSCALL, CWD and PATH records and joins them
// by event serial number. Only successful calls count.
func ParseAudit(b []byte) []AuditEvent {
	var out []AuditEvent
	index := map[string]int{}
	get := func(serial string, at time.Time) *AuditEvent {
		i, ok := index[serial]
		if !ok {
			out = append(out, AuditEvent{serial: serial, At: at})
			i = len(out) - 1
			index[serial] = i
		}
		return &out[i]
	}
	failed := map[string]bool{}
	lines(b, func(rec string) {
		m := auditStamp.FindStringSubmatch(rec)
		if m == nil {
			return
		}
		secs, _ := strconv.ParseInt(m[2], 10, 64)
		ms, _ := strconv.ParseInt(m[3], 10, 64)
		at := time.Unix(secs, ms*int64(time.Millisecond)).UTC()
		serial := m[2] + ":" + m[4]
		e := get(serial, at)
		switch m[1] {
		case "SYSCALL":
			if v, _ := auditField(rec, "success"); v == "no" {
				failed[serial] = true
			}
			if v, ok := auditField(rec, "auid"); ok {
				if n, err := strconv.ParseInt(v, 10, 64); err == nil && n != 4294967295 && n >= 0 {
					e.AUID = &n
				}
			}
			e.Exe, _ = auditField(rec, "exe")
			e.Comm, _ = auditField(rec, "comm")
			if k, ok := auditField(rec, "key"); ok && k != "(null)" {
				e.Rule = k
			}
		case "CWD":
			e.cwd, _ = auditField(rec, "cwd")
		case "PATH":
			if p, ok := auditPath(rec); ok {
				e.Paths = append(e.Paths, p)
			}
		}
	})
	kept := out[:0]
	for _, e := range out {
		if failed[e.serial] || len(e.Paths) == 0 {
			continue
		}
		for i, p := range e.Paths {
			if !strings.HasPrefix(p, "/") && e.cwd != "" {
				e.Paths[i] = joinPath(e.cwd, p)
			}
		}
		kept = append(kept, e)
	}
	return kept
}
