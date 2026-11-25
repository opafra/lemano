// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package writestep

import (
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/opafra/lemano/internal/kinds"
)

// Version is the version of the write step's script and answer format. It
// changes whenever either does.
const Version = "0.1.0"

// TrialDir is the folder, on the host, that holds one folder per trial.
const TrialDir = "/var/lib/lemano/trial"

// The accepted trial windows. The engine and the CLI may accept less: the
// script takes any whole number of seconds in this range.
const (
	MinTrialWindow = time.Second
	MaxTrialWindow = time.Hour
)

// Absent is the expected state of a file to create.
const Absent = "absent"

// The validators a [Write] may name. A validator checks the new file before
// it replaces the old one.
const (
	// ValidatorNone runs no check.
	ValidatorNone = ""
	// ValidatorSSHD runs sshd -t -f on the new file.
	ValidatorSSHD = "sshd"
	// ValidatorSudoers runs visudo -c -f on the new file.
	ValidatorSudoers = "sudoers"
)

// MaxContent bounds the content of one file. The engine stores no larger
// content, so a larger file is a mistake.
const MaxContent = 16 << 20

//go:embed write.sh
var writeSh string

//go:embed writefile.sh
var writeFileSh string

//go:embed undo.sh
var undoSh string

var (
	sha256Re  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	modeRe    = regexp.MustCompile(`^[0-7]{4}$`)
	accountRe = regexp.MustCompile(`^[A-Za-z0-9_.][A-Za-z0-9._-]*$`)
	sysctlRe  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./-]*$`)
	unitRe    = regexp.MustCompile(`^[A-Za-z0-9_.@:][A-Za-z0-9_.@:-]*\.service$`)
	trialIDRe = regexp.MustCompile(`^[a-z0-9]{8,32}$`)
)

// Change is one request to the write step: a [Write], [Delete], [Sysctl] or
// [Reload].
type Change interface {
	// record returns the request's line, without the trailing newline.
	record() (string, error)
	// op returns the request's letter.
	op() Op
	// subject returns what the answer to the request is about, as the
	// answer carries it.
	subject() string
}

// Write replaces or creates a regular file.
type Write struct {
	// Path is the absolute path of the file.
	Path string
	// Content is the file's new content.
	Content []byte
	// Mode is the permission bits in octal, with the set-user-ID,
	// set-group-ID and sticky bits: four digits, "0644".
	Mode string
	// Owner and Group are names or numbers.
	Owner, Group string
	// Expect is the SHA-256, in lower-case hexadecimal, the file must have
	// now, or [Absent] for a file that must not exist yet. The write is
	// refused ("changed since the preview") otherwise.
	Expect string
	// Validator is [ValidatorNone], [ValidatorSSHD] or [ValidatorSudoers].
	Validator string
}

// Delete removes a regular file.
type Delete struct {
	// Path is the absolute path of the file.
	Path string
	// Expect is the SHA-256, in lower-case hexadecimal, the file must have.
	Expect string
}

// Sysctl sets a live kernel value with sysctl -w. The persisted value is
// restored by writing the files that set it.
type Sysctl struct {
	// Key is the parameter in dotted form (net.ipv4.ip_forward) or with
	// slashes (net/ipv4/ip_forward).
	Key string
	// Value is the new value, on one line and not empty.
	Value string
}

// Reload asks systemd to reload a service unit, once at least one file or
// key was changed in the same run. Reloading sshd (ssh.service or
// sshd.service) happens only after sshd -t passes on the configuration as
// it then is. ufw.service has no reload action: the step runs ufw reload.
type Reload struct {
	// Unit is the unit's name with its .service suffix.
	Unit string
	// Port and Address are where the target connects, for a reload of the
	// SSH server: when it listened there before the restart, the host
	// checks that it still does after it, and undoes the trial at once
	// when it does not. Port 0 asks for no check; Address is an IP address
	// or empty.
	Port    int
	Address string
}

// Trial arms an automatic undo before anything is written.
type Trial struct {
	// ID names the trial's folder and timer: 8 to 32 lower-case letters
	// and digits. [NewTrialID] makes one.
	ID string
	// Window is how long the host waits for [Confirm] before it undoes the
	// changes, in whole seconds from [MinTrialWindow] to [MaxTrialWindow].
	Window time.Duration
}

// Request is everything one run of the write step does.
type Request struct {
	// Trial, when set, arms an undo timer first. If it cannot be armed
	// nothing else is done.
	Trial *Trial
	// Changes are the writes, deletes, sysctl values and reloads.
	Changes []Change
	// Helpers is the shell helper library of the kinds. Empty means the
	// built-in one.
	Helpers string
	// Timeout bounds the step on the host instead of the target's
	// command timeout: one step writes many files. Zero means the command
	// timeout.
	Timeout time.Duration

	// trialDir, systemdDir and unitDir replace the host's folders in tests.
	trialDir, systemdDir, unitDir string
}

// Op is the letter of a kind of request, and of the answer to it.
type Op byte

// The operations an answer is about.
const (
	OpTrial   Op = 'T'
	OpWrite   Op = 'W'
	OpDelete  Op = 'D'
	OpSysctl  Op = 'S'
	OpReload  Op = 'R'
	OpConfirm Op = 'C'
	OpUndo    Op = 'U'
)

// String returns the operation's letter.
func (o Op) String() string { return string(rune(o)) }

func (Write) op() Op  { return OpWrite }
func (Delete) op() Op { return OpDelete }
func (Sysctl) op() Op { return OpSysctl }
func (Reload) op() Op { return OpReload }

func (w Write) subject() string  { return w.Path }
func (d Delete) subject() string { return d.Path }
func (s Sysctl) subject() string { return s.Key }
func (r Reload) subject() string { return r.Unit }

// Ordered returns the changes in the order the step runs them, which is
// the order of its answers: writes and deletes as given, then sysctl
// values, then reloads. The trial, if any, is answered before all of them.
func (r Request) Ordered() []Change {
	var files, keys, units []Change
	for _, c := range r.Changes {
		switch c.(type) {
		case Sysctl:
			keys = append(keys, c)
		case Reload:
			units = append(units, c)
		default:
			files = append(files, c)
		}
	}
	return append(append(files, keys...), units...)
}

// Count returns how many answers a complete run gives.
func (r Request) Count() int {
	n := len(r.Changes)
	if r.Trial != nil {
		n++
	}
	return n
}

// ErrInvalid marks a request that was refused before it was sent.
var ErrInvalid = errors.New("invalid write request")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

func validPath(p string) error {
	if !strings.HasPrefix(p, "/") || len(p) > 4096 || path.Clean(p) != p || p == "/" {
		return invalid("%q is not a clean absolute path of a file", p)
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return invalid("the path %q has a control character", p)
		}
	}
	return nil
}

func (w Write) record() (string, error) {
	if err := validPath(w.Path); err != nil {
		return "", err
	}
	if len(w.Content) > MaxContent {
		return "", invalid("%s: content over %d bytes", w.Path, MaxContent)
	}
	if !modeRe.MatchString(w.Mode) {
		return "", invalid("%s: mode %q is not four octal digits", w.Path, w.Mode)
	}
	if !accountRe.MatchString(w.Owner) || !accountRe.MatchString(w.Group) || len(w.Owner) > 64 || len(w.Group) > 64 {
		return "", invalid("%s: owner or group is not a plain name or number", w.Path)
	}
	if w.Expect != Absent && !sha256Re.MatchString(w.Expect) {
		return "", invalid("%s: the expected state is neither %q nor a SHA-256", w.Path, Absent)
	}
	validator := w.Validator
	switch validator {
	case ValidatorNone:
		validator = "-"
	case ValidatorSSHD, ValidatorSudoers:
	default:
		return "", invalid("%s: unknown validator %q", w.Path, w.Validator)
	}
	content := "-"
	if len(w.Content) > 0 {
		content = base64.StdEncoding.EncodeToString(w.Content)
	}
	// The SHA-256 of the content the host must find in the file it wrote,
	// before the rename.
	sum := sha256.Sum256(w.Content)
	return strings.Join([]string{"W", b64(w.Path), w.Mode, w.Owner, w.Group, w.Expect, validator, hex.EncodeToString(sum[:]), content}, "\t"), nil
}

func (d Delete) record() (string, error) {
	if err := validPath(d.Path); err != nil {
		return "", err
	}
	if !sha256Re.MatchString(d.Expect) {
		return "", invalid("%s: the expected state is not a SHA-256", d.Path)
	}
	return strings.Join([]string{"D", b64(d.Path), d.Expect}, "\t"), nil
}

func (s Sysctl) record() (string, error) {
	if !sysctlRe.MatchString(s.Key) || len(s.Key) > 256 {
		return "", invalid("%q is not a sysctl key", s.Key)
	}
	if s.Value == "" || len(s.Value) > 4096 || strings.ContainsAny(s.Value, "\n\r\x00") {
		return "", invalid("%s: the value is empty, too long or has a line break", s.Key)
	}
	return strings.Join([]string{"S", s.Key, b64(s.Value)}, "\t"), nil
}

func (r Reload) record() (string, error) {
	if !unitRe.MatchString(r.Unit) || len(r.Unit) > 256 {
		return "", invalid("%q is not a service unit name", r.Unit)
	}
	if r.Port < 0 || r.Port > 65535 || strings.Trim(r.Address, "0123456789abcdefABCDEF:.") != "" || len(r.Address) > 45 {
		return "", invalid("%s: the port or address to check is not valid", r.Unit)
	}
	if r.Port == 0 {
		return "R\t" + r.Unit, nil
	}
	return "R\t" + r.Unit + "\t" + strconv.Itoa(r.Port) + "\t" + r.Address, nil
}

func (t Trial) record() (string, error) {
	if !trialIDRe.MatchString(t.ID) {
		return "", invalid("trial ID %q is not 8 to 32 lower-case letters and digits", t.ID)
	}
	if t.Window < MinTrialWindow || t.Window > MaxTrialWindow || t.Window%time.Second != 0 {
		return "", invalid("trial window %s is not a whole number of seconds from %s to %s", t.Window, MinTrialWindow, MaxTrialWindow)
	}
	return "T\t" + t.ID + "\t" + strconv.FormatInt(int64(t.Window/time.Second), 10), nil
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// NewTrialID returns a random trial ID.
func NewTrialID() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("make a trial ID: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// Script returns the script that runs the request on a host, ready for
// `sh -s` as root.
func Script(r Request) ([]byte, error) {
	var lines []string
	if r.Trial != nil {
		l, err := r.Trial.record()
		if err != nil {
			return nil, err
		}
		lines = append(lines, l)
	}
	for _, c := range r.Ordered() {
		l, err := c.record()
		if err != nil {
			return nil, err
		}
		lines = append(lines, l)
	}
	if len(lines) == 0 {
		return nil, invalid("nothing to do")
	}
	return r.scriptFor(lines)
}

// scriptFor wraps request lines in the step's script.
func (r Request) scriptFor(lines []string) ([]byte, error) {
	var b strings.Builder
	if err := r.preamble(&b); err != nil {
		return nil, err
	}
	b.WriteString("lemano_w_records() {\n")
	for _, l := range lines {
		b.WriteString("printf '%s\\n' " + shellQuote(l) + "\n")
	}
	b.WriteString("}\nlemano_w_main\n")
	return []byte(b.String()), nil
}

// ConfirmScript returns the script that keeps the changes of a trial: it
// stops the timer and removes the trial's folder. The answer is an A record
// for [OpConfirm]; it is skipped when the trial is no longer there (the
// timer undid it, or it was confirmed already).
func ConfirmScript(trialID string) ([]byte, error) {
	return entryScript(Request{}, trialID, "lemano_w_confirm")
}

// UndoScript returns the script that undoes a trial now, without waiting
// for its timer. The answer is an A record for [OpUndo].
func UndoScript(trialID string) ([]byte, error) {
	return entryScript(Request{}, trialID, "lemano_w_undo")
}

func entryScript(r Request, trialID, fn string) ([]byte, error) {
	if !trialIDRe.MatchString(trialID) {
		return nil, invalid("trial ID %q is not 8 to 32 lower-case letters and digits", trialID)
	}
	var b strings.Builder
	if err := r.preamble(&b); err != nil {
		return nil, err
	}
	b.WriteString(fn + " " + shellQuote(trialID) + "\n")
	return []byte(b.String()), nil
}

// preamble writes the assignments and the step's functions.
func (r Request) preamble(b *strings.Builder) error {
	helpers := r.Helpers
	if helpers == "" {
		set, err := kinds.Builtin()
		if err != nil {
			return fmt.Errorf("load the helper library: %w", err)
		}
		helpers = set.Helpers()
	}
	for name, text := range map[string]string{"the helper library": helpers, "the write step": writeSh, "the file helpers": writeFileSh, "the undo script": undoSh} {
		if strings.Contains(text, "\r") {
			return fmt.Errorf("%s has carriage returns", name)
		}
	}
	trialDir, systemdDir, unitDir := r.trialDir, r.systemdDir, r.unitDir
	if trialDir == "" {
		trialDir = TrialDir
	}
	if systemdDir == "" {
		systemdDir = "/run/systemd/system"
	}
	if unitDir == "" {
		unitDir = "/etc/systemd/system"
	}
	b.WriteString("LEMANO_WRITE_VERSION=" + Version + "\n")
	b.WriteString("lemano_trial_dir=" + shellQuote(trialDir) + "\n")
	b.WriteString("lemano_systemd_dir=" + shellQuote(systemdDir) + "\n")
	b.WriteString("lemano_unit_dir=" + shellQuote(unitDir) + "\n")
	b.WriteString("lemano_lib=" + shellQuote(helpers) + "\n")
	b.WriteString("lemano_wlib=" + shellQuote(writeFileSh) + "\n")
	b.WriteString("lemano_undo_body=" + shellQuote(undoSh) + "\n")
	b.WriteString(writeSh)
	b.WriteString("\n")
	return nil
}

// shellQuote quotes s for POSIX sh, in single quotes.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
