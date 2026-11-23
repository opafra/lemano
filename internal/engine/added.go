// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/files"
)

// addedPaths are the paths, or patterns, of the files the target adds to
// the default places: its includePaths, and the users' files it names in
// each named user's home, as the pass found it.
func (p *pass) addedPaths(doc *discovery.Document) []string {
	out := slices.Clone(p.target.Discovery.IncludePaths)
	uf := p.target.Discovery.UserFiles
	rel := uf.RelativePaths()
	for _, o := range doc.Objects {
		if o.Kind != "User" || !slices.Contains(uf.Users, o.ID) {
			continue
		}
		home, _ := o.Status["home"].(string)
		if !strings.HasPrefix(home, "/") || home == "/" {
			continue
		}
		for _, r := range rel {
			out = append(out, path.Join(home, r))
		}
	}
	return out
}

// markAdded marks the files the target adds, and the folders on their
// way, outside the default places.
func (p *pass) markAdded(objs []discovery.Object) {
	for i := range objs {
		o := &objs[i]
		if o.Kind != discovery.ContentKind || defaultPlace(o.ID) {
			continue
		}
		if p.added(o.ID) || o.Status[files.TypeField] == "dir" && p.addsUnder(o.ID) {
			o.Status[files.AddedField] = true
		}
	}
}

// added reports whether the file at path is one the target adds.
func (p *pass) added(path string) bool {
	return len(p.addedList) > 0 && files.MatchPaths(p.addedList, path)
}

// limitAdded leaves out the regular files the target adds past its
// number of added files, in path order, and counts them with one error.
// A file under a default place is never counted, as an added path only
// names it again.
func (p *pass) limitAdded(objs []discovery.Object) []discovery.Object {
	limit := cmp.Or(p.target.Discovery.AddedFileCount, files.DefaultAddedFileCount)
	var added []string
	for _, o := range objs {
		if o.Kind == discovery.ContentKind && o.Status[files.TypeField] == "file" && p.added(o.ID) && !defaultPlace(o.ID) {
			added = append(added, o.ID)
		}
	}
	if len(added) <= limit {
		return objs
	}
	slices.Sort(added)
	drop := map[string]bool{}
	for _, path := range added[limit:] {
		drop[path] = true
	}
	p.addError(discovery.ContentKind, "added files",
		fmt.Sprintf("%s of %d added files: %d more not read, from %s", discovery.MessageOverLimit, limit, len(added)-limit, added[limit]))
	return slices.DeleteFunc(objs, func(o discovery.Object) bool {
		return o.Kind == discovery.ContentKind && drop[o.ID]
	})
}

// defaultPlaces are the folders the File kind reads whatever the target
// adds.
var defaultPlaces = []string{"/etc", "/usr/local/etc", "/usr/local/bin", "/usr/local/sbin", "/var/spool/cron"}

func defaultPlace(path string) bool { return files.MatchPaths(defaultPlaces, path) }

// usersNotRead names the ordinary users with a home under which the
// target adds no path: their own files are not read. Root, system
// accounts and the account the target logs in as are left out.
func (p *pass) usersNotRead(doc *discovery.Document) []string {
	var out []string
	for _, o := range doc.Objects {
		if o.Kind != "User" || o.Status["system"] != false || o.ID == p.ct.User {
			continue
		}
		home, _ := o.Status["home"].(string)
		if !strings.HasPrefix(home, "/") || home == "/" || defaultPlace(home) || p.addsUnder(home) {
			continue
		}
		out = append(out, o.ID)
	}
	slices.Sort(out)
	return out
}

// addsUnder reports whether a path the target adds names the folder
// home, a folder above it, or may name something in it.
func (p *pass) addsUnder(home string) bool {
	h := strings.Split(strings.Trim(home, "/"), "/")
	for _, a := range p.addedList {
		pat := strings.Split(strings.Trim(path.Clean(a), "/"), "/")
		n := min(len(pat), len(h))
		match := true
		for i := range n {
			if ok, _ := path.Match(pat[i], h[i]); !ok {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// noteMissingUsers reports each user userFiles names that the host does
// not have, once the User kind was read: nothing of theirs is read.
func (p *pass) noteMissingUsers(doc *discovery.Document) {
	users := p.target.Discovery.UserFiles.Users
	if len(users) == 0 || doc.Coverage == nil || !slices.Contains(doc.Coverage.KindsRead, "User") {
		return
	}
	have := map[string]bool{}
	for _, o := range doc.Objects {
		if o.Kind == "User" {
			have[o.ID] = true
		}
	}
	for _, u := range users {
		if !have[u] {
			p.addError(discovery.ContentKind, "userFiles/"+u, discovery.MessageNoSuchUser)
		}
	}
}
