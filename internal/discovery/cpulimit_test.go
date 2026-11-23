// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// cpuLimitFunc extracts the cpu_limit function from the facts step, so it
// can be tested against control group files the test machine does not
// have.
func cpuLimitFunc(t *testing.T) string {
	t.Helper()
	m := regexp.MustCompile(`(?ms)^cpu_limit\(\) \{\n.*?^\}\n`).FindString(factsStep)
	if m == "" {
		t.Fatal("cpu_limit not found in the facts step")
	}
	return m
}

func TestScriptCPULimit(t *testing.T) {
	shells := findShells(t)
	if _, err := exec.LookPath("awk"); err != nil {
		t.Skip("awk not found")
	}
	// files lists a path under the fixture's root and its content, in turn.
	tests := []struct {
		name  string
		files []string
		want  string
	}{
		{"no control groups", nil, ""},
		{"v2, no quota", []string{"proc/self/cgroup", "0::/system.slice/ssh.service\n",
			"sys/fs/cgroup/system.slice/ssh.service/cpu.max", "max 100000\n"}, ""},
		{"v2, two processors", []string{"proc/self/cgroup", "0::/system.slice/ssh.service\n",
			"sys/fs/cgroup/system.slice/ssh.service/cpu.max", "200000 100000\n"}, "2"},
		{"v2, a fraction rounds up", []string{"proc/self/cgroup", "0::/a\n", "sys/fs/cgroup/a/cpu.max", "150000 100000\n"}, "2"},
		{"v2, less than one is one", []string{"proc/self/cgroup", "0::/a\n", "sys/fs/cgroup/a/cpu.max", "20000 100000\n"}, "1"},
		{"v2, a container's own root", []string{"proc/self/cgroup", "0::/\n", "sys/fs/cgroup/cpu.max", "200000 100000\n"}, "2"},
		{"v2, the lowest of the cgroup and its parents", []string{"proc/self/cgroup", "0::/a/b/c\n",
			"sys/fs/cgroup/a/b/c/cpu.max", "max 100000\n", "sys/fs/cgroup/a/b/cpu.max", "400000 100000\n",
			"sys/fs/cgroup/a/cpu.max", "300000 100000\n", "sys/fs/cgroup/cpu.max", "max 100000\n"}, "3"},
		{"v1, a quota", []string{"proc/self/cgroup", "12:memory:/docker/x\n4:cpu,cpuacct:/docker/x\n1:name=systemd:/docker/x\n",
			"sys/fs/cgroup/cpu,cpuacct/docker/x/cpu.cfs_quota_us", "300000\n",
			"sys/fs/cgroup/cpu,cpuacct/docker/x/cpu.cfs_period_us", "100000\n"}, "3"},
		{"v1, no quota", []string{"proc/self/cgroup", "4:cpu,cpuacct:/docker/x\n",
			"sys/fs/cgroup/cpu,cpuacct/docker/x/cpu.cfs_quota_us", "-1\n",
			"sys/fs/cgroup/cpu,cpuacct/docker/x/cpu.cfs_period_us", "100000\n"}, ""},
		{"v1, a controller named cpu alone", []string{"proc/self/cgroup", "3:cpu:/x\n",
			"sys/fs/cgroup/cpu/x/cpu.cfs_quota_us", "100000\n", "sys/fs/cgroup/cpu/x/cpu.cfs_period_us", "100000\n"}, "1"},
		{"a controller that only looks like cpu", []string{"proc/self/cgroup", "3:cpuset:/x\n",
			"sys/fs/cgroup/cpuset/x/cpu.cfs_quota_us", "100000\n", "sys/fs/cgroup/cpuset/x/cpu.cfs_period_us", "100000\n"}, ""},
		{"a period of zero", []string{"proc/self/cgroup", "0::/a\n", "sys/fs/cgroup/a/cpu.max", "100000 0\n"}, ""},
	}
	fn := cpuLimitFunc(t)
	for _, sh := range shells {
		for _, tt := range tests {
			t.Run(filepath.Base(sh)+"/"+tt.name, func(t *testing.T) {
				root := t.TempDir()
				for i := 0; i < len(tt.files); i += 2 {
					full, content := filepath.Join(root, tt.files[i]), tt.files[i+1]
					if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				cmd := exec.Command(sh, "-c", "set -eu\n"+fn+"cpu_limit") //nolint:gosec // runs a function of the embedded script
				cmd.Env = append(os.Environ(), "LEMANO_ROOT="+root, "LC_ALL=C")
				out, err := cmd.Output()
				if err != nil {
					t.Fatalf("cpu_limit: %v", err)
				}
				if got := strings.TrimSpace(string(out)); got != tt.want {
					t.Errorf("cpu_limit = %q, want %q", got, tt.want)
				}
			})
		}
	}
}
