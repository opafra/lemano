// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"regexp"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
)

// What a package source names that belongs to one release or one CPU is
// not copied as it is: on a machine of another release or architecture the
// package manager would look for packages that the repository does not
// have, or mix two releases at the next upgrade. The values come from the
// facts of the machine the project was read from, and the new machine's own
// facts are what the generated file names.

const (
	// factRelease and factArch are what the generated sources name: the
	// new machine's release (its codename, as the package manager's
	// suites are written) and its CPU architecture as `uname -m` prints it.
	factRelease = "{{ ansible_facts.distribution_release }}"
	factMachine = "{{ ansible_facts.architecture }}"
	factMajor   = "{{ ansible_facts.distribution_major_version }}"
	factVersion = "{{ ansible_facts.distribution_version }}"
)

// NotExportedDistroSource is the reason a source of the distribution is
// not copied.
const NotExportedDistroSource = "a source of the distribution itself (its key belongs to a package): the new machine keeps the sources its image came with; if this one was customised by hand, redo that on the new machine"

// dpkgArch gives the names the package manager uses for a CPU
// architecture, from the name `uname -m` prints and the name of the same
// architecture in the package manager. An unknown architecture is its own
// name.
var dpkgArch = map[string]string{
	"x86_64": "amd64", "aarch64": "arm64", "armv7l": "armhf", "armv6l": "armel",
	"i686": "i386", "i586": "i386", "ppc64le": "ppc64el", "s390x": "s390x", "riscv64": "riscv64",
}

// ownArchs returns the names that mean the source machine's architecture.
func ownArchs(f *v1alpha1.Facts) []string {
	if f == nil || f.Arch == "" {
		return nil
	}
	a := []string{f.Arch}
	if d, ok := dpkgArch[f.Arch]; ok {
		a = append(a, d)
	}
	return a
}

// isAptSource reports whether a file is one of apt's source lists.
func isAptSource(p string) bool {
	if p == "/etc/apt/sources.list" {
		return true
	}
	rest, ok := strings.CutPrefix(p, "/etc/apt/sources.list.d/")
	return ok && !strings.Contains(rest, "/") && (strings.HasSuffix(rest, ".list") || strings.HasSuffix(rest, ".sources"))
}

// isRepoFile reports whether a file is one of dnf's repository files.
func isRepoFile(p string) bool {
	rest, ok := strings.CutPrefix(p, "/etc/yum.repos.d/")
	return ok && !strings.Contains(rest, "/") && strings.HasSuffix(rest, ".repo")
}

// hasActiveSource reports whether an apt source file holds a source at all,
// not only comments.
func hasActiveSource(src []byte) bool {
	for _, line := range strings.Split(string(src), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "deb ") || strings.HasPrefix(t, "deb-src ") || strings.HasPrefix(t, "deb\t") ||
			strings.HasPrefix(strings.ToLower(t), "types:") || strings.HasPrefix(strings.ToLower(t), "suites:") {
			return true
		}
	}
	return false
}

// distroSource reports whether an apt source file is the distribution's own.
// What is read from the host is who owns the keys that verify it:
//   - A source naming keys (Signed-By) is the distribution's when a package
//     owns every one. A key under /usr/share/keyrings without a record is a
//     package's, since the File kind records only the keys no package owns
//     there.
//   - A source naming no key is verified by the keys apt trusts for every
//     source (/etc/apt/trusted.gpg and /etc/apt/trusted.gpg.d/). It is the
//     distribution's when no key there is unowned: whatever verifies it can
//     then only be a package's key. When an unowned key is there, a source
//     cannot be told from a third party's, and is treated as one. A source
//     that turns the check off (`trusted=yes`) is never the distribution's.
func (h *hostExport) distroSource(p string, src []byte) bool {
	return isDistroSource(h.byID, p, src)
}

// isDistroSource is distroSource on the objects of a host by identity: export,
// check and codify decide through it, so that they give the same answer.
func isDistroSource(byID map[string]*v1alpha1.ObjectItem, p string, src []byte) bool {
	if !isAptSource(p) || !hasActiveSource(src) {
		return false
	}
	keys := sourceKeys(src)
	if len(keys) > 0 {
		for _, k := range keys {
			it := byID["File/"+k]
			switch {
			case it != nil && statusString(it, "ownership") == "package":
			case it == nil && inKeyringFolder(k):
			default:
				return false
			}
		}
		return true
	}
	// A source that switches the check off is verified by no key at all.
	if low := strings.ToLower(string(src)); strings.Contains(low, "trusted=yes") || strings.Contains(low, "trusted: yes") {
		return false
	}
	for id, it := range byID {
		if it.Kind != "File" {
			continue
		}
		g := strings.TrimPrefix(id, "File/")
		if (g == "/etc/apt/trusted.gpg" || strings.HasPrefix(g, "/etc/apt/trusted.gpg.d/")) &&
			statusString(it, "type") == "file" && statusString(it, "ownership") != "package" {
			return false
		}
	}
	return true
}

// SourcePaths returns the package source files of a host that a decision
// on the distribution's own sources needs the content of.
func SourcePaths(objs *v1alpha1.ObjectList) []string {
	var out []string
	for _, it := range objs.Items {
		if it.Kind == "File" && isAptSource(it.ID) && statusString(&it, "type") == "file" {
			out = append(out, it.ID)
		}
	}
	return out
}

// DistroSources returns, among the source files given with their content,
// those that are the distribution's own.
func DistroSources(objs *v1alpha1.ObjectList, contents map[string]v1alpha1.FileContent) map[string]bool {
	byID := map[string]*v1alpha1.ObjectItem{}
	for i := range objs.Items {
		byID[objs.Items[i].Kind+"/"+objs.Items[i].ID] = &objs.Items[i]
	}
	out := map[string]bool{}
	for p, c := range contents {
		if c.Data != nil && isDistroSource(byID, p, c.Data) {
			out[p] = true
		}
	}
	return out
}

// adaptSource returns the content of a package source written for the
// machine the project is applied to. A suite that is the source machine's
// codename, or that codename with a suffix (`-updates`), is written as the
// new machine's release; an architecture list that names only the source
// machine's own is dropped. Other suites and all else stay byte for byte.
// The second result says the content is a Jinja template.
func adaptSource(p string, src []byte, f *v1alpha1.Facts) ([]byte, bool) {
	if f == nil {
		return src, false
	}
	codename := ""
	if f.OS != nil {
		codename = f.OS.VersionCodename
	}
	archs := ownArchs(f)
	switch {
	case isAptSource(p) && strings.HasSuffix(p, ".sources"):
		return adaptDeb822(src, codename, archs)
	case isAptSource(p):
		return adaptOneLine(src, codename, archs)
	case isRepoFile(p):
		return adaptRepo(src, f)
	}
	return src, false
}

// holdsJinja reports whether src holds what a template reads as its
// own syntax: a file holding one cannot be written as a template
// without changing its meaning.
func holdsJinja(src []byte) bool {
	s := string(src)
	return strings.Contains(s, "{{") || strings.Contains(s, "{%") || strings.Contains(s, "{#")
}

// suiteFor returns the suite as it is written for the new machine, and
// whether it changed.
func suiteFor(s, codename string) (string, bool) {
	if codename == "" {
		return s, false
	}
	if s == codename {
		return factRelease, true
	}
	if rest, ok := strings.CutPrefix(s, codename+"-"); ok && rest != "" {
		return factRelease + "-" + rest, true
	}
	return s, false
}

func onlyOwn(list []string, archs []string) bool {
	if len(list) == 0 || len(archs) == 0 {
		return false
	}
	for _, a := range list {
		found := false
		for _, o := range archs {
			found = found || a == o
		}
		if !found {
			return false
		}
	}
	return true
}

func adaptDeb822(src []byte, codename string, archs []string) ([]byte, bool) {
	lines := strings.Split(string(src), "\n")
	var out []string
	templated := false
	safe := !holdsJinja(src)
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		key, val, ok := strings.Cut(line, ":")
		lk := strings.ToLower(strings.TrimSpace(key))
		if !ok || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "#") {
			out = append(out, line)
			continue
		}
		switch lk {
		case "suites":
			// Only the words change: the spacing around them is kept.
			nv := wordSplit.ReplaceAllStringFunc(val, func(w string) string {
				if n, c := suiteFor(w, codename); c && safe {
					templated = true
					return n
				}
				return w
			})
			line = key + ":" + nv
			out = append(out, line)
		case "architectures":
			// The field and the lines that continue it.
			words := strings.Fields(val)
			j := i + 1
			for ; j < len(lines) && (strings.HasPrefix(lines[j], " ") || strings.HasPrefix(lines[j], "\t")) && strings.TrimSpace(lines[j]) != ""; j++ {
				words = append(words, strings.Fields(lines[j])...)
			}
			if onlyOwn(words, archs) {
				i = j - 1
				continue
			}
			out = append(out, line)
		default:
			out = append(out, line)
		}
	}
	if !templated {
		return []byte(strings.Join(out, "\n")), false
	}
	return []byte(strings.Join(out, "\n")), true
}

var wordSplit = regexp.MustCompile(`\S+`)

var aptOneLine = regexp.MustCompile(`^(\s*deb(?:-src)?[ \t]+)(\[[^\]]*\][ \t]+)?(\S+[ \t]+)(\S+)(.*)$`)
var archOption = regexp.MustCompile(`(^|[ \t\[])arch=([^ \t\]]+)`)

func adaptOneLine(src []byte, codename string, archs []string) ([]byte, bool) {
	lines := strings.Split(string(src), "\n")
	templated := false
	safe := !holdsJinja(src)
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		m := aptOneLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		opts := m[2]
		if opts != "" {
			if a := archOption.FindStringSubmatch(opts); a != nil && onlyOwn(strings.Split(a[2], ","), archs) {
				opts = archOption.ReplaceAllString(opts, "$1")
				inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(opts), "["), "]"))
				if inner == "" {
					opts = ""
				} else {
					opts = "[" + strings.Join(strings.Fields(inner), " ") + "] "
				}
			}
		}
		suite := m[4]
		if n, c := suiteFor(suite, codename); c && safe {
			suite, templated = n, true
		}
		lines[i] = m[1] + opts + m[3] + suite + m[5]
	}
	return []byte(strings.Join(lines, "\n")), templated
}

var repoURLKey = regexp.MustCompile(`^(\s*(?:baseurl|mirrorlist|metalink|gpgkey)\s*=)(.*)$`)

// adaptRepo writes a literal architecture or release in the addresses of
// a dnf repository file as the new machine's own. A variable of dnf
// (`$basearch`, `$releasever`) is already the machine's and stays.
func adaptRepo(src []byte, f *v1alpha1.Facts) ([]byte, bool) {
	if holdsJinja(src) {
		return src, false
	}
	major, version := "", ""
	if f.OS != nil && f.OS.VersionID != "" {
		version = f.OS.VersionID
		major, _, _ = strings.Cut(version, ".")
	}
	lines := strings.Split(string(src), "\n")
	templated := false
	for i, line := range lines {
		m := repoURLKey.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		parts := strings.Split(m[2], "/")
		for j, c := range parts {
			switch {
			case f.Arch != "" && c == f.Arch && j > 0:
				parts[j], templated = factMachine, true
			case version != "" && c == version && strings.Contains(c, ".") && j > 0:
				parts[j], templated = factVersion, true
			case major != "" && c == major && j > 0:
				parts[j], templated = factMajor, true
			}
		}
		lines[i] = m[1] + strings.Join(parts, "/")
	}
	if !templated {
		return src, false
	}
	return []byte(strings.Join(lines, "\n")), true
}
