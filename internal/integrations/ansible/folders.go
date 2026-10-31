// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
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
// entry: a folder of one file is shown as that file.
const minFolderFiles = 2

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
		if o.State == StateForgotten && o.Reason == reasonUnowned && strings.HasPrefix(o.ID, "File/") {
			unowned[strings.TrimPrefix(o.ID, "File/")] = true
		}
	}
	if len(unowned) < minFolderFiles {
		return
	}
	type tally struct {
		total, unowned int
		size           int64
	}
	byDir := map[string]*tally{}
	for i := range items {
		it := &items[i]
		if it.Kind != "File" || statusString(it, "type") == "dir" {
			continue
		}
		size, _ := statusNumber(it, "size")
		for d := path.Dir(it.ID); !topFolder(d); d = path.Dir(d) {
			t := byDir[d]
			if t == nil {
				t = &tally{}
				byDir[d] = t
			}
			t.total++
			if unowned[it.ID] {
				t.unowned++
				t.size += int64(size)
			}
		}
	}
	// Each unowned file goes to its highest folder that holds only
	// unowned files.
	folderOf := map[string]string{}
	for p := range unowned {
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
	seen := map[string]bool{}
	for i := range hc.Objects {
		o := &hc.Objects[i]
		d, ok := folderOf[strings.TrimPrefix(o.ID, "File/")]
		if !ok || o.State != StateForgotten {
			continue
		}
		o.Folder = d
		if !seen[d] {
			seen[d] = true
			t := byDir[d]
			hc.Folders = append(hc.Folders, ForgottenFolder{Path: d, Files: t.unowned, Size: t.size})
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
