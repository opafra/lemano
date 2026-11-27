// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// A first discovery of a lab host reads the whole host, which takes
// seconds, and most tests need one before they do anything of their own.
// Each host is therefore read once, for the whole run, in a world of its
// own: the baseline. A test that needs a host that has been read once
// copies that world (its store, key, known_hosts file and target files)
// and carries on from generation 0, exactly where its own first
// discovery would have left it. A test whose subject is the first
// discovery itself, a store made another way, or a target file of its own
// keeps making its own world with newEnv.
//
// The baseline is built by the first test that asks for the host, while
// no test is changing that host: a test that changes a host holds it
// exclusively, builds the baseline before it changes anything, and puts
// the host back before it ends, so the host is always as the lab left it
// when a baseline is built.

// baseline is the world of the shared first discovery of one lab host.
type baseline struct {
	once sync.Once
	// built is set only when the first discovery went as the host's
	// privilege says it should; a test that finds it unset fails at once
	// rather than build on a world that never came to be.
	built bool
	// root holds the world: config, data and targets folders.
	root string
	// code is the exit code of the first discovery, and first its result.
	code  int
	first discoverResult
	// transcript is what the runs of the baseline printed.
	transcript string
}

var (
	baselinesMu sync.Mutex
	baselines   = map[string]*baseline{}
)

// firstPass returns the baseline of h, building it when no test has asked
// for it yet.
func firstPass(t *testing.T, h labHost) *baseline {
	t.Helper()
	needLease(t, h.name, false)
	baselinesMu.Lock()
	b, ok := baselines[h.name]
	if !ok {
		b = &baseline{}
		baselines[h.name] = b
	}
	baselinesMu.Unlock()

	b.once.Do(func() { b.build(t, h) })
	if !b.built {
		t.Fatalf("the shared first discovery of %s failed in another test", h.name)
	}
	return b
}

// forgetBaselines drops every baseline, so that the next test to ask for a
// host reads it again. A test that changes something every host shares
// (the kernel's modules, say) calls it when it has put its changes back,
// while it holds every host: what stays behind is not in the baselines
// made before it.
func forgetBaselines() {
	baselinesMu.Lock()
	defer baselinesMu.Unlock()
	clear(baselines)
}

// forgetBaseline drops the baseline of one host, so that the next test to
// ask for it reads it again. A test that has rebooted the host calls it
// while it still holds the host: a baseline made before the boot would
// show the boot as a change in every test that starts from it.
func forgetBaseline(host string) {
	baselinesMu.Lock()
	defer baselinesMu.Unlock()
	delete(baselines, host)
}

// build runs the first discovery of h in a world of its own.
func (b *baseline) build(t *testing.T, h labHost) {
	t.Helper()
	root, err := os.MkdirTemp(scratchDir, "baseline-"+h.name+"-")
	if err != nil {
		t.Fatalf("make the folder of the baseline of %s: %v", h.name, err)
	}
	e := newEnvAt(t, root)
	e.initStore()
	e.addHost(h)
	// Without sudo, a pass is partial unless the target declares that it
	// runs without root on purpose.
	b.code = 0
	if h.partialWithoutSudo() {
		b.code = 7
	}
	b.first = e.discover(b.code, h.name, "--accept-new-host-key")
	b.root = root
	b.transcript = e.allOutput()
	b.built = true
}

// env returns a world for t that starts as the baseline ended: the store
// at generation 0, the host's key pinned, the target file written. The
// runs of the baseline are in its transcript, so a test that scans
// everything the binary printed scans the first discovery too.
func (b *baseline) env(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	for _, dir := range []string{"config", "data", "targets"} {
		if err := copyTree(filepath.Join(b.root, dir), filepath.Join(filepath.Dir(e.home), dir)); err != nil {
			t.Fatalf("copy the baseline: %v", err)
		}
	}
	e.transcript.WriteString(b.transcript)
	return e
}

// copyTree copies the folder src to dst, keeping file modes. dst may
// exist already; its files are replaced.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			if err := os.MkdirAll(target, info.Mode().Perm()); err != nil {
				return err
			}
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", path)
		}
		return copyFile(path, target, info.Mode().Perm())
	})
}

func copyFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src) //nolint:gosec // a file of the baseline, in the scratch folder this package made
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm) //nolint:gosec // a file in the test's own temporary folder
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
