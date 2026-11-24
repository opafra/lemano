// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"crypto/rand"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
)

// writeDeclarationDir writes a declaration document to dir/<document> and
// the files it names as sources below dir. The folders are readable by
// their owner alone, and so are the files, which describe a server. Each
// file replaces an earlier one atomically, and the document comes last,
// so a reader never finds a document that names a file not yet there.
// Nothing outside dir is written, whatever the paths say.
func writeDeclarationDir(dir, document string, doc []byte, files map[string][]byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("write %s: %w", dir, err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("write %s: %w", dir, err)
	}
	defer func() { _ = root.Close() }()
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if !filepath.IsLocal(filepath.FromSlash(name)) {
			return fmt.Errorf("write %s: %q is not a path below the folder", dir, name)
		}
		if err := writeInRoot(root, name, files[name]); err != nil {
			return fmt.Errorf("write %s: %w", filepath.Join(dir, filepath.FromSlash(name)), err)
		}
	}
	if err := writeInRoot(root, document, doc); err != nil {
		return fmt.Errorf("write %s: %w", filepath.Join(dir, document), err)
	}
	return nil
}

// writeInRoot replaces the file at the slash-separated name below root
// with data, creating its folders, through a temporary file in the same
// folder that is renamed over it.
func writeInRoot(root *os.Root, name string, data []byte) (err error) {
	dir, base := path.Split(name)
	if dir != "" {
		if err := root.MkdirAll(path.Clean(dir), 0o700); err != nil {
			return err
		}
	}
	var (
		f   *os.File
		tmp string
	)
	for range 10 {
		tmp = path.Join(dir, "."+base+"."+rand.Text()[:10]+".tmp")
		f, err = root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !os.IsExist(err) {
			return err
		}
	}
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = root.Remove(tmp)
		}
	}()
	if err = f.Chmod(0o600); err != nil {
		return err
	}
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return root.Rename(tmp, name)
}
