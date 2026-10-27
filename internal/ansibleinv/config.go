// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansibleinv

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// configTimeout is how long `ansible --version` may take.
const configTimeout = 30 * time.Second

// configLine is the line of `ansible --version` that names the
// configuration file: "  config file = /path/to/ansible.cfg", or "None".
var configLine = regexp.MustCompile(`(?m)^[ \t]*config file = (.*)$`)

// ConfigFile returns the absolute path of the Ansible configuration file in
// effect for the caller, as Ansible reports it (ANSIBLE_CONFIG, ansible.cfg
// in the current folder, ~/.ansible.cfg or /etc/ansible/ansible.cfg), or ""
// when none is. It runs `ansible --version` in the caller's environment and
// folder, which is what decides, with no log file (which an ansible.cfg
// could otherwise create).
func ConfigFile(ctx context.Context) (string, error) {
	out, status, err := executeCapturing(ctx, AdHoc, []string{"--version"}, ansibleEnv(), "", configTimeout, 1<<20, nil)
	if err != nil {
		return "", err
	}
	if status != 0 {
		return "", fmt.Errorf("%s --version exited with status %d", AdHoc, status)
	}
	m := configLine.FindSubmatch(out)
	if m == nil {
		return "", fmt.Errorf("%s --version does not name its configuration file", AdHoc)
	}
	path := strings.TrimSpace(string(m[1]))
	if path == "" || path == "None" || !filepath.IsAbs(path) {
		return "", nil
	}
	return filepath.Clean(path), nil
}
