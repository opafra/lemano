// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build unix

package lock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// osLock is an exclusive flock(2) lock on a file of its own. The kernel
// ties it to the open file description and drops it when the last
// descriptor of that description closes, which includes the process
// ending however it ends. The descriptor is not inherited by programs
// this process starts (os.OpenFile sets close-on-exec), so a child cannot
// keep the lock after its parent has died.
//
// It is never taken on the store's own file: SQLite opens and closes
// that file, and a lock of the fcntl kind is dropped when a process
// closes any descriptor of the file.
type osLock struct{ f *os.File }

// takeOSLock tries to take the lock on the file at path, creating the
// file and its folder when needed, and never waits. It reports false,
// with no error, when another open file description holds it: another
// process, or this one through another descriptor.
func takeOSLock(path string) (*osLock, bool, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil { //nolint:gosec // G703: the path is built from the store's folder and a digest
		return nil, false, fmt.Errorf("make the folder of the lock file: %w", err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // G304: the path is built from the store's folder and a digest
	if err != nil {
		return nil, false, fmt.Errorf("open the lock file: %w", err)
	}
	var lockErr error
	ctrl, err := f.SyscallConn()
	if err == nil {
		err = ctrl.Control(func(fd uintptr) {
			for {
				lockErr = unix.Flock(int(fd), unix.LOCK_EX|unix.LOCK_NB)
				if !errors.Is(lockErr, unix.EINTR) {
					return
				}
			}
		})
	}
	if err == nil {
		err = lockErr
	}
	switch {
	case err == nil:
		return &osLock{f: f}, true, nil
	case errors.Is(err, unix.EWOULDBLOCK):
		_ = f.Close()
		return nil, false, nil
	default:
		_ = f.Close()
		return nil, false, fmt.Errorf("lock the lock file: %w", err)
	}
}

// release drops the lock. It is safe on nil and to call twice.
func (l *osLock) release() {
	if l == nil || l.f == nil {
		return
	}
	_ = l.f.Close()
	l.f = nil
}

// osLocksSupported says whether this system has the lock.
const osLocksSupported = true
