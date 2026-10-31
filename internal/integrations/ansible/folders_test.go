// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
)

func sizedFile(p, ownership string, size int) v1alpha1.ObjectItem {
	return obj("File", p, map[string]any{"type": "file", "owner": "root", "group": "root", "mode": "0644",
		"ownership": ownership, "packageModified": false, "size": float64(size)})
}

func folderDir(p string) v1alpha1.ObjectItem {
	return obj("File", p, map[string]any{"type": "dir", "owner": "root", "group": "root", "mode": "0755"})
}

func folderHost() *v1alpha1.ObjectList {
	items := []v1alpha1.ObjectItem{folderDir("/etc/data"), folderDir("/etc/data/sub"), folderDir("/etc/nginx"), folderDir("/etc/nginx/conf.d")}
	for i := range 300 {
		items = append(items, sizedFile(fmt.Sprintf("/etc/data/sub/f%03d", i), "none", 10))
	}
	items = append(items,
		sizedFile("/etc/data/top.conf", "none", 100),
		// A folder holding a file a package owns is not one entry.
		sizedFile("/etc/nginx/nginx.conf", "package", 50),
		sizedFile("/etc/nginx/conf.d/a.conf", "none", 5),
		sizedFile("/etc/nginx/conf.d/b.conf", "none", 5),
		// A folder of one file is that file.
		folderDir("/etc/lonely"), sizedFile("/etc/lonely/x.conf", "none", 1),
		// A folder holding a file changed from its package's copy.
		folderDir("/etc/mixed"), sizedFile("/etc/mixed/a.conf", "none", 1),
		obj("File", "/etc/mixed/b.conf", map[string]any{"type": "file", "mode": "0644", "ownership": "package", "packageModified": true}),
		folderDir("/etc/many"), folderDir("/etc/nine"),
	)
	// Ten files are a folder entry; nine are listed one by one.
	for i := range minFolderFiles {
		items = append(items, sizedFile(fmt.Sprintf("/etc/many/f%d", i), "none", 2))
		if i < minFolderFiles-1 {
			items = append(items, sizedFile(fmt.Sprintf("/etc/nine/f%d", i), "none", 2))
		}
	}
	return &v1alpha1.ObjectList{Target: "web1", Items: items}
}

func TestForgottenFolders(t *testing.T) {
	hc := Compare("web1", folderHost(), nil, nil, "")
	want := []ForgottenFolder{{Path: "/etc/data", Files: 301, Size: 3100}, {Path: "/etc/many", Files: 10, Size: 20}}
	if diff := cmp.Diff(want, hc.Folders); diff != "" {
		t.Errorf("folders (-want +got):\n%s", diff)
	}
	if hc.Counts.Forgotten != 325 {
		t.Errorf("forgotten = %d, want every file counted", hc.Counts.Forgotten)
	}
	listed := map[string]string{}
	for _, o := range CollapseFolders([]HostCheck{hc})[0].Objects {
		listed[o.ID] = o.State
	}
	for _, id := range []string{"File//etc/lonely/x.conf", "File//etc/mixed/a.conf", "File//etc/mixed/b.conf",
		"File//etc/nginx/conf.d/a.conf", "File//etc/nine/f0", "File//etc/nine/f8"} {
		if listed[id] != StateForgotten {
			t.Errorf("%s not listed on its own", id)
		}
	}
	for _, id := range []string{"File//etc/data/top.conf", "File//etc/data/sub/f000", "File//etc/many/f0"} {
		if _, ok := listed[id]; ok {
			t.Errorf("%s listed although its folder stands for it", id)
		}
	}
	text := CheckText(nil, "", CollapseFolders([]HostCheck{hc}), nil, nil, nil, nil)
	for _, s := range []string{"  forgotten /etc/data/  301 files, 3.0 KiB, all owned by no package\n", "  forgotten /etc/many/  10 files, 20 B, all owned by no package\n"} {
		if !strings.Contains(text, s) {
			t.Errorf("text lacks %q:\n%s", s, text)
		}
	}
	if n := strings.Count(text, "\n"); n > 30 {
		t.Errorf("text has %d lines, want the folders as one line each:\n%s", n, text)
	}
}

// A file a task manages keeps its folder from standing for the others.
func TestForgottenFolderWithAManagedFile(t *testing.T) {
	objs := &v1alpha1.ObjectList{Target: "web1", Items: []v1alpha1.ObjectItem{folderDir("/etc/app")}}
	for i := range 20 {
		objs.Items = append(objs.Items, sizedFile(fmt.Sprintf("/etc/app/f%d.conf", i), "none", 1))
	}
	tasks := []TaskResult{{Name: "a", Action: "ansible.builtin.copy", Args: map[string]string{"dest": "/etc/app/f0.conf"}}}
	hc := Compare("web1", objs, tasks, nil, "")
	if len(hc.Folders) != 0 {
		t.Errorf("folders = %+v, want none", hc.Folders)
	}
}

// A file named like a file of secrets is listed on its own, never hidden
// behind its folder's entry.
func TestForgottenFolderListsSecretFiles(t *testing.T) {
	objs := &v1alpha1.ObjectList{Target: "web1", Items: []v1alpha1.ObjectItem{folderDir("/etc/app"), sizedFile("/etc/app/.env", "none", 7)}}
	for i := range minFolderFiles {
		objs.Items = append(objs.Items, sizedFile(fmt.Sprintf("/etc/app/f%d.conf", i), "none", 1))
	}
	hc := Compare("web1", objs, nil, nil, "")
	if diff := cmp.Diff([]ForgottenFolder{{Path: "/etc/app", Files: minFolderFiles, Size: minFolderFiles}}, hc.Folders); diff != "" {
		t.Errorf("folders (-want +got):\n%s", diff)
	}
	listed := false
	for _, o := range CollapseFolders([]HostCheck{hc})[0].Objects {
		listed = listed || o.ID == "File//etc/app/.env"
	}
	if !listed {
		t.Error("the .env file is hidden behind its folder")
	}
	// Left with too few other files, the folder is not an entry.
	objs.Items = objs.Items[:len(objs.Items)-1]
	if hc := Compare("web1", objs, nil, nil, ""); len(hc.Folders) != 0 {
		t.Errorf("folders = %+v, want none", hc.Folders)
	}
}

func TestSizeText(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 1536: "1.5 KiB", 5 << 20: "5.0 MiB"} {
		if got := sizeText(n); got != want {
			t.Errorf("sizeText(%d) = %q, want %q", n, got, want)
		}
	}
}
