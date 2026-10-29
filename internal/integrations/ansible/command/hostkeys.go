// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net"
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

// hostKeyTimeout bounds the ssh -G call that names a host's known_hosts
// files.
const hostKeyTimeout = 10 * time.Second

// seedHostKeys gives Lemano, for each host whose key it has not pinned
// yet, the keys the user's own ssh trusts for it, from the files ssh -G
// names (UserKnownHostsFile and GlobalKnownHostsFile). The pass then
// checks the host's key against them, and refuses a different one, as
// ssh would. A host the user's files do not have is pinned on first
// sight by the pass. Nothing here fails a run: what could not be read is
// noted on the host, which is then pinned on first sight.
func seedHostKeys(ctx context.Context, plan []plannedHost) {
	ours, err := ssh.DefaultKnownHostsPath()
	if err != nil {
		return
	}
	for i := range plan {
		p := &plan[i]
		if p.address == "" {
			continue
		}
		name, hostName, files := sshKnownHosts(ctx, p.address, p.port)
		p.notes = append(p.notes, seedKeys([]string{name, hostName}, files, ours)...)
	}
}

// seedKeys copies into ours, for each of names not pinned there yet, the
// keys files accept for it, each written as an entry for that name alone:
// a shared or wildcard entry of the user's files must not give its key to
// another host. A name ours already has is left alone, whatever the
// user's files say. It returns what could not be read.
func seedKeys(names, files []string, ours string) []string {
	var notes []string
	for _, n := range names {
		if n == "" {
			continue
		}
		pinned, revoked, problems := acceptedKeys(n, []string{ours})
		if len(pinned) > 0 || revoked || len(problems) > 0 {
			// Already pinned, or Lemano's own file cannot be read: the
			// pass decides, as it always does.
			continue
		}
		keys, revoked, problems := acceptedKeys(n, files)
		notes = append(notes, problems...)
		if revoked {
			notes = append(notes, n+": a key of your known_hosts is revoked for it: none was copied")
			continue
		}
		var lines []string
		for _, k := range keys {
			lines = append(lines, knownhosts.Line([]string{n}, k))
		}
		if err := appendLines(ours, lines); err != nil {
			notes = append(notes, err.Error())
		}
	}
	return notes
}

// probeKey is a key no host presents, so the database answers with the
// keys it holds for a name.
var probeKey = func() gossh.PublicKey {
	k, err := gossh.NewPublicKey(ed25519.PublicKey(make([]byte, ed25519.PublicKeySize)))
	if err != nil {
		panic(err)
	}
	return k
}()

// probeAddr stands in for the remote address: the database matches the
// host name it is given.
var probeAddr net.Addr = &net.TCPAddr{IP: net.IPv4zero}

// acceptedKeys returns the keys known_hosts files accept for name
// ("host" or "[host]:port"), each file read alone so that one that cannot
// be parsed costs only its own entries, and whether a key that would be
// accepted is also revoked. Missing files are skipped.
func acceptedKeys(name string, files []string) (keys []gossh.PublicKey, revoked bool, problems []string) {
	addr := dialAddress(name)
	for _, f := range files {
		if _, err := os.Stat(f); err != nil {
			continue
		}
		cb, err := knownhosts.New(f)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s cannot be read (%v): its keys were not used", f, err))
			continue
		}
		var ke *knownhosts.KeyError
		var re *knownhosts.RevokedError
		switch err := cb(addr, probeAddr, probeKey); {
		case errors.As(err, &re):
			revoked = true
		case errors.As(err, &ke):
			for _, k := range ke.Want {
				// A key listed for the host and revoked elsewhere in the
				// file must not be copied.
				if errors.As(cb(addr, probeAddr, k.Key), &re) {
					revoked = true
					continue
				}
				keys = append(keys, k.Key)
			}
		}
	}
	return keys, revoked, problems
}

// dialAddress turns a known_hosts name into the host:port form the
// database is asked with.
func dialAddress(name string) string {
	if strings.HasPrefix(name, "[") {
		if host, port, ok := strings.Cut(name[1:], "]:"); ok {
			return net.JoinHostPort(host, port)
		}
	}
	return net.JoinHostPort(name, "22")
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

// appendLines appends known_hosts entries to file.
func appendLines(file string, lines []string) error {
	if len(lines) == 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return fmt.Errorf("pin host keys: %w", err)
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600) //nolint:gosec // Lemano's own known_hosts
	if err != nil {
		return fmt.Errorf("pin host keys: %w", err)
	}
	defer func() { _ = f.Close() }()
	for _, l := range lines {
		if _, err := f.WriteString(l + "\n"); err != nil {
			return fmt.Errorf("pin host keys: %w", err)
		}
	}
	return nil
}
