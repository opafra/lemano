// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package sshconfig

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/opafra/lemano/internal/connector"
)

// DefaultTimeout bounds one run of ssh -G. Resolving is local and quick,
// but a Match exec block runs a command of the user's, which can hang.
const DefaultTimeout = 10 * time.Second

// NoConfig is the ConfigFile value that turns resolution off, as "-F
// none" makes ssh read no configuration.
const NoConfig = "none"

// Limits on what is read from ssh -G.
const (
	maxOutput = 1 << 20
	maxStderr = 4 << 10
)

// Options configures a [Resolver].
type Options struct {
	// Program is the ssh client to run; empty means "ssh" on PATH.
	Program string
	// ConfigFile is passed to ssh as -F: a configuration file read instead
	// of the user's and the system-wide ones. Empty means ssh's own
	// files.
	ConfigFile string
	// Off, when not empty, turns resolution off for every target; it is
	// the reason shown.
	Off string
	// Timeout bounds each run of ssh -G; zero means [DefaultTimeout].
	Timeout time.Duration
	// LookupEnv reads environment variables named in the configuration;
	// nil means os.LookupEnv. ssh itself runs with the process's
	// environment.
	LookupEnv func(string) (string, bool)
}

// Resolver resolves targets' connection settings. Its methods are safe
// for concurrent use.
type Resolver struct {
	opts Options

	// local holds what the tokens need about this machine, read once.
	localOnce sync.Once
	local     tokens

	// availability is checked once: whether the ssh client exists and
	// supports -G.
	availMu      sync.Mutex
	availChecked bool
	unavailable  string
}

// New returns a Resolver.
func New(opts Options) *Resolver {
	if opts.Timeout == 0 {
		opts.Timeout = DefaultTimeout
	}
	if opts.LookupEnv == nil {
		opts.LookupEnv = os.LookupEnv
	}
	if opts.Program == "" {
		opts.Program = "ssh"
	}
	if opts.ConfigFile == NoConfig && opts.Off == "" {
		opts.Off = "turned off for this run"
	}
	return &Resolver{opts: opts}
}

// Resolve returns t with the settings of the user's ssh configuration
// applied where the target file leaves them out, and its jump hosts
// resolved one by one. When resolution is off for the target or the run,
// or ssh is not available, t comes back as it is and the resolution says
// why. An error means ssh could not resolve the target: nothing should be
// connected then.
func (r *Resolver) Resolve(ctx context.Context, t connector.Target) (connector.Target, connector.Resolution, error) {
	switch {
	case r.opts.Off != "":
		return t, static(t, connector.SSHConfigOff, r.opts.Off), nil
	case !t.SSHConfig:
		return t, static(t, connector.SSHConfigOff, "spec.connector.sshConfig is false"), nil
	}
	if reason := r.available(ctx); reason != "" {
		return t, static(t, connector.SSHConfigUnavailable, reason), nil
	}
	return r.resolve(ctx, t, 0, false)
}

// static describes a target whose settings are its own file's.
func static(t connector.Target, state connector.SSHConfigState, reason string) connector.Resolution {
	res := connector.Resolution{SSHConfig: state, Reason: reason, Sources: map[string]connector.Source{
		connector.SettingHost: connector.SourceTarget,
		connector.SettingPort: sourceOf(t.Port != 0),
		connector.SettingUser: sourceOf(t.User != ""),
	}}
	if strings.TrimSpace(t.ProxyJump) != "" && strings.TrimSpace(t.ProxyJump) != connector.NoProxy {
		res.Sources[connector.SettingProxyJump] = connector.SourceTarget
	}
	if c := strings.TrimSpace(t.ProxyCommand); c != "" && c != connector.NoProxy {
		res.Sources[connector.SettingProxyCommand] = connector.SourceTarget
	}
	return res
}

func sourceOf(stated bool) connector.Source {
	if stated {
		return connector.SourceTarget
	}
	return connector.SourceDefault
}

// available reports why ssh cannot resolve settings, or "" when it can.
// A run with "-F none" shows whether the client exists and knows -G
// without reading any configuration.
func (r *Resolver) available(ctx context.Context) string {
	r.availMu.Lock()
	defer r.availMu.Unlock()
	if r.availChecked {
		return r.unavailable
	}
	if _, err := exec.LookPath(r.opts.Program); err != nil {
		r.unavailable, r.availChecked = "the ssh client was not found on PATH", true
		return r.unavailable
	}
	_, _, err := r.run(ctx, "localhost", []string{"-G", "-F", NoConfig, "--", "localhost"}, maxStderr)
	if ctx.Err() != nil {
		// Interrupted: nothing was learnt; the resolution that follows
		// fails on the same context.
		return ""
	}
	var cfgErr *connector.SSHConfigError
	switch {
	case errors.As(err, &cfgErr) && cfgErr.ExitStatus > 0:
		r.unavailable = "the ssh client cannot print its configuration (ssh -G): " + cfgErr.Stderr
	case err != nil:
		r.unavailable = "the ssh client did not run: " + err.Error()
	}
	r.availChecked = true
	return r.unavailable
}

// args returns the ssh -G arguments for t, with config as -F when not
// empty. Every setting the target states goes on the command line, so it
// wins over the configuration and Match blocks see it.
func args(t connector.Target, config string) []string {
	a := []string{"-G"}
	if config != "" {
		a = append(a, "-F", config)
	}
	if t.User != "" {
		a = append(a, "-l", t.User)
	}
	if t.Port != 0 {
		a = append(a, "-p", strconv.Itoa(t.Port))
	}
	if j := strings.TrimSpace(t.ProxyJump); j != "" {
		a = append(a, "-J", j)
	}
	// ssh takes everything after "--" as the destination, so a host can
	// never be read as an option.
	return append(a, "--", t.Host)
}

// resolve runs ssh -G for t and its comparison run, and builds the
// result. depth counts the jump hosts resolved on the way, to stop a loop
// in the configuration; hop is set for a jump host, whose user defaults to
// the local user name as in ssh.
func (r *Resolver) resolve(ctx context.Context, t connector.Target, depth int, hop bool) (connector.Target, connector.Resolution, error) {
	if depth > connector.MaxJumps {
		return t, connector.Resolution{}, &connector.SSHConfigError{Host: t.Host, ExitStatus: -1,
			Err: fmt.Errorf("more than %d jump hosts: is there a loop of ProxyJump settings?", connector.MaxJumps)}
	}
	if err := (connector.Target{Name: t.Name, Host: t.Host}).Validate(); err != nil {
		return t, connector.Resolution{}, err
	}
	out, _, err := r.run(ctx, t.Host, args(t, r.opts.ConfigFile), maxStderr)
	if err != nil {
		return t, connector.Resolution{}, err
	}
	base, _, err := r.run(ctx, t.Host, args(t, NoConfig), maxStderr)
	if err != nil {
		return t, connector.Resolution{}, err
	}
	got, defaults := parse(out), parse(base)

	res := connector.Resolution{SSHConfig: connector.SSHConfigRead, Sources: map[string]connector.Source{}}
	rt := t
	configured := func(key string) (string, bool) {
		v := got.first(key)
		return v, v != "" && v != defaults.first(key)
	}

	res.Sources[connector.SettingHost] = connector.SourceTarget
	if hn, ok := configured("hostname"); ok {
		rt.Host, rt.OriginalHost = hn, t.Host
		res.Sources[connector.SettingHost] = connector.SourceSSHConfig
	}
	if err := (connector.Target{Name: t.Name, Host: rt.Host}).Validate(); err != nil {
		return t, connector.Resolution{}, fmt.Errorf("HostName from the ssh configuration: %w", err)
	}

	res.Sources[connector.SettingPort] = sourceOf(t.Port != 0)
	if p, ok := configured("port"); ok && t.Port == 0 {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return t, connector.Resolution{}, fmt.Errorf("port %q from the ssh configuration is not valid", p)
		}
		rt.Port = n
		res.Sources[connector.SettingPort] = connector.SourceSSHConfig
	}

	res.Sources[connector.SettingUser] = sourceOf(t.User != "")
	if u := got.first("user"); t.User == "" && u != "" {
		set, ok := configured("user")
		if !ok && !hop {
			// The local user name is also OpenSSH's default: only a run
			// that marks an unset User tells the two apart.
			var note string
			if ok, note, err = r.userConfigured(ctx, t, u); err != nil {
				return t, connector.Resolution{}, err
			}
			if note != "" {
				res.Notes = append(res.Notes, note)
			}
		}
		if ok {
			rt.User = set
			res.Sources[connector.SettingUser] = connector.SourceSSHConfig
		}
	}

	if ct, ok := configured("connecttimeout"); ok && ct != "none" {
		secs, err := strconv.Atoi(ct)
		if err == nil && secs > 0 {
			d := time.Duration(secs) * time.Second
			limit := t.Timeouts.WithDefaults().Connect
			if d < limit {
				rt.Timeouts.Connect = d
			}
			res.Sources[connector.SettingConnectTimeout] = connector.SourceSSHConfig
		}
	}

	r.identities(&rt, got, defaults, &res)
	if err := r.proxies(ctx, t, &rt, got, &res, depth); err != nil {
		return t, connector.Resolution{}, err
	}
	return rt, res, nil
}

// identities fills the identity settings that the configuration sets.
// OpenSSH adds its default identity files only when none is configured,
// so a list that differs from the comparison run's is the configured one.
func (r *Resolver) identities(rt *connector.Target, got, defaults settings, res *connector.Resolution) {
	tk := r.tokens(*rt, got)
	files := got.all("identityfile")
	source := connector.SourceSSHConfig
	if slices.Equal(files, defaults.all("identityfile")) {
		// None configured: OpenSSH's own default files, in its order,
		// as this version of ssh lists them.
		source, rt.DefaultIdentityFiles = connector.SourceDefault, true
	}
	for _, f := range files {
		if f == connector.NoProxy {
			continue
		}
		p, err := expandPath(f, tk, r.opts.LookupEnv)
		if err != nil {
			res.Notes = append(res.Notes, "IdentityFile ignored: "+err.Error())
			continue
		}
		rt.IdentityFiles = append(rt.IdentityFiles, p)
	}
	if len(rt.IdentityFiles) > 0 {
		res.Sources[connector.SettingIdentityFile] = source
	} else {
		rt.DefaultIdentityFiles = false
	}
	if got.first("identitiesonly") == "yes" && defaults.first("identitiesonly") != "yes" {
		rt.IdentitiesOnly = true
	}
	if a := got.first("identityagent"); a != "" && a != defaults.first("identityagent") {
		agent, err := r.agentSocket(a, tk)
		if err != nil {
			res.Notes = append(res.Notes, "IdentityAgent ignored: "+err.Error())
			return
		}
		rt.IdentityAgent = agent
		res.Sources[connector.SettingIdentityAgent] = connector.SourceSSHConfig
	}
}

// agentSocket reads an IdentityAgent value: "none", "SSH_AUTH_SOCK" (the
// variable, the default), "$NAME" (another variable holding the socket)
// or a path.
func (r *Resolver) agentSocket(v string, tk tokens) (string, error) {
	switch {
	case v == connector.NoProxy:
		return connector.NoProxy, nil
	case v == "SSH_AUTH_SOCK":
		return "", nil
	case strings.HasPrefix(v, "$") && !strings.HasPrefix(v, "${"):
		name := v[1:]
		s, ok := r.opts.LookupEnv(name)
		if !ok || s == "" {
			return "", fmt.Errorf("environment variable %s is not set", name)
		}
		return s, nil
	}
	return expandPath(v, tk, r.opts.LookupEnv)
}

// proxies fills the jump hosts or the proxy command. A proxy command the
// target file states wins over everything in the configuration; then
// whichever of ProxyJump and ProxyCommand ssh kept.
func (r *Resolver) proxies(ctx context.Context, t connector.Target, rt *connector.Target, got settings, res *connector.Resolution, depth int) error {
	if c := strings.TrimSpace(t.ProxyCommand); c != "" && c != connector.NoProxy {
		res.Sources[connector.SettingProxyCommand] = connector.SourceTarget
		return nil
	}
	if pj := got.first("proxyjump"); pj != "" && pj != connector.NoProxy {
		jumps, err := r.jumps(ctx, pj, depth)
		if err != nil {
			return err
		}
		rt.Jumps = jumps
		res.Sources[connector.SettingProxyJump] = connector.SourceSSHConfig
		if strings.TrimSpace(t.ProxyJump) != "" {
			res.Sources[connector.SettingProxyJump] = connector.SourceTarget
		}
		return nil
	}
	if pc := got.first("proxycommand"); pc != "" && pc != connector.NoProxy && strings.TrimSpace(t.ProxyJump) == "" {
		rt.ProxyCommand = pc
		res.Sources[connector.SettingProxyCommand] = connector.SourceSSHConfig
	}
	return nil
}

// jumps resolves a jump host list as ssh does: the last host is reached
// through the ones before it, given to its own resolution as -J, and the
// first is resolved with its own configuration, which may give it a
// proxy of its own. Each hop gets the settings of its own Host blocks.
func (r *Resolver) jumps(ctx context.Context, list string, depth int) ([]connector.Hop, error) {
	hops, err := connector.ParseProxyJump(list)
	if err != nil {
		return nil, &connector.SSHConfigError{Host: list, ExitStatus: -1, Err: err}
	}
	if len(hops) == 0 {
		return nil, nil
	}
	last := hops[len(hops)-1]
	before := make([]string, 0, len(hops)-1)
	for _, h := range hops[:len(hops)-1] {
		before = append(before, h.Name)
	}
	ht := connector.Target{
		Name: "jump host " + last.Name, Host: last.Host, Port: last.Port, User: last.User,
		SSHConfig: true, ProxyJump: strings.Join(before, ","),
	}
	resolved, hres, err := r.resolve(ctx, ht, depth+1, true)
	if err != nil {
		return nil, err
	}
	hop := connector.Hop{
		Name: last.Name, Host: resolved.Host, Port: resolved.Port, User: resolved.User,
		IdentityFiles: resolved.IdentityFiles, DefaultIdentityFiles: resolved.DefaultIdentityFiles,
		IdentityAgent: resolved.IdentityAgent, IdentitiesOnly: resolved.IdentitiesOnly,
		ProxyCommand: resolved.ProxyCommand,
	}
	if _, ok := hres.Sources[connector.SettingConnectTimeout]; ok {
		hop.ConnectTimeout = resolved.Timeouts.Connect
	}
	out := append(slices.Clone(resolved.Jumps), hop)
	if len(out) > connector.MaxJumps {
		return nil, &connector.SSHConfigError{Host: list, ExitStatus: -1,
			Err: fmt.Errorf("the route has %d jump hosts; at most %d are allowed", len(out), connector.MaxJumps)}
	}
	return out, nil
}

// tokens returns the token values for a target being resolved.
func (r *Resolver) tokens(rt connector.Target, got settings) tokens {
	r.localOnce.Do(func() {
		r.local.uid = os.Getuid()
		if u, err := user.Current(); err == nil {
			r.local.localUser, r.local.home = u.Username, u.HomeDir
		}
		if r.local.home == "" {
			r.local.home, _ = os.UserHomeDir()
		}
		r.local.localHost, _ = os.Hostname()
	})
	tk := r.local
	tk.host = strings.ToLower(rt.Host)
	tk.original = rt.Host
	if rt.OriginalHost != "" {
		tk.original = rt.OriginalHost
	}
	tk.port = rt.Port
	if tk.port == 0 {
		tk.port = connector.DefaultPort
	}
	tk.user = rt.Login()
	tk.jump = got.first("proxyjump")
	return tk
}

// run runs the ssh client with args and returns its standard output and
// the first stderrMax bytes of its standard error.
func (r *Resolver) run(parent context.Context, host string, args []string, stderrMax int) ([]byte, []byte, error) {
	ctx, cancel := context.WithTimeout(parent, r.opts.Timeout)
	defer cancel()
	// The program is the ssh client; the arguments are fixed options, the
	// target's own settings and its host after "--".
	cmd := exec.CommandContext(ctx, r.opts.Program, args...) //nolint:gosec // see above
	connector.DetachCommand(cmd)
	cmd.Cancel = func() error { return connector.KillCommand(cmd) }
	cmd.WaitDelay = time.Second
	stdout := &capped{max: maxOutput}
	stderr := &capped{max: stderrMax}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := cmd.Run()
	if parent.Err() != nil {
		return nil, nil, context.Cause(parent)
	}
	if ctx.Err() != nil {
		return nil, nil, &connector.SSHConfigError{Host: host, ExitStatus: -1,
			Err: fmt.Errorf("no answer within %s (a Match exec command that does not finish?)", r.opts.Timeout)}
	}
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		return nil, nil, &connector.SSHConfigError{Host: host, ExitStatus: exit.ExitCode(), Stderr: diagnostic(stderr.Bytes())}
	case err != nil:
		return nil, nil, &connector.SSHConfigError{Host: host, ExitStatus: -1, Err: err}
	case stdout.over:
		return nil, nil, &connector.SSHConfigError{Host: host, ExitStatus: -1, Err: errors.New("ssh -G printed more than expected")}
	}
	return stdout.Bytes(), stderr.Bytes(), nil
}

// noise is a line ssh writes to standard error whenever its input is not a
// terminal; it says nothing about the configuration.
const noise = "Pseudo-terminal will not be allocated because stdin is not a terminal."

func diagnostic(b []byte) string {
	var keep [][]byte
	for _, line := range bytes.Split(b, []byte("\n")) {
		// Debug lines are for this package only: they can quote the
		// configuration.
		if s := bytes.TrimSpace(line); len(s) > 0 && string(s) != noise && !bytes.HasPrefix(s, []byte("debug")) {
			keep = append(keep, s)
		}
	}
	return connector.EscapeDiagnostic(bytes.Join(keep, []byte("\n")))
}

// capped is a buffer that keeps at most max bytes and remembers whether
// more came.
//
// The buffer is a field, not embedded: an embedded bytes.Buffer would
// lend capped its ReadFrom, which io.Copy prefers to Write, and the cap
// would never apply.
type capped struct {
	buf  bytes.Buffer
	max  int
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); room < len(p) {
		c.over = true
		if room > 0 {
			c.buf.Write(p[:room])
		}
		return len(p), nil
	}
	return c.buf.Write(p)
}

// Bytes returns what was kept.
func (c *capped) Bytes() []byte { return c.buf.Bytes() }

// settings is ssh -G's output: lower-case keywords, each with its values
// in the order printed (identityfile appears once per file).
type settings map[string][]string

// parse reads ssh -G's output: one "keyword value" pair per line.
func parse(out []byte) settings {
	s := settings{}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimRight(line, "\r")
		key, value, ok := strings.Cut(line, " ")
		if !ok || key == "" || strings.ToLower(key) != key {
			continue
		}
		s[key] = append(s[key], value)
	}
	return s
}

func (s settings) first(key string) string {
	if v := s[key]; len(v) > 0 {
		return v[0]
	}
	return ""
}

func (s settings) all(key string) []string { return s[key] }
