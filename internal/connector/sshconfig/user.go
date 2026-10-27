// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package sshconfig

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/opafra/lemano/internal/connector"
)

// maxDebug bounds the debug output read from ssh -vvv -G: the files it
// reads and whether it parses the configuration a second time.
const maxDebug = 1 << 20

// The debug lines of ssh -vvv -G that say which files it reads.
var (
	readingLine   = regexp.MustCompile(`^debug1: Reading configuration data (.+)$`)
	includingLine = regexp.MustCompile(`^debug3: .* line \d+: Including file (.+) depth \d+`)
)

const reparseLine = "debug1: re-parsing configuration"

// debugInfo is what ssh -vvv -G said about how it read its configuration.
type debugInfo struct {
	files    []string // every file read, in order, each once
	included map[string]bool
	reparse  bool // a second, final pass was made
}

func parseDebug(stderr []byte) debugInfo {
	info := debugInfo{included: map[string]bool{}}
	sc := bufio.NewScanner(bytes.NewReader(stderr))
	sc.Buffer(make([]byte, 64<<10), maxDebug)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		switch {
		case line == reparseLine:
			info.reparse = true
		case readingLine.MatchString(line):
			f := readingLine.FindStringSubmatch(line)[1]
			if !slices.Contains(info.files, f) {
				info.files = append(info.files, f)
			}
		case includingLine.MatchString(line):
			info.included[includingLine.FindStringSubmatch(line)[1]] = true
		}
	}
	return info
}

// topLevel returns the files ssh read on its own account (the user's file
// and the system-wide one, or the file given with -F), not through an
// Include.
func (d debugInfo) topLevel() []string {
	var out []string
	for _, f := range d.files {
		if !d.included[f] {
			out = append(out, f)
		}
	}
	return out
}

// userConfigured tells whether the ssh configuration sets User for t when
// the value ssh prints, printed, is the local user name, which is also
// OpenSSH's default. First value wins in ssh_config, so a configuration
// that includes the files ssh read, then sets User to a value of its own
// last, prints that value only when no file set User.
//
// The comparison file reads exactly the same files: those ssh named in its
// debug output, in the same order, with the marking block in the same
// pass as the configuration's own (a "Match final" block only when ssh
// makes a final pass anyway, as a final pass can apply other blocks).
// When the files read through it are not the same, the answer would not
// be exact: it is then "not set", with a note.
func (r *Resolver) userConfigured(ctx context.Context, t connector.Target, printed string) (bool, string, error) {
	const unsure = "could not tell whether your ssh configuration sets User: "
	_, debug, err := r.run(ctx, t.Host, debugArgs(args(t, r.opts.ConfigFile)), maxDebug)
	if err != nil {
		return false, "", err
	}
	info := parseDebug(debug)
	top := info.topLevel()
	if len(top) == 0 {
		return false, "", nil
	}
	sentinel, err := sentinelUser()
	if err != nil {
		return false, "", err
	}
	var cfg strings.Builder
	for _, f := range top {
		if strings.ContainsAny(f, "\"\n*?[") {
			return false, unsure + "a file name has characters an Include cannot carry", nil
		}
		fmt.Fprintf(&cfg, "Include \"%s\"\n", f)
	}
	if info.reparse {
		cfg.WriteString("Match final all\n")
	} else {
		cfg.WriteString("Host *\n")
	}
	fmt.Fprintf(&cfg, "  User %s\n", sentinel)

	file, err := writeTemp(cfg.String())
	if err != nil {
		return false, "", err
	}
	defer func() { _ = os.Remove(file) }()
	out, debug2, err := r.run(ctx, t.Host, debugArgs(args(t, file)), maxDebug)
	if err != nil {
		return false, "", err
	}
	info2 := parseDebug(debug2)
	files := slices.DeleteFunc(info2.files, func(f string) bool { return f == file })
	if !slices.Equal(files, info.files) || info2.reparse != info.reparse {
		return false, unsure + "the files read through a comparison file differ (a relative Include in the system-wide file?)", nil
	}
	switch u := parse(out).first("user"); u {
	case sentinel:
		return false, "", nil
	case printed:
		return true, "", nil
	default:
		return false, unsure + "the comparison gave another user", nil
	}
}

// debugArgs adds -vvv to ssh -G arguments.
func debugArgs(a []string) []string {
	return append([]string{a[0], "-vvv"}, a[1:]...)
}

// sentinelUser is a user name no configuration sets.
func sentinelUser() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "lemano-unset-" + hex.EncodeToString(b), nil
}

// writeTemp writes a configuration file only this user can read and
// write, as ssh demands of a file given with -F.
func writeTemp(content string) (string, error) {
	f, err := os.CreateTemp("", "lemano-ssh-config-*")
	if err != nil {
		return "", fmt.Errorf("write a comparison ssh configuration: %w", err)
	}
	name := f.Name()
	_, werr := f.WriteString(content)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(name)
		return "", fmt.Errorf("write a comparison ssh configuration: %w", errors.Join(werr, cerr))
	}
	return name, nil
}
