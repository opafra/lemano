// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// VaultIdentityListVar is the variable Ansible reads the vault identities
// from, each as LABEL@SOURCE, separated by commas, in the order they are
// tried. A vault password file given on a command line is the identity
// "default@FILE".
const VaultIdentityListVar = "ANSIBLE_VAULT_IDENTITY_LIST"

// VaultConfig is the vault setting Ansible would use when run from a
// folder, before any command-line option: what ansible.cfg and the
// environment say.
type VaultConfig struct {
	// IdentityList is vault_identity_list, in order.
	IdentityList []string
	// Identity is the label a bare password file gets (vault_identity).
	Identity string
}

// ConfiguredVault reads the vault settings Ansible uses when run from dir
// (ansible.cfg and the environment) from ansible-config dump. It returns
// Ansible's own defaults, no list and the identity "default", when the
// dump cannot be read.
func ConfiguredVault(ctx context.Context, dir string) VaultConfig {
	// The log file the configuration names is not opened for this.
	out, status, err := executeCapturing(ctx, "ansible-config", []string{"dump", "--format", "json"},
		[]string{"ANSIBLE_LOG_PATH=" + os.DevNull}, dir,
		scanTimeout, MaxInventorySize, nil)
	if err != nil || status != 0 {
		return VaultConfig{Identity: "default"}
	}
	return vaultFromDump(out)
}

// vaultFromDump reads DEFAULT_VAULT_IDENTITY_LIST and DEFAULT_VAULT_IDENTITY
// from the JSON of ansible-config dump.
func vaultFromDump(b []byte) VaultConfig {
	cfg := VaultConfig{Identity: "default"}
	var settings []struct {
		Name  string `json:"name"`
		Value any    `json:"value"`
	}
	if json.Unmarshal(b, &settings) != nil {
		return cfg
	}
	for _, s := range settings {
		switch s.Name {
		case "DEFAULT_VAULT_IDENTITY_LIST":
			switch v := s.Value.(type) {
			case []any:
				for _, x := range v {
					if str, ok := x.(string); ok && str != "" {
						cfg.IdentityList = append(cfg.IdentityList, str)
					}
				}
			case string:
				for _, x := range strings.Split(v, ",") {
					if x = strings.TrimSpace(x); x != "" {
						cfg.IdentityList = append(cfg.IdentityList, x)
					}
				}
			}
		case "DEFAULT_VAULT_IDENTITY":
			if v, ok := s.Value.(string); ok && v != "" {
				cfg.Identity = v
			}
		}
	}
	return cfg
}

// VaultIdentityList builds the value of [VaultIdentityListVar]
// for a command line that gives vault options: the identities
// already configured come first, as Ansible puts them, then each
// id and then each password file as "IDENTITY@FILE". A file path,
// configured or given, is made absolute, since the Ansible commands
// started further down run from other folders; a source that is not
// a path (prompt) is kept. A value with a comma is refused: a comma
// separates the identities. The list is only what Ansible would build
// from the same options, so a password file named in ansible.cfg or
// ANSIBLE_VAULT_PASSWORD_FILE still applies, added by Ansible itself.
func VaultIdentityList(cfg VaultConfig, ids, files []string) (string, error) {
	var list []string
	// A relative path in vault_identity_list is read from the folder
	// Ansible runs in, not from the folder of ansible.cfg as its other
	// paths are: it is made absolute here, from the folder this command
	// runs in, as the user's own runs from it read it.
	for _, id := range cfg.IdentityList {
		abs, err := absoluteID(id)
		if err != nil {
			return "", err
		}
		if strings.Contains(abs, ",") {
			return "", fmt.Errorf("vault_identity_list entry %q has a comma once made absolute, which separates vault identities in ANSIBLE_VAULT_IDENTITY_LIST: give its full path in ansible.cfg", id)
		}
		list = append(list, abs)
	}
	for _, id := range ids {
		abs, err := absoluteID(id)
		if err != nil {
			return "", err
		}
		if strings.Contains(abs, ",") {
			return "", fmt.Errorf("--vault-id %q has a comma, which separates vault identities in ANSIBLE_VAULT_IDENTITY_LIST: rename the file or the identity", id)
		}
		list = append(list, abs)
	}
	for _, f := range files {
		abs, err := absoluteSource(f)
		if err != nil {
			return "", err
		}
		if strings.Contains(abs, ",") {
			return "", fmt.Errorf("--vault-password-file %q has a comma, which separates vault identities in ANSIBLE_VAULT_IDENTITY_LIST: rename the file", f)
		}
		list = append(list, cfg.Identity+"@"+abs)
	}
	return strings.Join(list, ","), nil
}

// absoluteID makes the source of a vault identity, LABEL@SOURCE or a bare
// SOURCE, absolute; the label is kept.
func absoluteID(id string) (string, error) {
	label, source, ok := strings.Cut(id, "@")
	if !ok {
		label, source = "", id
	}
	abs, err := absoluteSource(source)
	if err != nil {
		return "", err
	}
	if ok {
		abs = label + "@" + abs
	}
	return abs, nil
}

// absoluteSource makes a vault password source absolute: a path is
// resolved against the current folder (a leading ~/ is the home folder),
// and the sources that are no path are kept.
func absoluteSource(source string) (string, error) {
	if source == "prompt" || source == "prompt_ask_vault_pass" || source == "" {
		return source, nil
	}
	if rest, ok := strings.CutPrefix(source, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("vault password file %s: %w", source, err)
		}
		source = filepath.Join(home, rest)
	}
	abs, err := filepath.Abs(source)
	if err != nil {
		return "", fmt.Errorf("vault password file %s: %w", source, err)
	}
	return abs, nil
}
