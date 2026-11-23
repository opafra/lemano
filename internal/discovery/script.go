// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"cmp"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/opafra/lemano/internal/files"
	"github.com/opafra/lemano/internal/kinds"
	"github.com/opafra/lemano/internal/wire"
)

// ScriptVersion is the version of the discovery scripts, sent in the
// header of their streams. It changes whenever their output changes.
const ScriptVersion = "0.5.0"

// DefaultStepTimeout is the time limit of one step when none is given.
const DefaultStepTimeout = 60 * time.Second

// FactsKind is the name under which the facts step runs and reports its
// errors.
const FactsKind = "fact"

// maxPassIDLen bounds a pass ID; "pass-" and a UUID take 41 bytes.
const maxPassIDLen = 128

//go:embed identity.sh
var factsStep string

//go:embed frame.sh
var frame string

// Step is one kind's step in a discovery script.
type Step struct {
	// Kind is the kind's name: ASCII letters and digits.
	Kind string
	// Script is the step, a POSIX sh fragment.
	Script string
}

// InventoryOptions describes the first script of a pass, which reads the
// facts and every kind.
type InventoryOptions struct {
	// PassID names the pass in the stream's header. It may hold only
	// ASCII letters, digits, '.', '_' and '-'.
	PassID string
	// Helpers is the shell helper library placed in front of every step.
	Helpers string
	// Steps are the kinds' read steps, in the order they run. The facts
	// step runs first, unless NoFacts is set.
	Steps []Step
	// NoFacts leaves the facts step out: a script that reads some kinds
	// while another script of the same pass reads the facts.
	NoFacts bool
	// Inputs are lines sent to a kind's step on its standard input, by
	// kind: what the step printed for the next pass (Input.KeepData), as
	// the previous pass kept it. Not for the File kind, whose input is
	// PackageCheckPaths.
	Inputs map[string][]string
	// StepTimeout is the time limit of each step, rounded up to whole
	// seconds; zero means DefaultStepTimeout.
	StepTimeout time.Duration
	// IncludePaths and ExcludePaths are the target's extra paths to read
	// and paths to leave out, for the kinds that walk files. They are
	// passed to the steps as LEMANO_INCLUDE_PATHS and
	// LEMANO_EXCLUDE_PATHS, one absolute path per line.
	IncludePaths []string
	ExcludePaths []string
	// UserNames are the users whose own files the File kind reads, at
	// UserPaths, relative to each one's home. They are passed as
	// LEMANO_USER_NAMES and LEMANO_USER_PATHS, one per line.
	UserNames []string
	UserPaths []string
	// PackageCheck is how the File kind checks the package files: full,
	// fast or off, passed as LEMANO_PACKAGE_CHECK; empty means full.
	// PackageCheckPaths are the files the fast check checks, sent to the
	// File step on its standard input, one per line.
	PackageCheck      string
	PackageCheckPaths []string
	// PackageCheckTimeout is the full check's own time budget, rounded up
	// to whole seconds: the File step then gets it on top of the time
	// limit per step, as LEMANO_PACKAGE_CHECK_TIME. Zero leaves the full
	// check within the step's limit.
	PackageCheckTimeout time.Duration
}

// InventoryScript returns the first script of a pass, ready to be sent to
// `sh -s`: the facts step, then each kind's read step with
// LEMANO_OP=discover, each in a child shell under the time limit per
// step, all printing one record stream.
func InventoryScript(o InventoryOptions) ([]byte, error) {
	if !validPassID(o.PassID) {
		return nil, errors.New("pass ID must be 1 to 128 ASCII letters, digits, '.', '_' or '-'")
	}
	var b strings.Builder
	if err := writePreamble(&b, o.PassID, o.Helpers, o.StepTimeout); err != nil {
		return nil, err
	}
	for _, v := range []struct {
		name  string
		paths []string
	}{{"LEMANO_INCLUDE_PATHS", o.IncludePaths}, {"LEMANO_EXCLUDE_PATHS", o.ExcludePaths}} {
		for _, p := range v.paths {
			if !ValidPath(p) {
				return nil, fmt.Errorf("%s: %q is not an absolute path without control characters", v.name, p)
			}
		}
		b.WriteString(v.name + "=" + shellQuote(strings.Join(v.paths, "\n")) + "\nexport " + v.name + "\n")
	}
	for _, u := range o.UserNames {
		if u == "" || strings.ContainsAny(u, "/\n") || strings.ContainsFunc(u, func(r rune) bool { return r < ' ' || r == 0x7f }) {
			return nil, fmt.Errorf("user name %q is not valid", u)
		}
	}
	for _, p := range o.UserPaths {
		if !files.ValidUserPath(p) {
			return nil, fmt.Errorf("user path %q is not a path relative to a home", p)
		}
	}
	b.WriteString("LEMANO_USER_NAMES=" + shellQuote(strings.Join(o.UserNames, "\n")) + "\nexport LEMANO_USER_NAMES\n")
	b.WriteString("LEMANO_USER_PATHS=" + shellQuote(strings.Join(o.UserPaths, "\n")) + "\nexport LEMANO_USER_PATHS\n")
	// The files never read (files.RefusedPatterns), as find's patterns
	// and as one regular expression on a lowercase path.
	b.WriteString("LEMANO_REFUSED_NAMES=" + shellQuote(strings.Join(files.RefusedPatterns(), "\n")) + "\nexport LEMANO_REFUSED_NAMES\n")
	b.WriteString("LEMANO_REFUSED_RE=" + shellQuote(files.RefusedRegexp()) + "\nexport LEMANO_REFUSED_RE\n")
	switch o.PackageCheck {
	case "", "full", "fast", "off":
	default:
		return nil, fmt.Errorf("package check %q is not full, fast or off", o.PackageCheck)
	}
	for _, p := range o.PackageCheckPaths {
		if !ValidPath(p) {
			return nil, fmt.Errorf("package check path %q is not an absolute path without control characters", p)
		}
	}
	b.WriteString("LEMANO_PACKAGE_CHECK=" + cmp.Or(o.PackageCheck, "full") + "\nexport LEMANO_PACKAGE_CHECK\n")
	b.WriteString(frame)
	b.WriteString("\nlemano_header\n{\n")
	if !o.NoFacts {
		b.WriteString("lemano_run " + FactsKind + " " + shellQuote(factsStep) + "\n")
	}
	seen := map[string]bool{FactsKind: true}
	for _, s := range o.Steps {
		if !validKindName(s.Kind) || seen[s.Kind] {
			return nil, fmt.Errorf("step %q: a kind name is ASCII letters and digits, once per script", s.Kind)
		}
		seen[s.Kind] = true
		if strings.Contains(s.Script, "\r") {
			return nil, fmt.Errorf("step %s has carriage returns", s.Kind)
		}
		if s.Kind == ContentKind && o.PackageCheck == "fast" {
			// The list can be long (after an upgrade, every file of the
			// upgraded packages): it reaches the step on its standard
			// input, which has no size limit, never in its environment
			// or its arguments, which the kernel bounds at each exec.
			// printf is a shell builtin: its arguments are not an exec's.
			// A here-document would do the same, but some shells keep a
			// long one in a temporary file, and nothing is written on
			// the host.
			b.WriteString("printf '%s\\n'")
			for _, p := range o.PackageCheckPaths {
				b.WriteString(" " + shellQuote(p))
			}
			b.WriteString(" | lemano_run_input " + s.Kind + " " + shellQuote(s.Script) + "\n")
			continue
		}
		if lines, ok := o.Inputs[s.Kind]; ok && s.Kind != ContentKind {
			// What the step kept from the previous pass, on its standard
			// input in the same way.
			b.WriteString("printf '%s\\n'")
			for _, l := range lines {
				if strings.ContainsAny(l, "\x00\n\r") {
					return nil, fmt.Errorf("input of step %s: a line holds a NUL byte or a line break", s.Kind)
				}
				b.WriteString(" " + shellQuote(l))
			}
			b.WriteString(" | lemano_run_input " + s.Kind + " " + shellQuote(s.Script) + "\n")
			continue
		}
		if s.Kind == ContentKind && o.PackageCheck != "fast" && o.PackageCheck != "off" && o.PackageCheckTimeout > 0 {
			// The full check runs rarely and reads every package file: it
			// has a budget of its own, in a subshell so that the larger
			// limit holds for this step only.
			budget := int64(math.Ceil(o.PackageCheckTimeout.Seconds()))
			b.WriteString("(\nLEMANO_PACKAGE_CHECK_TIME=" + strconv.FormatInt(budget, 10) +
				"\nLEMANO_COMMAND_TIMEOUT=$((LEMANO_COMMAND_TIMEOUT + LEMANO_PACKAGE_CHECK_TIME))" +
				"\nexport LEMANO_PACKAGE_CHECK_TIME LEMANO_COMMAND_TIMEOUT\nlemano_run " + s.Kind + " " + shellQuote(s.Script) + "\n)\n")
			continue
		}
		b.WriteString("lemano_run " + s.Kind + " " + shellQuote(s.Script) + "\n")
	}
	b.WriteString("} </dev/null | lemano_footer\n")
	return []byte(b.String()), nil
}

// contentBatch is how many paths the content script decodes at once.
const contentBatch = 256

// ContentScript returns the second script of a pass: it prints the
// content of each listed file as C records, in 48 KiB chunks, and an E
// record for a file it cannot read. Paths travel base64-encoded, so any
// byte in a path is safe.
func ContentScript(passID, helpers string, stepTimeout time.Duration, paths []string) ([]byte, error) {
	if !validPassID(passID) {
		return nil, errors.New("pass ID must be 1 to 128 ASCII letters, digits, '.', '_' or '-'")
	}
	var b strings.Builder
	if err := writePreamble(&b, passID, helpers, stepTimeout); err != nil {
		return nil, err
	}
	b.WriteString(frame)
	b.WriteString("\nlemano_header\n{\n")
	// Paths without a line break are decoded in batches, one process
	// each, not one per file; the others one by one.
	var batch []string
	flush := func() {
		if len(batch) == 0 {
			return
		}
		b.WriteString("lemano_content_batch " + base64.StdEncoding.EncodeToString([]byte(strings.Join(batch, "\n")+"\n")))
		for _, p := range batch {
			b.WriteString(" " + base64.StdEncoding.EncodeToString([]byte(p)))
		}
		b.WriteString("\n")
		batch = batch[:0]
	}
	for _, p := range paths {
		if p == "" || strings.ContainsRune(p, 0) {
			return nil, errors.New("a content path is empty or holds a NUL byte")
		}
		if strings.Contains(p, "\n") {
			b.WriteString("lemano_content " + base64.StdEncoding.EncodeToString([]byte(p)) + "\n")
			continue
		}
		if batch = append(batch, p); len(batch) == contentBatch {
			flush()
		}
	}
	flush()
	b.WriteString("} </dev/null | lemano_footer\n")
	return []byte(b.String()), nil
}

// IdentityScript returns an inventory script that reads the facts only,
// with the built-in helper library.
func IdentityScript(passID string) ([]byte, error) {
	set, err := kinds.Builtin()
	if err != nil {
		return nil, err
	}
	return InventoryScript(InventoryOptions{PassID: passID, Helpers: set.Helpers()})
}

func writePreamble(b *strings.Builder, passID, helpers string, timeout time.Duration) error {
	if strings.Contains(helpers, "\r") {
		return errors.New("the helper library has carriage returns")
	}
	if timeout <= 0 {
		timeout = DefaultStepTimeout
	}
	secs := int64(math.Ceil(timeout.Seconds()))
	b.WriteString("LEMANO_PASS_ID=" + passID + "\n")
	b.WriteString("LEMANO_WIRE=" + strconv.Itoa(wire.Version) + "\n")
	b.WriteString("LEMANO_SCRIPT_VERSION=" + ScriptVersion + "\n")
	b.WriteString("LEMANO_COMMAND_TIMEOUT=" + strconv.FormatInt(secs, 10) + "\nexport LEMANO_COMMAND_TIMEOUT\n")
	b.WriteString("lemano_lib=" + shellQuote(helpers) + "\n")
	return nil
}

// shellQuote quotes s for POSIX sh: in single quotes, with each single
// quote written as '\”.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ValidPath reports whether p is an absolute path without control
// characters, as target files may name for discovery.
func ValidPath(p string) bool {
	if !strings.HasPrefix(p, "/") || len(p) > 4096 {
		return false
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func validKindName(s string) bool {
	if s == "" || len(s) > 63 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

func validPassID(s string) bool {
	if s == "" || len(s) > maxPassIDLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}
