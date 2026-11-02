// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

func sourceFacts(codename, arch string) *v1alpha1.Facts {
	return &v1alpha1.Facts{Arch: arch, Family: "debian", OS: &v1alpha1.OS{ID: "fooos", VersionID: "7", VersionCodename: codename}}
}

func TestAdaptSource(t *testing.T) {
	rel := factRelease
	tests := map[string]struct {
		path, in, want string
		facts          *v1alpha1.Facts
		templated      bool
	}{
		"deb822 codename": {"/etc/apt/sources.list.d/x.sources",
			"Types: deb\nURIs: https://repo.example/apt\nSuites: zebra\nComponents: main\n",
			"Types: deb\nURIs: https://repo.example/apt\nSuites: " + rel + "\nComponents: main\n", sourceFacts("zebra", "x86_64"), true},
		"deb822 suites with suffix and several": {"/etc/apt/sources.list.d/x.sources",
			"Suites: zebra zebra-updates stable  other\n",
			"Suites: " + rel + " " + rel + "-updates stable  other\n", sourceFacts("zebra", "x86_64"), true},
		"deb822 stable alone is left": {"/etc/apt/sources.list.d/x.sources",
			"Suites: stable\n", "Suites: stable\n", sourceFacts("zebra", "x86_64"), false},
		"deb822 other codename is left": {"/etc/apt/sources.list.d/x.sources",
			"Suites: giraffe\n", "Suites: giraffe\n", sourceFacts("zebra", "x86_64"), false},
		"deb822 own architecture dropped": {"/etc/apt/sources.list.d/x.sources",
			"Types: deb\nArchitectures: amd64\nSuites: stable\n", "Types: deb\nSuites: stable\n", sourceFacts("zebra", "x86_64"), false},
		"deb822 architectures kept when others named": {"/etc/apt/sources.list.d/x.sources",
			"Architectures: amd64 riscv64\nSuites: stable\n", "Architectures: amd64 riscv64\nSuites: stable\n", sourceFacts("zebra", "x86_64"), false},
		"deb822 architecture of another machine kept": {"/etc/apt/sources.list.d/x.sources",
			"Architectures: arm64\nSuites: stable\n", "Architectures: arm64\nSuites: stable\n", sourceFacts("zebra", "x86_64"), false},
		"deb822 two stanzas": {"/etc/apt/sources.list.d/x.sources",
			"Suites: zebra\n\nSuites: zebra-security\n", "Suites: " + rel + "\n\nSuites: " + rel + "-security\n", sourceFacts("zebra", "aarch64"), true},
		"one line codename": {"/etc/apt/sources.list.d/x.list",
			"deb https://repo.example/apt zebra main\n", "deb https://repo.example/apt " + rel + " main\n", sourceFacts("zebra", "x86_64"), true},
		"one line updates with arch and signed-by": {"/etc/apt/sources.list",
			"deb [arch=amd64 signed-by=/k.gpg] https://r.example/ zebra-updates main universe\n",
			"deb [signed-by=/k.gpg] https://r.example/ " + rel + "-updates main universe\n", sourceFacts("zebra", "x86_64"), true},
		"one line arch only option": {"/etc/apt/sources.list.d/x.list",
			"deb [arch=arm64] https://r.example/ stable main\n", "deb https://r.example/ stable main\n", sourceFacts("zebra", "aarch64"), false},
		"one line several archs kept": {"/etc/apt/sources.list.d/x.list",
			"deb [arch=amd64,arm64] https://r.example/ stable main\n", "deb [arch=amd64,arm64] https://r.example/ stable main\n", sourceFacts("zebra", "x86_64"), false},
		"one line comment and src": {"/etc/apt/sources.list.d/x.list",
			"# deb https://r.example/ zebra main\ndeb-src https://r.example/ zebra main\n",
			"# deb https://r.example/ zebra main\ndeb-src https://r.example/ " + rel + " main\n", sourceFacts("zebra", "x86_64"), true},
		"no codename known": {"/etc/apt/sources.list.d/x.list",
			"deb https://r.example/ zebra main\n", "deb https://r.example/ zebra main\n", sourceFacts("", "x86_64"), false},
		"jinja in the file is not templated": {"/etc/apt/sources.list.d/x.list",
			"# {{ note }}\ndeb https://r.example/ zebra main\n", "# {{ note }}\ndeb https://r.example/ zebra main\n", sourceFacts("zebra", "x86_64"), false},
		"repo literal architecture and release": {"/etc/yum.repos.d/x.repo",
			"[x]\nbaseurl=https://r.example/el/7/x86_64/\ngpgkey=https://r.example/key\nname=x 7 x86_64\n",
			"[x]\nbaseurl=https://r.example/el/" + factMajor + "/" + factMachine + "/\ngpgkey=https://r.example/key\nname=x 7 x86_64\n", sourceFacts("", "x86_64"), true},
		"repo variables stay": {"/etc/yum.repos.d/x.repo",
			"baseurl=https://r.example/el/$releasever/$basearch/\n", "baseurl=https://r.example/el/$releasever/$basearch/\n", sourceFacts("", "x86_64"), false},
		"other file untouched": {"/etc/apt/apt.conf.d/proxy", "Acquire::http::Proxy \"zebra\";\n", "Acquire::http::Proxy \"zebra\";\n", sourceFacts("zebra", "x86_64"), false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, templated := adaptSource(tt.path, []byte(tt.in), tt.facts)
			if string(got) != tt.want || templated != tt.templated {
				t.Errorf("got %q (templated %v)\nwant %q (templated %v)", got, templated, tt.want, tt.templated)
			}
		})
	}
}

func TestDistroSource(t *testing.T) {
	file := func(p, ownership string) v1alpha1.ObjectItem {
		return freshFile(p, "0644", ownership)
	}
	deb822 := func(key string) []byte {
		return []byte("Types: deb\nURIs: https://m.example/\nSuites: zebra\nSigned-By: " + key + "\n")
	}
	line := []byte("deb https://m.example/ zebra main\n")
	tests := map[string]struct {
		items []v1alpha1.ObjectItem
		src   []byte
		want  bool
	}{
		"key without a record in the keyring folder is a package's": {nil, deb822("/usr/share/keyrings/dist.gpg"), true},
		"key a package owns":                  {[]v1alpha1.ObjectItem{file("/etc/apt/keyrings/d.gpg", "package")}, deb822("/etc/apt/keyrings/d.gpg"), true},
		"key no package owns":                 {[]v1alpha1.ObjectItem{file("/etc/apt/keyrings/t.asc", "none")}, deb822("/etc/apt/keyrings/t.asc"), false},
		"key in a place Lemano does not read": {nil, deb822("/opt/keys/t.gpg"), false},
		"one owned key and one not":           {[]v1alpha1.ObjectItem{file("/etc/apt/keyrings/t.asc", "none")}, deb822("/usr/share/keyrings/dist.gpg /etc/apt/keyrings/t.asc"), false},
		"no key and only owned global keys":   {[]v1alpha1.ObjectItem{file("/etc/apt/trusted.gpg.d/d.gpg", "package")}, line, true},
		"no key and an unowned global key":    {[]v1alpha1.ObjectItem{file("/etc/apt/trusted.gpg.d/t.gpg", "none")}, line, false},
		"no key and an unowned old keyring":   {[]v1alpha1.ObjectItem{file("/etc/apt/trusted.gpg", "none")}, line, false},
		"no key and trusted switched on":      {[]v1alpha1.ObjectItem{file("/etc/apt/trusted.gpg.d/d.gpg", "package")}, []byte("Types: deb\nTrusted: yes\nSuites: zebra\n"), false},
		"only comments":                       {nil, []byte("# deb https://m.example/ zebra main\n"), false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			h := &hostExport{byID: map[string]*v1alpha1.ObjectItem{}}
			for i := range tt.items {
				h.byID["File/"+tt.items[i].ID] = &tt.items[i]
			}
			p := "/etc/apt/sources.list.d/x.sources"
			if !strings.HasPrefix(string(tt.src), "Types") {
				p = "/etc/apt/sources.list"
			}
			if got := h.distroSource(p, tt.src); got != tt.want {
				t.Errorf("distroSource = %v, want %v", got, tt.want)
			}
		})
	}
}

// A third-party source is written as a template that names the new
// machine's release; a distribution's source is listed, not copied.
func TestExportAdaptsSources(t *testing.T) {
	facts := sourceFacts("zebra", "x86_64")
	facts.OS.PrettyName = "Foo OS 7"
	items := []v1alpha1.ObjectItem{
		freshFile("/etc/apt/sources.list.d/third.sources", "0644", "none"),
		freshFile("/etc/apt/keyrings/third.asc", "0644", "none"),
		freshFile("/etc/apt/sources.list.d/dist.sources", "0644", "none"),
	}
	p := freshExport(t, facts, map[string]string{
		"/etc/apt/sources.list.d/third.sources": "Types: deb\nURIs: https://t.example/apt\nSuites: zebra\nArchitectures: amd64\nSigned-By: /etc/apt/keyrings/third.asc\n",
		"/etc/apt/keyrings/third.asc":           "key\n",
		"/etc/apt/sources.list.d/dist.sources":  "Types: deb\nURIs: https://m.example/\nSuites: zebra\nSigned-By: /usr/share/keyrings/dist.gpg\n",
	}, items...)
	tpl := string(p.Files["roles/package_sources/templates/etc/apt/sources.list.d/third.sources.j2"])
	if !strings.Contains(tpl, "Suites: "+factRelease+"\n") || strings.Contains(tpl, "Architectures") {
		t.Errorf("template = %q", tpl)
	}
	tasks := string(p.Files["roles/package_sources/tasks/main.yml"])
	if !strings.Contains(tasks, "ansible.builtin.template:") || !strings.Contains(tasks, "src: etc/apt/sources.list.d/third.sources.j2") {
		t.Errorf("no template task:\n%s", tasks)
	}
	if strings.Contains(tasks, "dist.sources") {
		t.Errorf("the distribution's source is written:\n%s", tasks)
	}
	var listed bool
	for _, n := range p.Summary.NotExported {
		listed = listed || n.ID == "File//etc/apt/sources.list.d/dist.sources" && n.Why == NotExportedDistroSource
	}
	if !listed {
		t.Errorf("the distribution's source is not listed: %+v", p.Summary.NotExported)
	}
	site := string(p.Files["site.yml"])
	if !strings.Contains(site, "pre_tasks:") || !strings.Contains(site, "failed_when: false") {
		t.Errorf("no task showing the source:\n%s", site)
	}
	readme := string(p.Files["README.md"])
	if !strings.Contains(readme, "architecture `x86_64`") || strings.Contains(readme, "before you apply the project") {
		t.Errorf("README:\n%s", readme)
	}
}

// A customised source of the distribution is not forgotten in a check, and
// is counted with its reason: check and export decide through one function.
func TestCheckCountsDistroSource(t *testing.T) {
	f := freshFile("/etc/apt/sources.list.d/dist.sources", "0644", "none")
	third := freshFile("/etc/apt/sources.list.d/third.sources", "0644", "none")
	objs := &v1alpha1.ObjectList{Target: "web1", Items: []v1alpha1.ObjectItem{f, third, freshFile("/etc/apt/keyrings/t.asc", "0644", "none")}}
	contents := map[string]v1alpha1.FileContent{
		"/etc/apt/sources.list.d/dist.sources":  {Data: []byte("Types: deb\nSuites: zebra\nSigned-By: /usr/share/keyrings/dist.gpg\n")},
		"/etc/apt/sources.list.d/third.sources": {Data: []byte("Types: deb\nSuites: zebra\nSigned-By: /etc/apt/keyrings/t.asc\n")},
	}
	ex := Explain{DistroSources: DistroSources(objs, contents)}
	hc := CompareExplained("web1", objs, nil, nil, "", ex)
	states := map[string]string{}
	for _, o := range hc.Objects {
		states[o.ID] = o.State
	}
	if states["File//etc/apt/sources.list.d/dist.sources"] != "" {
		t.Errorf("the distribution's source is listed: %+v", hc.Objects)
	}
	if states["File//etc/apt/sources.list.d/third.sources"] != StateForgotten {
		t.Errorf("the third-party source is not forgotten: %+v", hc.Objects)
	}
	counted := false
	for _, n := range hc.NotListed {
		counted = counted || n.Kind == "File" && n.Reason == reasonDistroSource && n.Count == 1
	}
	if !counted {
		t.Errorf("not counted under its reason: %+v", hc.NotListed)
	}
}
