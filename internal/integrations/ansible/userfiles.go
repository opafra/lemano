// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
)

// UserFilesVar is the inventory variable that holds a host's
// spec.discovery.userFiles, in the shape of the target file: users,
// preset and paths. The name carries the project's prefix, as a variable
// of a collection does.
const UserFilesVar = "lemano_user_files"

// userFilesKeys are the keys of the variable's value.
var userFilesKeys = []string{"users", "preset", "paths"}

// userFiles reads the host's [UserFilesVar]: nil when it sets none. The
// reason, when not empty, says why the value cannot be used, without
// repeating any of it. The names and paths themselves are checked by the
// target loader when the target is made.
func (s source) userFiles() (uf *v1alpha1.UserFiles, reason string) {
	raw, ok := s.vars[UserFilesVar]
	if !ok || raw == nil {
		return nil, ""
	}
	m, ok := raw.(map[string]any)
	if !ok {
		if text, isText := raw.(string); isText && s.template(text) {
			return nil, UserFilesVar + " is a template, which the saved output does not evaluate: " + needAnsible
		}
		return nil, UserFilesVar + " is not a mapping of users, preset and paths"
	}
	for k := range m {
		known := false
		for _, want := range userFilesKeys {
			known = known || k == want
		}
		if !known {
			return nil, UserFilesVar + " has a key other than users, preset and paths"
		}
	}
	uf = &v1alpha1.UserFiles{Preset: true}
	var why string
	if uf.Users, why = s.textList(m["users"], UserFilesVar+".users"); why != "" {
		return nil, why
	}
	if len(uf.Users) == 0 {
		return nil, UserFilesVar + ".users must name at least one user"
	}
	if uf.Paths, why = s.textList(m["paths"], UserFilesVar+".paths"); why != "" {
		return nil, why
	}
	if v, set := m["preset"]; set && v != nil {
		b, isBool := v.(bool)
		if !isBool {
			return nil, UserFilesVar + ".preset must be true or false"
		}
		uf.Preset = b
	}
	return uf, ""
}

// template reports whether a printed value is a template that only
// Ansible renders, and was not.
func (s source) template(v string) bool {
	return !s.evaluated && (strings.Contains(v, "{{") || strings.Contains(v, "{%") || strings.Contains(v, "{#"))
}

// textList reads a list of texts; a missing value is an empty list.
func (s source) textList(v any, name string) ([]string, string) {
	if v == nil {
		return nil, ""
	}
	list, ok := v.([]any)
	if !ok {
		return nil, name + " must be a list of texts"
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		text, ok := item.(string)
		if !ok {
			return nil, name + " must be a list of texts"
		}
		if s.template(text) {
			return nil, name + " holds a template, which the saved output does not evaluate: " + needAnsible
		}
		out = append(out, text)
	}
	return out, ""
}

// UserFilesSettings returns the discovery.userFiles of a target file for
// user files, nil when there are none.
func UserFilesSettings(uf *v1alpha1.UserFiles) map[string]any {
	if uf == nil {
		return nil
	}
	m := map[string]any{"users": uf.Users}
	if !uf.Preset {
		m["preset"] = false
	}
	if len(uf.Paths) > 0 {
		m["paths"] = uf.Paths
	}
	return m
}
