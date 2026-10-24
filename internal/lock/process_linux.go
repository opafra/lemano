// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build linux

package lock

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"syscall"
	"time"
)

const (
	// clockTicksPerSecond is the unit of the start time in /proc/<pid>/stat
	// (USER_HZ). It is 100 on every Linux architecture Lemano supports;
	// asking sysconf(_SC_CLK_TCK) would need cgo.
	clockTicksPerSecond = 100

	// recycleSlack is how much later than the lock's acquisition time a
	// process may have started before it is declared not to be the holder.
	// It is far more than any error in the start time (whole seconds), so
	// that a clock correction while the holder runs does not make a live
	// holder look like a recycled process ID. Where it errs, it errs
	// towards keeping the lock.
	recycleSlack = 5 * time.Minute

	// calibrationTolerance is how far the start time that /proc gives for
	// this very process may differ from the time this process recorded
	// when it started, before /proc is not trusted: a virtualised /proc
	// (lxcfs) or a clock set since start would make every start time wrong.
	calibrationTolerance = 3 * time.Second
)

// processStart is when this process began running, as the wall clock saw
// it. It is set once, when the package is initialised, and only read: it
// calibrates the start times read from /proc.
var processStart = time.Now()

// processGone reports whether the process pid, which held a lock taken at
// acquired, is certainly gone. It answers false when unsure.
func processGone(pid int, acquired time.Time) bool {
	if pid <= 0 {
		// kill(0, 0) would signal this process's own group, and no holder
		// has such a PID, so the record is not one to act on.
		return false
	}
	if exists, err := pidExists(pid); err == nil && !exists {
		return true
	}
	st, err := readStat(pid)
	if err != nil {
		// The process may have exited between the two steps.
		exists, kerr := pidExists(pid)
		return kerr == nil && !exists
	}
	if st.state == 'Z' || st.state == 'X' {
		// Exited, waiting for its parent to collect it: it holds nothing,
		// and its SQLite connection is closed, but kill(pid, 0) succeeds.
		return true
	}
	return startedAfter(st.startTicks, acquired)
}

// pidExists reports whether a process with this ID exists, whoever owns
// it: kill with signal 0 sends nothing and only checks. EPERM means the
// process exists but belongs to another user, so it counts as existing. Any
// other error is returned and the caller assumes the process exists.
func pidExists(pid int) (bool, error) {
	err := syscall.Kill(pid, 0)
	switch {
	case err == nil, errors.Is(err, syscall.EPERM):
		return true, nil
	case errors.Is(err, syscall.ESRCH):
		return false, nil
	default:
		return false, err
	}
}

// procStat holds the fields of /proc/<pid>/stat that are used.
type procStat struct {
	// state is the process state letter (field 3), for example 'R', 'S'
	// or 'Z' for a zombie.
	state byte
	// startTicks is the start time in clock ticks after boot (field 22).
	startTicks uint64
}

func readStat(pid int) (procStat, error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return procStat{}, err
	}
	return parseStat(data)
}

// parseStat reads the state and start time from the content of
// /proc/<pid>/stat. The second field, the command name in parentheses, may
// itself contain spaces and parentheses, so the fields that follow are
// found after the last closing parenthesis (proc_pid_stat(5)).
func parseStat(data []byte) (procStat, error) {
	i := bytes.LastIndexByte(data, ')')
	if i < 0 {
		return procStat{}, errors.New("parse stat: no command name")
	}
	// fields[0] is field 3 (state), so field 22 is fields[19].
	fields := bytes.Fields(data[i+1:])
	if len(fields) < 20 || len(fields[0]) != 1 {
		return procStat{}, errors.New("parse stat: too few fields")
	}
	ticks, err := strconv.ParseUint(string(fields[19]), 10, 64)
	if err != nil {
		return procStat{}, fmt.Errorf("parse stat: start time: %w", err)
	}
	return procStat{state: fields[0][0], startTicks: ticks}, nil
}

// bootTime returns when the system booted, from the btime line of
// /proc/stat (seconds since the Epoch, proc_stat(5)). The whole file is
// read because its interrupt line can be longer than a scanner's buffer.
func bootTime() (time.Time, error) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, err
	}
	rest, ok := bytes.CutPrefix(data, []byte("btime "))
	if !ok {
		_, rest, ok = bytes.Cut(data, []byte("\nbtime "))
	}
	if !ok {
		return time.Time{}, errors.New("read boot time: no btime line")
	}
	field, _, _ := bytes.Cut(rest, []byte("\n"))
	secs, err := strconv.ParseInt(string(bytes.TrimSpace(field)), 10, 64)
	if err != nil || secs <= 0 {
		return time.Time{}, errors.New("read boot time: bad btime line")
	}
	return time.Unix(secs, 0), nil
}

// startTime converts a start time in clock ticks after boot to a time.
func startTime(boot time.Time, ticks uint64) (time.Time, error) {
	const tick = time.Second / clockTicksPerSecond
	if ticks > math.MaxInt64/uint64(tick) {
		return time.Time{}, errors.New("start time out of range")
	}
	return boot.Add(time.Duration(ticks) * tick), nil
}

// startedAfter reports whether the process whose start time is startTicks
// began running more than recycleSlack after acquired. A lock's holder
// started before it took the lock, so such a process is a different one
// that was given the same ID. It answers false whenever /proc cannot be
// trusted to give start times on this clock: it first checks the start
// time /proc gives for this process against processStart.
func startedAfter(startTicks uint64, acquired time.Time) bool {
	boot, err := bootTime()
	if err != nil {
		return false
	}
	self, err := readStat(os.Getpid())
	if err != nil {
		return false
	}
	own, err := startTime(boot, self.startTicks)
	if err != nil || own.Sub(processStart).Abs() > calibrationTolerance {
		return false
	}
	start, err := startTime(boot, startTicks)
	if err != nil {
		return false
	}
	return start.After(acquired.Add(recycleSlack))
}
