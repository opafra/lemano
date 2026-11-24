// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// writeFileAtomic replaces the file at name with data, so that a reader
// sees either the old file or the new one whole, never part of it: data
// goes to a temporary file in the same folder, which is then renamed over
// name. The temporary file is hidden and does not end in name's
// extension, so a reader that picks files by extension (node_exporter's
// *.prom) skips it.
//
// A new file gets the mode a shell redirect gives one, 0666 less the
// umask; an existing file keeps its mode, as with a redirect.
func writeFileAtomic(name string, data []byte) error {
	return writeAtomic(name, data, false)
}

// writePrivateFileAtomic is writeFileAtomic for a file that describes a
// server: it is always readable by its owner alone, whatever the umask
// and whatever the file it replaces was.
func writePrivateFileAtomic(name string, data []byte) error {
	return writeAtomic(name, data, true)
}

func writeAtomic(name string, data []byte, private bool) (err error) {
	dir, base := filepath.Split(name)
	if base == "" {
		return usagef("--out %q names a folder, not a file", name)
	}
	keep := os.FileMode(0)
	if fi, err := os.Stat(name); err == nil {
		if !fi.Mode().IsRegular() {
			return usagef("--out %q is not a regular file", name)
		}
		keep = fi.Mode().Perm()
	}
	create := os.FileMode(0o666)
	if private {
		create, keep = 0o600, 0o600
	}
	var (
		f   *os.File
		tmp string
	)
	for range 10 {
		tmp = filepath.Join(dir, "."+base+"."+rand.Text()[:10]+".tmp")
		// The kernel applies the umask to 0666, as it does for a redirect.
		f, err = os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, create) //nolint:gosec // G302,G304: the mode a shell redirect gives, or 0600; the path is the user's own --out
		if !errors.Is(err, fs.ErrExist) {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()
	if keep != 0 {
		if err = f.Chmod(keep); err != nil {
			return fmt.Errorf("write %s: %w", name, err)
		}
	}
	if _, err = f.Write(data); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	if err = f.Sync(); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	if err = f.Close(); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	if err = os.Rename(tmp, name); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	return nil
}
