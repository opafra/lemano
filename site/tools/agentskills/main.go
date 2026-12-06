// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: Apache-2.0

// Command agentskills writes the website's agent skills discovery files
// from the skill folders of the repository:
//
//	.well-known/agent-skills/index.json   discovery format 0.2.0
//	.well-known/agent-skills/NAME.tar.gz  each skill's folder
//	.well-known/skills/index.json         discovery format 0.1.0
//
// The archives hold fixed owners, modes and times, so that unchanged
// skills give unchanged files and digests.
//
// Usage, from the site folder:
//
//	go run ./tools/agentskills SKILLS_DIR OUT_DIR
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const schema = "https://schemas.agentskills.io/discovery/0.2.0/schema.json"

var validName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

type indexV2 struct {
	Schema string    `json:"$schema"`
	Skills []entryV2 `json:"skills"`
}

type entryV2 struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description"`
	URL         string `json:"url"`
	Digest      string `json:"digest"`
}

type indexV1 struct {
	Skills []entryV1 `json:"skills"`
}

type entryV1 struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Files       []string `json:"files"`
}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: agentskills SKILLS_DIR OUT_DIR")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, "agentskills:", err)
		os.Exit(1)
	}
}

func run(skillsDir, out string) error {
	dirs, err := os.ReadDir(skillsDir)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(out); err != nil {
		return err
	}
	v2 := indexV2{Schema: schema, Skills: []entryV2{}}
	v1 := indexV1{Skills: []entryV1{}}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		dir := filepath.Join(skillsDir, d.Name())
		name, desc, err := frontMatter(filepath.Join(dir, "SKILL.md"))
		if err != nil {
			return err
		}
		if name != d.Name() || !validName.MatchString(name) || len(name) > 64 {
			return fmt.Errorf("%s: name %q must be the folder's name, in lowercase letters, digits and single hyphens", dir, name)
		}
		if desc == "" || len(desc) > 1024 {
			return fmt.Errorf("%s: description must hold 1 to 1024 characters", dir)
		}
		files, err := listFiles(dir)
		if err != nil {
			return err
		}
		archive, err := tarGz(dir, files)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(archive)
		if err := write(filepath.Join(out, "agent-skills", name+".tar.gz"), archive); err != nil {
			return err
		}
		v2.Skills = append(v2.Skills, entryV2{
			Name:        name,
			Type:        "archive",
			Description: desc,
			URL:         "/.well-known/agent-skills/" + name + ".tar.gz",
			Digest:      "sha256:" + hex.EncodeToString(sum[:]),
		})
		v1.Skills = append(v1.Skills, entryV1{Name: name, Description: desc, Files: files})
	}
	if err := writeJSON(filepath.Join(out, "agent-skills", "index.json"), v2); err != nil {
		return err
	}
	return writeJSON(filepath.Join(out, "skills", "index.json"), v1)
}

// frontMatter returns the name and description of a SKILL.md file, each
// written on one line of its front matter.
func frontMatter(path string) (name, desc string, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return "", "", fmt.Errorf("%s: no front matter", path)
	}
	head, _, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		return "", "", fmt.Errorf("%s: front matter not closed", path)
	}
	for _, line := range strings.Split(head, "\n") {
		if v, ok := strings.CutPrefix(line, "name:"); ok {
			name = unquote(v)
		} else if v, ok := strings.CutPrefix(line, "description:"); ok {
			desc = unquote(v)
		}
	}
	return name, desc, nil
}

func unquote(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		v = v[1 : len(v)-1]
	}
	return v
}

// listFiles returns the regular files under dir, as sorted slash paths.
// Anything else, a link included, is refused.
func listFiles(dir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s: not a regular file", p)
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, errors.New(dir + ": empty")
	}
	sort.Strings(files)
	return files, nil
}

// tarGz returns a gzip-compressed tar of files, with the skill's files at
// its root, owned by uid 0, mode 0644, dated 1970-01-01.
func tarGz(dir string, files []string) ([]byte, error) {
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	tw := tar.NewWriter(zw)
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f)))
		if err != nil {
			return nil, err
		}
		h := &tar.Header{
			Typeflag: tar.TypeReg,
			Name:     f,
			Mode:     0o644,
			Size:     int64(len(b)),
			ModTime:  time.Unix(0, 0),
			Format:   tar.FormatUSTAR,
		}
		if err := tw.WriteHeader(h); err != nil {
			return nil, err
		}
		if _, err := tw.Write(b); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeJSON(path string, v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return err
	}
	return write(path, buf.Bytes())
}

func write(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}
