// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package targets

import (
	"slices"
	"time"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/files"
)

// The document identity of a target file.
const (
	// Group is the API group whose documents are Lemano's.
	Group = "lemano.dev"
	// APIVersion is the only version of the target format.
	APIVersion = Group + "/v1alpha1"
	// Kind is the kind of a target document.
	Kind = "Target"
)

// ConnectorSSH is the connector type of a target reached over SSH, the
// only one.
const ConnectorSSH = "ssh"

// The values of spec.connector.privilege: what a pass runs as.
const (
	// PrivilegeRoot: the pass runs as root through sudo -n, falling back
	// to the login user when sudo is refused. What it then cannot read
	// makes the pass partial. The default.
	PrivilegeRoot = "root"
	// PrivilegeUser: the target is run without sudo on purpose. The pass
	// runs as the login user and never tries sudo; what it cannot read
	// for lack of privilege is recorded as skipped (needs root).
	PrivilegeUser = "user"
)

// Target is one server, as a target file declares it. Defaults are
// applied: Port, User, Credential and the timeouts are never empty.
type Target struct {
	// Name is metadata.name, unique across all loaded files.
	Name string
	// Labels is metadata.labels as written in the file. The labels derived
	// from discovered facts are not here; see [DerivedLabels].
	Labels map[string]string
	// Connector is spec.connector.
	Connector Connector
	// Discovery is spec.discovery, with its defaults.
	Discovery Discovery
	// File and Line say where the document is, for messages.
	File string
	Line int
}

// Connector is a target's spec.connector.
type Connector struct {
	// Type is how to connect: [ConnectorSSH].
	Type string
	// Host is a host name or an IP address, exactly as written.
	Host string
	// Port is the SSH port, 22 when the file does not say.
	Port int
	// User is the login, [connector.DefaultUser] when the file does not
	// say.
	User string
	// Credential is a credential reference (see [connector.ParseCredential]),
	// "agent" when the file does not say. A relative file: path has been
	// made absolute against the directory of the declaring file.
	Credential string
	// Timeouts are the target's limits, each defaulted.
	Timeouts connector.Timeouts
	// Privilege is what a pass runs as: [PrivilegeRoot] (the default) or
	// [PrivilegeUser].
	Privilege string
	// SSHConfig is spec.connector.sshConfig: whether the settings the file
	// leaves out are read from the user's ssh configuration. True when the
	// file does not say.
	SSHConfig bool
	// Password and SudoPassword are references to the login password and
	// to the password sudo asks for (see [connector.ParseSecretRef]),
	// never passwords; empty when the file does not say. A relative
	// file: path has been made absolute against the declaring file's
	// directory.
	Password     string
	SudoPassword string
	// ReferenceDir is the declaring file's directory, for a credential
	// helper to read the relative paths of its references against.
	ReferenceDir string
	// ProxyJump is spec.connector.proxyJump as written (OpenSSH's
	// [user@]host[:port] list, or "none"); empty when the file does not
	// say. [ParseProxyJump] splits it.
	ProxyJump string
	// ProxyCommand is spec.connector.proxyCommand as written; empty when
	// the file does not say. It runs on the operator's machine.
	ProxyCommand string
	// HostKey is spec.connector.hostKey as written, one entry per key
	// (see [connector.ParseHostKeys]); empty when the file does not say.
	HostKey []string
	// Defaulted names the settings the file leaves out ([SettingPort],
	// [SettingUser], [SettingCredential]): Port, User and Credential then
	// hold Lemano's default, which the user's ssh configuration may
	// replace.
	Defaulted []string
}

// The settings [Connector.Defaulted] names.
const (
	SettingPort       = "port"
	SettingUser       = "user"
	SettingCredential = "credential"
)

// IsDefaulted reports whether the file leaves setting out.
func (c Connector) IsDefaulted(setting string) bool {
	return slices.Contains(c.Defaulted, setting)
}

// The bounds of spec.discovery.interval.
const (
	// DefaultInterval is how often a pass is expected when the file does
	// not say. A pass over SSH costs seconds, so an hour keeps the history
	// fine-grained without load.
	DefaultInterval = time.Hour
	// MinInterval is the shortest interval accepted.
	MinInterval = time.Minute
	// MaxInterval is the longest interval accepted: a year. It keeps
	// "two intervals" far from overflowing a duration.
	MaxInterval = 8760 * time.Hour
)

// The bounds of spec.discovery.packageCheckInterval.
const (
	// DefaultPackageCheckInterval is how often the package manager's full
	// check runs when the file does not say: it reads every package file,
	// and catches the one change the metadata comparison of the other
	// passes misses, a file changed with its times set back on purpose.
	DefaultPackageCheckInterval = 24 * time.Hour
	// MinPackageCheckInterval is the shortest interval accepted.
	MinPackageCheckInterval = time.Hour
	// MaxPackageCheckInterval is the longest interval accepted.
	MaxPackageCheckInterval = 8760 * time.Hour
)

// AcceptNotRead is an entry of spec.discovery.acceptNotRead.
type AcceptNotRead struct {
	// Reason is one of discovery.AcceptableReasons.
	Reason string
	// Paths are matched like ExcludePaths.
	Paths []string
}

// Discovery is a target's spec.discovery: what to read beyond the
// defaults.
type Discovery struct {
	// Interval is how often a pass is expected: [DefaultInterval] when the
	// file does not say. Blind windows are measured against it.
	Interval time.Duration
	// PackageCheckInterval is how often the package manager's full check
	// runs: [DefaultPackageCheckInterval] when the file does not say.
	PackageCheckInterval time.Duration
	// IncludePaths are extra files or directories to read.
	IncludePaths []string
	// ExcludePaths are files or directories, or patterns, not to read.
	ExcludePaths []string
	// ContentExcludePaths are files or directories, or patterns, that are
	// read but whose content is never stored: they keep their metadata
	// and a keyed hash only.
	ContentExcludePaths []string
	// AcceptNotRead are the gaps the target accepts: what a pass did not
	// read, for a reason and paths, that does not make the pass partial.
	AcceptNotRead []AcceptNotRead
	// ContentLimit is the largest file whose content is stored, in bytes;
	// [files.DefaultContentLimit] when the file does not say.
	ContentLimit int64
	// AddedFileLimit is the largest file the target adds (IncludePaths,
	// UserFiles) whose content is stored, in bytes;
	// [files.DefaultAddedFileLimit] when the file does not say.
	AddedFileLimit int64
	// AddedFileCount is the largest number of files the target adds to a
	// pass; [files.DefaultAddedFileCount] when the file does not say.
	AddedFileCount int
	// UserFiles are the users' own files the target reads.
	UserFiles UserFiles
}

// UserFiles names users whose own files are read: those of the preset
// unless it is turned off, and the paths given, relative to each user's
// home.
type UserFiles struct {
	// Users are the users, by name.
	Users []string
	// NoPreset leaves out [files.UserFilesPreset].
	NoPreset bool
	// Paths are files, folders or patterns relative to each user's home.
	Paths []string
}

// RelativePaths returns the paths read in each named user's home: the
// preset unless it is off, then the target's own paths. Without users,
// none.
func (u UserFiles) RelativePaths() []string {
	if len(u.Users) == 0 {
		return nil
	}
	var out []string
	if !u.NoPreset {
		out = append(out, files.UserFilesPreset...)
	}
	for _, p := range u.Paths {
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// ToConnector returns what the connector package needs to reach the
// target. The credential stays a reference; nothing here reads a key. The
// settings the file leaves out stay empty, so the user's ssh
// configuration can set them; the connector applies the same defaults to
// what is left.
func (t Target) ToConnector() connector.Target {
	c := connector.Target{
		Name:       t.Name,
		Host:       t.Connector.Host,
		Port:       t.Connector.Port,
		User:       t.Connector.User,
		Credential: t.Connector.Credential,
		Timeouts:   t.Connector.Timeouts,
		SSHConfig:  t.Connector.SSHConfig,

		Password:     t.Connector.Password,
		SudoPassword: t.Connector.SudoPassword,
		ReferenceDir: t.Connector.ReferenceDir,

		ProxyJump:    t.Connector.ProxyJump,
		ProxyCommand: t.Connector.ProxyCommand,
		HostKeys:     slices.Clone(t.Connector.HostKey),
	}
	if t.Connector.IsDefaulted(SettingPort) {
		c.Port = 0
	}
	if t.Connector.IsDefaulted(SettingUser) {
		c.User = ""
	}
	if t.Connector.IsDefaulted(SettingCredential) {
		c.Credential = ""
	}
	return c
}
