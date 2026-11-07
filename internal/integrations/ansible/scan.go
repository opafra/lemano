// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"bufio"
	"context"
	_ "embed" // the scan script
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// scanScript lists a playbook's unsafe tasks with Ansible's own loader.
//
//go:embed scan.py
var scanScript string

// PlaybookCommand is the program a check runs.
const PlaybookCommand = "ansible-playbook"

// scanTimeout bounds the scan of a playbook.
const scanTimeout = 2 * time.Minute

// The reasons of a [ScanFinding].
const (
	// UnsafeCheckMode: the task sets check_mode: false, so it runs for
	// real in check mode.
	UnsafeCheckMode = "check_mode"
	// UnsafeTemplated: an include whose file name is templated, which
	// cannot be read before the run.
	UnsafeTemplated = "templated"
	// UnsafeNotFound: an include whose file could not be read.
	UnsafeNotFound = "notfound"
)

// ScanFinding is a task the check cannot run safely without a flag.
type ScanFinding struct {
	Name   string `json:"name"`
	Action string `json:"action"`
	// Path is where the task is written, as file:line.
	Path string `json:"path"`
	// Why is one of UnsafeCheckMode, UnsafeTemplated, UnsafeNotFound.
	Why string `json:"why"`
}

// ScanResult is what the scan of a playbook found.
type ScanResult struct {
	Findings []ScanFinding `json:"findings"`
	// Hosts are the hosts of the playbook's plays, after the limit.
	Hosts []string `json:"hosts"`
	// PluginMissing is set when Ansible, as the run would be configured,
	// does not find the lemano.lemano.record callback plugin.
	PluginMissing bool `json:"pluginMissing,omitempty"`
	// Plays are the plays' hosts without the limit, with the places of
	// their tasks (file:line).
	Plays []ScanPlay `json:"plays,omitempty"`
}

// ScanPlay is a play: every host it targets, whatever the limit, and the
// places of its tasks.
type ScanPlay struct {
	Hosts []string `json:"hosts"`
	Tasks []string `json:"tasks"`
}

// HostsOf returns the hosts of the plays that run a task at place, or of
// the plays that run a task of file when place has no line.
func HostsOf(plays []ScanPlay, place string) []string {
	var out []string
	for _, p := range plays {
		hit := false
		for _, t := range p.Tasks {
			if t == place || strings.HasPrefix(t, place+":") {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		for _, h := range p.Hosts {
			if !slices.Contains(out, h) {
				out = append(out, h)
			}
		}
	}
	return out
}

// ScanRequest names the playbooks to scan, with the inventory and limit
// of the run.
type ScanRequest struct {
	Playbooks   []string `json:"playbooks"`
	Inventories []string `json:"inventories,omitempty"`
	Limit       string   `json:"limit,omitempty"`
	// ExtraVars are the run's -e values, VaultIDs its --vault-id values
	// and VaultPasswordFiles its --vault-password-file values: the scan
	// loads the playbook with them, as the run does.
	ExtraVars          []string `json:"extraVars,omitempty"`
	VaultIDs           []string `json:"vaultIds,omitempty"`
	VaultPasswordFiles []string `json:"vaultPasswordFiles,omitempty"`
}

// ScanPlayHosts is the action of a finding about a play whose hosts
// could not be resolved before the run.
const ScanPlayHosts = "hosts"

// Scan loads the playbooks with Ansible's own loader, in the Python that
// runs ansible-playbook, without running anything, and lists the tasks
// that would run for real in check mode and the includes that cannot be
// read before the run.
func Scan(ctx context.Context, req ScanRequest, dir string) (*ScanResult, error) {
	python, err := PlaybookPython()
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	errOut := &tailWriter{n: scanErrorBytes}
	// -P: the current folder, which is the user's project, is not put
	// on the module path.
	out, status, err := executeCapturing(ctx, python, []string{"-P", "-c", scanScript, string(b)}, nil, dir, scanTimeout,
		MaxInventorySize, errOut)
	if err != nil {
		return nil, err
	}
	if status != 0 {
		msg := strings.TrimSpace(errOut.String())
		if i := strings.LastIndex(msg, "\n"); i >= 0 {
			msg = msg[i+1:]
		}
		return nil, fmt.Errorf("the playbook could not be loaded to look for tasks that run in check mode: %s", msg)
	}
	var res ScanResult
	if err := json.Unmarshal(out, &res); err != nil {
		return nil, fmt.Errorf("read the scan of the playbook: %w", err)
	}
	return &res, nil
}

// PlaybookPython returns the Python interpreter ansible-playbook runs
// with, from the first line of the program found on PATH.
func PlaybookPython() (string, error) {
	p, err := exec.LookPath(PlaybookCommand)
	if err != nil {
		return "", fmt.Errorf("%s was not found on PATH: install ansible-core", PlaybookCommand)
	}
	f, err := os.Open(p) //nolint:gosec // the ansible-playbook found on PATH
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	return interpreter(f, p)
}

// interpreter reads the interpreter of a script from its "#!" line.
func interpreter(r io.Reader, script string) (string, error) {
	line, _ := bufio.NewReader(io.LimitReader(r, 4096)).ReadString('\n')
	if !strings.HasPrefix(line, "#!") {
		return "", fmt.Errorf("%s does not start with #!: its Python cannot be found", script)
	}
	fields := strings.Fields(strings.TrimPrefix(line, "#!"))
	if len(fields) == 0 {
		return "", fmt.Errorf("%s names no interpreter", script)
	}
	if filepath.Base(fields[0]) == "env" {
		for _, f := range fields[1:] {
			if !strings.HasPrefix(f, "-") {
				return exec.LookPath(f)
			}
		}
		return "", fmt.Errorf("%s names no interpreter after env", script)
	}
	return fields[0], nil
}

// ConfiguredCallbacks returns the callbacks Ansible enables when run from
// dir (callbacks_enabled, from the environment or ansible.cfg), from
// ansible-config dump; nil when it cannot be read.
func ConfiguredCallbacks(ctx context.Context, dir string) []string {
	out, status, err := executeCapturing(ctx, "ansible-config", []string{"dump", "--format", "json"}, nil, dir,
		scanTimeout, MaxInventorySize, nil)
	if err != nil || status != 0 {
		return nil
	}
	return callbacksFromDump(out)
}

// callbacksFromDump reads CALLBACKS_ENABLED from the JSON of
// ansible-config dump: a list of settings, each with its name and value.
func callbacksFromDump(b []byte) []string {
	var settings []struct {
		Name  string `json:"name"`
		Value any    `json:"value"`
	}
	if json.Unmarshal(b, &settings) != nil {
		return nil
	}
	for _, s := range settings {
		if s.Name != "CALLBACKS_ENABLED" {
			continue
		}
		var out []string
		switch v := s.Value.(type) {
		case []any:
			for _, x := range v {
				if str, ok := x.(string); ok {
					out = append(out, str)
				}
			}
		case string:
			out = strings.Split(v, ",")
		}
		return out
	}
	return nil
}

// scanErrorBytes is how much of the scan's standard error is kept: the
// end of it, where an error says what went wrong.
const scanErrorBytes = 4096

// tailWriter keeps the last n bytes written to it.
type tailWriter struct {
	n   int
	buf []byte
}

func (t *tailWriter) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.n {
		t.buf = append(t.buf[:0], t.buf[len(t.buf)-t.n:]...)
	}
	return len(p), nil
}

func (t *tailWriter) String() string { return string(t.buf) }
