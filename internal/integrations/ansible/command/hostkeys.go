// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/opafra/lemano/internal/connector/ssh"
)

// hostKeyTimeout bounds each ssh or ssh-keygen call made to find a host's
// key in the user's own known_hosts files.
const hostKeyTimeout = 10 * time.Second

// seedHostKeys gives Lemano, for each host whose key it has not pinned
// yet, the keys the user's own ssh trusts for it: the entries of the
// files ssh -G names (UserKnownHostsFile and GlobalKnownHostsFile),
// hashed or not, are copied into Lemano's known_hosts. The pass then
// checks the host's key against them, and refuses a different one, as
// ssh would. A host the user's files do not have is pinned on first
// sight by the pass (accept-new). Nothing here fails a run: a host whose
// files cannot be read is pinned on first sight.
func seedHostKeys(ctx context.Context, plan []plannedHost) {
	ours, err := ssh.DefaultKnownHostsPath()
	if err != nil {
		return
	}
	for _, p := range plan {
		if p.address == "" {
			continue
		}
		name, hostName, files := sshKnownHosts(ctx, p.address, p.port)
		for _, n := range []string{name, hostName} {
			if n == "" || len(findKnownHost(ctx, n, ours)) > 0 {
				continue
			}
			var lines [][]byte
			for _, f := range files {
				for _, l := range findKnownHost(ctx, n, f) {
					if e, ok := entryFor(n, l); ok {
						lines = append(lines, e)
					}
				}
			}
			appendLines(ours, lines)
		}
	}
}

// knownHostsName is how a known_hosts file names a host on a port.
func knownHostsName(host string, port int) string {
	if port == 0 || port == 22 {
		return host
	}
	return "[" + host + "]:" + strconv.Itoa(port)
}

// sshKnownHosts asks ssh -G for the known_hosts files of a host, and the
// host's name after the configuration's HostName. HostKeyAlias is not
// followed: an alias must not make one host's key stand for another's.
func sshKnownHosts(ctx context.Context, address string, port int) (name, hostName string, files []string) {
	ctx, cancel := context.WithTimeout(ctx, hostKeyTimeout)
	defer cancel()
	args := []string{"-G"}
	if cfg := os.Getenv("LEMANO_SSH_CONFIG"); cfg != "" {
		args = append(args, "-F", cfg)
	}
	if port != 0 {
		args = append(args, "-p", strconv.Itoa(port))
	}
	args = append(args, "--", address)
	out, err := exec.CommandContext(ctx, "ssh", args...).Output() //nolint:gosec // ssh -G prints settings and connects nowhere
	name = knownHostsName(address, port)
	if err != nil {
		return name, "", nil
	}
	home, _ := os.UserHomeDir()
	sshPort := port
	for _, line := range strings.Split(string(out), "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch key {
		case "userknownhostsfile", "globalknownhostsfile":
			for _, f := range strings.Fields(value) {
				if strings.HasPrefix(f, "~/") && home != "" {
					f = filepath.Join(home, f[2:])
				}
				files = append(files, f)
			}
		case "hostname":
			hostName = value
		case "port":
			sshPort, _ = strconv.Atoi(value)
		}
	}
	if hostName != "" {
		hostName = knownHostsName(hostName, sshPort)
	}
	return name, hostName, files
}

// findKnownHost returns the entries of a known_hosts file for name, as
// ssh-keygen -F finds them, hashed entries included; none when the file
// is missing or has none. Markers (@cert-authority, @revoked) are left
// out: Lemano pins plain keys.
func findKnownHost(ctx context.Context, name, file string) [][]byte {
	if _, err := os.Stat(file); err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, hostKeyTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ssh-keygen", "-F", name, "-f", file).Output() //nolint:gosec // reads a known_hosts file
	if err != nil {
		return nil
	}
	var lines [][]byte
	for _, l := range bytes.Split(out, []byte("\n")) {
		l = bytes.TrimSpace(l)
		if len(l) == 0 || l[0] == '#' || l[0] == '@' {
			continue
		}
		lines = append(lines, append([]byte(nil), l...))
	}
	return lines
}

// entryFor rewrites a known_hosts entry found for name as an entry for
// name alone. A found entry can list other hosts or a wildcard pattern;
// copied as it is, it would also add its key to hosts Lemano has already
// pinned with another key, which would then accept either.
func entryFor(name string, line []byte) ([]byte, bool) {
	fields := strings.Fields(string(line))
	if len(fields) < 3 {
		return nil, false
	}
	key, _, _, _, err := gossh.ParseAuthorizedKey([]byte(strings.Join(fields[1:], " ")))
	if err != nil {
		return nil, false
	}
	return []byte(knownhosts.Line([]string{name}, key)), true
}

// appendLines appends known_hosts entries to file.
func appendLines(file string, lines [][]byte) {
	if len(lines) == 0 {
		return
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600) //nolint:gosec // Lemano's own known_hosts
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	for _, l := range lines {
		_, _ = f.Write(append(l, '\n'))
	}
}
