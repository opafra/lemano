// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package client

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/connector"
)

func TestSSHConfigOption(t *testing.T) {
	env := map[string]string{}
	getenv := func(k string) string { return env[k] }
	resolve := func(opts Options) connector.Resolution {
		t.Helper()
		opts.StorePath, opts.KeyPath, opts.KnownHostsPath, opts.Getenv = "s", "k", "h", getenv
		l, err := newLocal(opts)
		if err != nil {
			t.Fatal(err)
		}
		_, res, err := l.resolver.Resolve(t.Context(), connector.Target{Name: "t", Host: "h", SSHConfig: true})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	env[EnvSSHConfig] = "none"
	if res := resolve(Options{}); res.SSHConfig != connector.SSHConfigOff || !strings.Contains(res.Reason, EnvSSHConfig) {
		t.Errorf("%s=none: %+v", EnvSSHConfig, res)
	}
	// The flag wins over the variable.
	env[EnvSSHConfig] = filepath.Join(t.TempDir(), "absent")
	if res := resolve(Options{SSHConfig: "none"}); res.SSHConfig != connector.SSHConfigOff {
		t.Errorf("--ssh-config none: %+v", res)
	}
}
