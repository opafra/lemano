// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package kinds

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// firstBoot runs the helper library's lemano_first_boot on root.
func firstBoot(t *testing.T, root string) string {
	t.Helper()
	helpers, err := filepath.Abs(filepath.Join("..", "..", "kinds", "helpers.sh"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "sh", "-c", `. "$1" && lemano_first_boot`, "sh", helpers) //nolint:gosec // the repository's own helper library
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "LEMANO_ROOT=" + root}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("lemano_first_boot: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// An image ships /etc/machine-id empty and systemd writes the ID into it
// at the first boot: the file's birth is the image's build, its
// modification time the first boot. The modification time is used.
func TestFirstBootFromMachineID(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the helpers target Linux")
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "etc"), 0o750); err != nil {
		t.Fatal(err)
	}
	mid := filepath.Join(root, "etc", "machine-id")
	// Born now (the image's build), written at a first boot an hour on.
	if err := os.WriteFile(mid, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := firstBoot(t, root); got != "" {
		t.Errorf("empty machine-id: first boot %q, want none", got)
	}
	if err := os.WriteFile(mid, []byte("uninitialized\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := firstBoot(t, root); got != "" {
		t.Errorf("uninitialized machine-id: first boot %q, want none", got)
	}
	if err := os.WriteFile(mid, []byte("0123456789abcdef0123456789abcdef\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	boot := time.Now().Add(time.Hour).Truncate(time.Second)
	if err := os.Chtimes(mid, boot, boot); err != nil {
		t.Fatal(err)
	}
	want := strconv.FormatInt(boot.Unix(), 10) + "\tmachine-id"
	if got := firstBoot(t, root); got != want {
		t.Errorf("first boot %q, want %q (the machine ID's modification time, not its birth)", got, want)
	}
	// The Debian installer's folder, made before, is earlier and wins.
	inst := filepath.Join(root, "var", "log", "installer")
	if err := os.MkdirAll(inst, 0o750); err != nil {
		t.Fatal(err)
	}
	if got := firstBoot(t, root); !strings.HasSuffix(got, "\tinstaller") {
		t.Errorf("with the installer's folder: first boot %q, want it from the installer", got)
	}
}
