// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package targets

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Load reads the targets in path, a file or a directory.
//
// A file is read whatever its name. A directory is walked recursively in
// lexical order, reading the files that end in .yaml or .yml; directories
// whose name starts with a dot (.git, for one) and symbolic links are not
// followed. In every file only the documents of the lemano.dev group are
// read (see [Parse]); a tree without any yields no targets and no error.
//
// A target name must be unique across everything loaded. When anything is
// wrong Load returns [Errors] naming every problem, and no targets: a
// partly loaded fleet is not a safe thing to act on.
func Load(ctx context.Context, path string) ([]Target, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("load targets: %w", err)
	}
	var (
		files []string
		errs  Errors
	)
	if info.IsDir() {
		files, errs = yamlFiles(ctx, path)
	} else {
		files = []string{path}
	}

	var targets []Target
	first := map[string]Target{}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("load targets: %w", err)
		}
		data, err := readFile(file)
		if err != nil {
			errs = append(errs, &Error{File: file, Message: err.Error()})
			continue
		}
		found, err := Parse(file, data)
		if err != nil {
			var pe Errors
			if !errors.As(err, &pe) {
				return nil, err
			}
			errs = append(errs, pe...)
			continue
		}
		for _, t := range found {
			if prev, dup := first[t.Name]; dup {
				errs = append(errs, duplicateError(prev, t))
				continue
			}
			first[t.Name] = t
			targets = append(targets, t)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("load targets: %w", err)
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return targets, nil
}

// Files lists the YAML files Load reads in the directory root, in the
// order it reads them, without reading them. Problems walking the tree
// are returned as [Errors] for the paths they hit, with the files found.
func Files(ctx context.Context, root string) ([]string, error) {
	files, errs := yamlFiles(ctx, root)
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("list target files: %w", err)
	}
	if len(errs) > 0 {
		return files, errs
	}
	return files, nil
}

// yamlFiles lists the YAML files under root, skipping what Load does not
// follow. Problems walking are returned as errors for the files they hit.
func yamlFiles(ctx context.Context, root string) ([]string, Errors) {
	var (
		files []string
		errs  Errors
	)
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil {
			errs = append(errs, &Error{File: path, Message: err.Error()})
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		switch {
		case d.IsDir():
			if path != root && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
		case d.Type().IsRegular() && isYAML(d.Name()):
			files = append(files, path)
		}
		return nil
	})
	return files, errs
}

func isYAML(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".yaml", ".yml":
		return true
	}
	return false
}

// readFile reads a file up to one byte past [MaxFileSize], so that Parse
// can refuse a file that is too large without Load reading all of it.
func readFile(path string) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // reading the operator's chosen target file is the point
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // read-only: a close error cannot lose data
	return io.ReadAll(io.LimitReader(f, MaxFileSize+1))
}
