// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"path"
	"strings"
)

// UserFilesPreset are the files of a user's own setup that a target's
// userFiles reads unless it turns the preset off, relative to the home:
// what people write by hand and re-create after a move. Each is a small
// text file. No cache, history or data is in it, and files that hold
// credentials are refused whatever the list says.
var UserFilesPreset = []string{
	// The login and interactive shells' settings: sh, bash and zsh.
	".profile", ".bashrc", ".bash_profile", ".bash_login", ".bash_logout", ".bash_aliases",
	".zshrc", ".zprofile", ".zshenv", ".zlogin", ".zlogout",
	// Line editing for readline programs.
	".inputrc",
	// Terminal multiplexers.
	".tmux.conf", ".screenrc",
	// Editors: vim and nano.
	".vimrc", ".nanorc",
	// git's user settings, in either place git reads them.
	".gitconfig", ".config/git/config", ".config/git/ignore",
	// The SSH client's settings and the public host keys it trusts.
	".ssh/config", ".ssh/known_hosts",
}

// ValidUserPath reports whether p may name files in a user's home: a
// relative path or pattern ("*", "?" and "[...]" within one element),
// with no empty, "." or ".." element and no control characters.
func ValidUserPath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.ContainsFunc(p, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return false
	}
	for _, e := range strings.Split(p, "/") {
		if e == "" || e == "." || e == ".." {
			return false
		}
		if _, err := path.Match(e, ""); err != nil {
			return false
		}
	}
	return true
}
