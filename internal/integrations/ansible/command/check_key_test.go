// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"bytes"
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/client"
	"github.com/opafra/lemano/internal/integrations/ansible"
)

// The key of a run's keyed hashes is in a file only the user can read,
// inside the private folder of the run, named by the environment and
// never given in it; the folder is removed after the run.
func TestCheckContentKeyFile(t *testing.T) {
	var dir, keyFile, keyText string
	var mode os.FileMode
	var envs []string
	var out bytes.Buffer
	a := &app{opts: Options{
		Stdout: &out, Stderr: &bytes.Buffer{},
		NewClient: func() (client.Interface, error) { return &checkFake{}, nil },
		Scan: func(context.Context, ansible.ScanRequest, string) (*ansible.ScanResult, error) {
			return &ansible.ScanResult{}, nil
		},
		ConfiguredCallbacks: func(context.Context, string) []string { return nil },
		RunPlaybook: func(_ context.Context, _, env []string) (int, error) {
			envs = env
			var results string
			for _, e := range env {
				if v, ok := strings.CutPrefix(e, EnvContentKey+"="); ok {
					keyFile = v
				}
				if v, ok := strings.CutPrefix(e, EnvCheckResults+"="); ok {
					results = v
				}
			}
			dir = filepath.Dir(results)
			st, err := os.Stat(keyFile)
			if err != nil {
				return 0, err
			}
			mode = st.Mode().Perm()
			b, err := os.ReadFile(keyFile) //nolint:gosec // the test's own key file
			if err != nil {
				return 0, err
			}
			keyText = strings.TrimSpace(string(b))
			return 0, os.WriteFile(results, []byte(`{"hosts":[]}`), 0o600)
		},
	}}
	if err := a.runCheck(checkCmd(), []string{"site.yml", "--no-refresh"}); err != nil {
		t.Fatal(err)
	}
	if keyFile == "" || filepath.Dir(keyFile) != dir || !strings.HasPrefix(filepath.Base(dir), "lemano-ansible-check-") {
		t.Fatalf("key file %q is not in the run's private folder %q", keyFile, dir)
	}
	if mode != 0o600 {
		t.Errorf("key file mode %v, want 0600", mode)
	}
	if b, err := hex.DecodeString(keyText); err != nil || len(b) != 32 {
		t.Errorf("key file holds %q, want 32 bytes in hex", keyText)
	}
	for _, e := range envs {
		if strings.Contains(e, keyText) {
			t.Errorf("the environment carries the key: %q", e)
		}
	}
	if strings.Contains(out.String(), keyText) {
		t.Errorf("the output carries the key:\n%s", out.String())
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the private folder %s was not removed: %v", dir, err)
	}
}

// Each run has its own key.
func TestNewContentKeyIsRandom(t *testing.T) {
	a, _, err := newContentKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := newContentKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 32 || bytes.Equal(a, b) {
		t.Errorf("keys %x and %x", a, b)
	}
}
