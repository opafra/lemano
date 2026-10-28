// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package sibling finds and runs the programs that extend lemano.
//
// A sibling is an executable called lemano-NAME in the same folder as the
// running lemano. The folder is the only place looked in: a program found
// on PATH is run with the user's rights and can be put there by anyone who
// can write to a folder on it, so PATH is never searched. The names of
// siblings are lowercase letters and digits.
package sibling

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// Prefix starts the file name of every sibling.
const Prefix = "lemano-"

// maxName is the longest sibling name.
const maxName = 32

// ValidName reports whether name can be a sibling's name: one to 32
// lowercase letters and digits.
func ValidName(name string) bool {
	if name == "" || len(name) > maxName {
		return false
	}
	for i := 0; i < len(name); i++ {
		if c := name[i]; (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// ErrNotFound means a sibling is not in the folder.
var ErrNotFound = errors.New("no such program in the folder of lemano")

// NotFoundError says which sibling is missing and where it was looked for.
type NotFoundError struct {
	Name   string
	Folder string
}

func (e *NotFoundError) Error() string {
	return fmt.Sprintf("there is no %s%s program in %s, the folder of this lemano; programs that extend lemano are installed there, and are never searched for on PATH", Prefix, e.Name, e.Folder)
}

// Is reports whether target is [ErrNotFound].
func (e *NotFoundError) Is(target error) bool { return target == ErrNotFound }

// Folder returns the folder of the running executable, with symbolic
// links resolved, so that a lemano reached through a link finds the
// siblings that were installed beside the real file.
func Folder() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("find the running executable: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", fmt.Errorf("find the running executable: %w", err)
	}
	return filepath.Dir(resolved), nil
}

func fileName(name string) string {
	if runtime.GOOS == "windows" {
		return Prefix + name + ".exe"
	}
	return Prefix + name
}

// Path returns the path of the sibling name in folder. The sibling must be
// a regular file, executable where the system has that notion; a link is
// followed, so that an installation by links works.
func Path(folder, name string) (string, error) {
	if !ValidName(name) {
		return "", fmt.Errorf("%q is not the name of a program: lowercase letters and digits only", name)
	}
	p := filepath.Join(folder, fileName(name))
	info, err := os.Stat(p)
	if err != nil || !info.Mode().IsRegular() {
		return "", &NotFoundError{Name: name, Folder: folder}
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		return "", &NotFoundError{Name: name, Folder: folder}
	}
	return p, nil
}

// List returns the names of the siblings in folder, sorted.
func List(folder string) []string {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		name, ok := strings.CutPrefix(e.Name(), Prefix)
		if runtime.GOOS == "windows" {
			name = strings.TrimSuffix(name, ".exe")
		}
		if !ok || !ValidName(name) {
			continue
		}
		if _, err := Path(folder, name); err == nil {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// Streams are the standard streams a sibling is given.
type Streams struct {
	In       io.Reader
	Out, Err io.Writer
}

// Run runs the sibling name from folder with args and the process's
// environment, and returns its exit code. A sibling that cannot be started
// is an error; one that exits non-zero is not, its code is returned. It
// is not stopped when lemano is: an interrupt reaches both, and the
// sibling ends in its own way.
func Run(folder, name string, args []string, s Streams) (int, error) {
	p, err := Path(folder, name)
	if err != nil {
		return 0, err
	}
	cmd := exec.Command(p, args...) //nolint:gosec // a program installed beside lemano, named by the user
	cmd.Stdin, cmd.Stdout, cmd.Stderr = s.In, s.Out, s.Err
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			if code := ee.ExitCode(); code >= 0 {
				return code, nil
			}
			// Killed by a signal.
			return 128 + 15, nil
		}
		return 0, fmt.Errorf("run %s%s: %w", Prefix, name, err)
	}
	return 0, nil
}
