// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build linux

package lock

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestParseStat(t *testing.T) {
	tests := []struct {
		name string
		data string
		want procStat
		bad  bool
	}{
		{
			name: "plain",
			data: "1234 (sh) S 1 1234 1234 0 -1 4194560 100 0 0 0 0 0 0 0 20 0 1 0 987654 1000 100 18446744073709551615 0 0 0 0 0 0 0 0 0 0 0 0 17 0 0 0\n",
			want: procStat{state: 'S', startTicks: 987654},
		},
		{
			name: "name with spaces and parentheses",
			data: "42 (a) b (c) Z 1 42 42 0 -1 4 0 0 0 0 0 0 0 0 20 0 1 0 55 1 1 1 0 0 0 0 0 0 0 0 0 0 17 0 0 0\n",
			want: procStat{state: 'Z', startTicks: 55},
		},
		{name: "no parenthesis", data: "42 sh S 1", bad: true},
		{name: "too few fields", data: "42 (sh) S 1 42 42", bad: true},
		{name: "empty", data: "", bad: true},
		{name: "start time not a number", data: "42 (sh) S 1 42 42 0 -1 4 0 0 0 0 0 0 0 0 20 0 1 0 x 1 1 1\n", bad: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseStat([]byte(tt.data))
			if (err != nil) != tt.bad {
				t.Fatalf("parseStat err = %v, want error: %v", err, tt.bad)
			}
			if !tt.bad && got != tt.want {
				t.Errorf("parseStat = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestStartTime(t *testing.T) {
	boot := time.Unix(1_700_000_000, 0)
	got, err := startTime(boot, 12345)
	if err != nil {
		t.Fatal(err)
	}
	if want := boot.Add(123*time.Second + 450*time.Millisecond); !got.Equal(want) {
		t.Errorf("startTime = %v, want %v", got, want)
	}
	if _, err := startTime(boot, 1<<63); err == nil {
		t.Error("startTime accepted a value that overflows")
	}
}

func TestProcessGone(t *testing.T) {
	self := os.Getpid()
	longAgo := time.Now().Add(-time.Hour)
	if processGone(self, time.Now()) {
		t.Error("this process was declared gone")
	}
	for _, pid := range []int{0, -1} {
		if processGone(pid, longAgo) {
			t.Errorf("processGone(%d) = true, want false: not a holder's PID", pid)
		}
	}
	if !processGone(deadPID(t), longAgo) {
		t.Error("an exited process was not declared gone")
	}
	if !processGone(1<<30, longAgo) {
		t.Error("a process ID beyond pid_max was not declared gone")
	}
}

// TestProcessStartedAfterLock covers a recycled process ID: this process
// is alive, but if it started long after the lock was taken it cannot be
// the lock's holder.
func TestProcessStartedAfterLock(t *testing.T) {
	if !procTrusted() {
		t.Skip("/proc does not give start times consistent with this process's clock")
	}
	self := os.Getpid()
	if !processGone(self, time.Now().Add(-time.Hour)) {
		t.Error("a process that started an hour after the lock was not declared gone")
	}
	if processGone(self, time.Now().Add(-time.Minute)) {
		t.Error("a process that started within the slack of the lock was declared gone")
	}
	if processGone(self, time.Now()) {
		t.Error("a process that started before the lock was declared gone")
	}
}

// procTrusted reports whether startedAfter's calibration passes here.
func procTrusted() bool {
	boot, err := bootTime()
	if err != nil {
		return false
	}
	st, err := readStat(os.Getpid())
	if err != nil {
		return false
	}
	start, err := startTime(boot, st.startTicks)
	return err == nil && start.Sub(processStart).Abs() <= calibrationTolerance
}

// TestZombieIsGone starts a process that exits and is not waited for, so
// that it stays a zombie: kill(pid, 0) still succeeds for it.
func TestZombieIsGone(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$") //nolint:gosec // G204: runs the test binary itself
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Wait() }()
	pid := cmd.Process.Pid

	deadline := time.Now().Add(10 * time.Second)
	for {
		st, err := readStat(pid)
		if err == nil && st.state == 'Z' {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the child did not become a zombie: %+v, %v", st, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if exists, err := pidExists(pid); err != nil || !exists {
		t.Fatalf("pidExists(zombie) = %v, %v; the test needs kill(pid, 0) to succeed", exists, err)
	}
	if !processGone(pid, time.Now()) {
		t.Error("a zombie was not declared gone")
	}

	// And a stale lock held by the zombie is taken over.
	a, _ := newStores(t)
	host, _ := os.Hostname()
	insertLock(t, a, "web-07", "lock-zombie", host, pid, time.Now())
	lk, err := New(a, Options{}).Acquire(context.Background(), "web-07", "discover")
	if err != nil {
		t.Fatalf("Acquire over a zombie's lock: %v", err)
	}
	_ = lk.Release(context.Background())
}

func TestPidExists(t *testing.T) {
	if exists, err := pidExists(os.Getpid()); err != nil || !exists {
		t.Errorf("pidExists(self) = %v, %v", exists, err)
	}
	// Process 1 belongs to root: for any other user kill gives EPERM, which
	// must count as existing.
	if exists, err := pidExists(1); err != nil || !exists {
		t.Errorf("pidExists(1) = %v, %v; want true", exists, err)
	}
	if exists, err := pidExists(1 << 30); err != nil || exists {
		t.Errorf("pidExists(1<<30) = %v, %v; want false", exists, err)
	}
}
