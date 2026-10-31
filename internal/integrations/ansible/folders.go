// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/files"
)

// ForgottenFolder is a folder in which every file is forgotten for being
// owned by no package: the check shows it as one entry, with its count
// and size, rather than each file, as a version-control status shows an
// untracked folder.
type ForgottenFolder struct {
	Path  string `json:"path"`
	Files int    `json:"files"`
	// Size is the total size of its regular files, in bytes.
	Size int64 `json:"size"`
}

// reasonUnowned is the reason a file owned by no package is forgotten.
const reasonUnowned = "owned by no package"

// minFolderFiles is the fewest files a folder needs to be shown as one
// entry: a smaller folder is short enough to read file by file.
const minFolderFiles = 10

// groupFolders finds the folders of hc in which every object is a file
// forgotten for being owned by no package, sets each such file's Folder
// to the highest of them, and lists them. A folder that holds anything
// else (a file a package owns or the system writes, a file changed from
// its package's copy, a managed file) is not one: its unowned files are
// listed one by one. The folder must be below a top-level folder such as
// /etc, which always holds other things.
func groupFolders(hc *HostCheck, items []v1alpha1.ObjectItem) {
	unowned := map[string]bool{}
	for _, o := range hc.Objects {
		if o.State == StateForgotten && strings.HasPrefix(o.Reason, reasonUnowned) && strings.HasPrefix(o.ID, "File/") {
			unowned[strings.TrimPrefix(o.ID, "File/")] = true
		}
	}
	if len(unowned) < minFolderFiles {
		return
	}
	type tally struct{ total, unowned int }
	byDir := map[string]*tally{}
	sizeOf := map[string]int64{}
	for i := range items {
		it := &items[i]
		if it.Kind != "File" || statusString(it, "type") == "dir" {
			continue
		}
		size, _ := statusNumber(it, "size")
		sizeOf[it.ID] = int64(size)
		for d := path.Dir(it.ID); !topFolder(d); d = path.Dir(d) {
			t := byDir[d]
			if t == nil {
				t = &tally{}
				byDir[d] = t
			}
			t.total++
			if unowned[it.ID] {
				t.unowned++
			}
		}
	}
	// Each unowned file goes to its highest folder that holds only
	// unowned files.
	// A file named like a file of secrets stays listed on its own: a
	// folder entry must not hide it.
	folderOf := map[string]string{}
	for p := range unowned {
		if files.SecretName(p) != "" {
			continue
		}
		best := ""
		for d := path.Dir(p); !topFolder(d); d = path.Dir(d) {
			t := byDir[d]
			if t == nil || t.total != t.unowned {
				break
			}
			best = d
		}
		if best != "" && byDir[best].unowned >= minFolderFiles {
			folderOf[p] = best
		}
	}
	byFolder := map[string]*ForgottenFolder{}
	for i := range hc.Objects {
		o := &hc.Objects[i]
		p := strings.TrimPrefix(o.ID, "File/")
		d, ok := folderOf[p]
		if !ok || o.State != StateForgotten {
			continue
		}
		o.Folder = d
		f := byFolder[d]
		if f == nil {
			f = &ForgottenFolder{Path: d}
			byFolder[d] = f
		}
		f.Files++
		f.Size += sizeOf[p]
	}
	for i := range hc.Objects {
		// A folder left with too few files is listed file by file.
		if o := &hc.Objects[i]; o.Folder != "" && byFolder[o.Folder].Files < minFolderFiles {
			o.Folder = ""
		}
	}
	for _, f := range byFolder {
		if f.Files >= minFolderFiles {
			hc.Folders = append(hc.Folders, *f)
		}
	}
	sort.Slice(hc.Folders, func(i, j int) bool { return hc.Folders[i].Path < hc.Folders[j].Path })
}

// topFolder reports whether d is the root or a folder directly below it,
// which a folder entry never stands for.
func topFolder(d string) bool {
	return d == "/" || d == "." || path.Dir(d) == "/"
}

// plural is "1 file" or "n files".
func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// sizeText is a size in bytes for people, in powers of 1024.
func sizeText(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// CollapseFolders returns the hosts with the files of their forgotten
// folders left out of the objects: each folder stands for its files.
func CollapseFolders(hosts []HostCheck) []HostCheck {
	out := make([]HostCheck, len(hosts))
	for i, h := range hosts {
		if len(h.Folders) > 0 {
			objs := make([]CheckedObject, 0, len(h.Objects))
			for _, o := range h.Objects {
				if o.Folder == "" {
					objs = append(objs, o)
				}
			}
			h.Objects = objs
		}
		out[i] = h
	}
	return out
}
