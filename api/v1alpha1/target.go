// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package v1alpha1

import "time"

// The identity of the objects this package defines.
const (
	// Group is Lemano's API group.
	Group = "lemano.dev"
	// Version is this package's version.
	Version = "v1alpha1"
	// APIVersion is the value of the apiVersion field.
	APIVersion = Group + "/" + Version
	// KindTarget is the kind of a [Target].
	KindTarget = "Target"
	// KindTargetList is the kind of a [TargetList].
	KindTargetList = "TargetList"
)

// TypeMeta names the type of an object, as its apiVersion and kind.
type TypeMeta struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
}

// ObjectMeta is the metadata of an object.
type ObjectMeta struct {
	// Name is unique among objects of the same kind.
	Name string `json:"name"`
	// Labels are the labels the object's file declares.
	Labels map[string]string `json:"labels,omitempty"`
}

// Target is one server, as its target file declares it, with what the
// engine has learned about it in Status.
type Target struct {
	TypeMeta
	Metadata ObjectMeta    `json:"metadata"`
	Spec     TargetSpec    `json:"spec"`
	Status   *TargetStatus `json:"status,omitempty"`
}

// TargetSpec is how to reach a target, and what to read on it.
type TargetSpec struct {
	Connector ConnectorSpec `json:"connector"`
	// Discovery is nil in the copies of targets stored before it existed.
	Discovery *DiscoverySpec `json:"discovery,omitempty"`
}

// DiscoverySpec is a target's spec.discovery, with defaults applied.
type DiscoverySpec struct {
	// Interval is how often a pass is expected, as a Go duration such as
	// "1h0m0s". Blind windows are measured against it. Empty in the copies
	// of targets stored before it existed, which means one hour.
	Interval string `json:"interval,omitempty"`
	// PackageCheckInterval is how often the package manager's full check
	// runs, as a Go duration. Empty in the copies of targets stored
	// before it existed, which means 24 hours.
	PackageCheckInterval string `json:"packageCheckInterval,omitempty"`
	// IncludePaths are files or directories read beyond the defaults.
	IncludePaths []string `json:"includePaths,omitempty"`
	// ExcludePaths are files or directories, or patterns, not read.
	ExcludePaths []string `json:"excludePaths,omitempty"`
	// ContentExcludePaths are files or directories, or patterns, read
	// without storing their content.
	ContentExcludePaths []string `json:"contentExcludePaths,omitempty"`
	// AcceptNotRead are the gaps the target accepts: what a pass did not
	// read, by reason and paths, that does not make the pass partial.
	AcceptNotRead []AcceptNotRead `json:"acceptNotRead,omitempty"`
	// ContentLimit is the largest file whose content is stored, in bytes.
	ContentLimit int64 `json:"contentLimit"`
	// AddedFileLimit is the largest file added by IncludePaths or
	// UserFiles whose content is stored, in bytes. Zero in the copies of
	// targets stored before it existed.
	AddedFileLimit int64 `json:"addedFileLimit,omitempty"`
	// AddedFileCount is the largest number of files IncludePaths and
	// UserFiles add to a pass. Zero in the copies of targets stored
	// before it existed.
	AddedFileCount int `json:"addedFileCount,omitempty"`
	// UserFiles are the users' own files read.
	UserFiles *UserFiles `json:"userFiles,omitempty"`
}

// UserFiles names users whose own files are read: the preset's unless
// Preset is false, and Paths, relative to each user's home.
type UserFiles struct {
	Users  []string `json:"users"`
	Preset bool     `json:"preset"`
	Paths  []string `json:"paths,omitempty"`
}

// AcceptNotRead is an entry of a target's acceptNotRead: errors of the
// reason whose path is covered by one of the paths are accepted.
type AcceptNotRead struct {
	Reason string   `json:"reason"`
	Paths  []string `json:"paths"`
}

// ConnectorSpec is a target's spec.connector, with defaults applied.
type ConnectorSpec struct {
	// Type is how to connect; "ssh" is the only type.
	Type string `json:"type"`
	// Host is a host name or IP address.
	Host string `json:"host"`
	// Port is the SSH port.
	Port int `json:"port"`
	// User is the login.
	User string `json:"user"`
	// Credential is a reference to the credential (agent, file:<path>,
	// env:<NAME>, secret://<path>), never a secret value.
	Credential string `json:"credential"`
	// Timeouts bounds the connection, each command and the whole pass.
	Timeouts Timeouts `json:"timeouts"`
	// Privilege is what a pass runs as: PrivilegeRoot or PrivilegeUser.
	// Empty in the copies of targets stored before it existed, which
	// means PrivilegeRoot.
	Privilege string `json:"privilege,omitempty"`
	// SSHConfig is false when the target file turns off reading the
	// user's ssh configuration; nil means true.
	SSHConfig *bool `json:"sshConfig,omitempty"`
	// Password and SudoPassword are the kinds of the target file's
	// password references (env, file, secret, prompt, or the scheme of a
	// credential helper): never the reference's variable or path, never a
	// password.
	Password     string `json:"password,omitempty"`
	SudoPassword string `json:"sudoPassword,omitempty"`
	// Defaulted names the settings the target file leaves out (port,
	// user, credential): their values above are Lemano's defaults, which
	// the user's ssh configuration may replace (see the status's
	// connection). Empty in the copies of targets stored before it
	// existed, which means every setting was stated.
	Defaulted []string `json:"defaulted,omitempty"`
	// ProxyJump is the target file's jump host list, in OpenSSH's
	// ProxyJump syntax; empty when the file names none.
	ProxyJump string `json:"proxyJump,omitempty"`
	// ProxyCommand is true when the target file names a proxy command.
	// The command itself is not part of this form, so a stored copy never
	// holds it: a command line can carry a secret.
	ProxyCommand bool `json:"proxyCommand,omitempty"`
	// ProxyCommandLine is the target file's proxy command, carried in
	// memory from a loaded file to the connector and never encoded.
	ProxyCommandLine string `json:"-"`
	// HostKey lists the host keys the target file says the target must
	// present, as written there: public key lines or SHA256 fingerprints.
	// Empty when the file names none.
	HostKey []string `json:"hostKey,omitempty"`
}

// The states of [Connection.SSHConfig].
const (
	// SSHConfigRead: the settings were resolved with the local ssh client.
	SSHConfigRead = "read"
	// SSHConfigOff: reading the ssh configuration is turned off.
	SSHConfigOff = "off"
	// SSHConfigUnavailable: the local ssh client is missing or cannot
	// print its configuration; the target file's settings were used.
	SSHConfigUnavailable = "unavailable"
)

// The values of [Connection.Sources].
const (
	SourceTarget    = "target"
	SourceSSHConfig = "sshConfig"
	SourceDefault   = "default"
)

// Connection is how a target is reached: the settings in effect once the
// user's ssh configuration is applied, and where each came from. It never
// holds a proxy command, only whether there is one.
type Connection struct {
	// SSHConfig says whether the ssh configuration was read: read, off or
	// unavailable.
	SSHConfig string `json:"sshConfig"`
	// SSHConfigReason says why it was not read.
	SSHConfigReason string `json:"sshConfigReason,omitempty"`
	// Host is the host name or address connected to, after any HostName
	// from the ssh configuration; host keys are pinned under it.
	Host string `json:"host"`
	Port int    `json:"port"`
	User string `json:"user"`
	// IdentityFiles are the key files from the ssh configuration, tried
	// after the target's credential.
	IdentityFiles  []string `json:"identityFiles,omitempty"`
	IdentitiesOnly bool     `json:"identitiesOnly,omitempty"`
	// IdentityAgent is the agent socket the ssh configuration names, or
	// "none".
	IdentityAgent string `json:"identityAgent,omitempty"`
	// Jumps are the jump hosts gone through, in order, as user@host:port.
	Jumps []string `json:"jumps,omitempty"`
	// ProxyCommand is set when the connection goes through a proxy
	// command.
	ProxyCommand bool `json:"proxyCommand,omitempty"`
	// ConnectTimeout is the connect timeout in effect, as a Go duration.
	ConnectTimeout string `json:"connectTimeout,omitempty"`
	// Password is the kind of the password reference (env, file, secret,
	// prompt, or the scheme of a credential helper) when the login used
	// the password; SudoPassword the same when a script ran under sudo with
	// the sudo password.
	Password     string `json:"password,omitempty"`
	SudoPassword string `json:"sudoPassword,omitempty"`
	// Sources says where each setting came from: target (the target
	// file), sshConfig or default. Keys: host, port, user, identityFile,
	// identityAgent, proxyJump, proxyCommand, connectTimeout.
	Sources map[string]string `json:"sources,omitempty"`
	// Notes are parts of the ssh configuration that were ignored, and
	// why.
	Notes []string `json:"notes,omitempty"`
}

// The values of a connector's privilege.
const (
	// PrivilegeRoot: the pass runs as root through sudo -n, falling back
	// to the login user when sudo is refused; what it then cannot read
	// makes the pass partial. The default.
	PrivilegeRoot = "root"
	// PrivilegeUser: the target is run without sudo on purpose. The pass
	// runs as the login user, and what it cannot read for lack of
	// privilege is skipped because it needs root: listed as expected,
	// never partial.
	PrivilegeUser = "user"
)

// Timeouts are durations written as Go durations, for example "10s".
type Timeouts struct {
	Connect string `json:"connect"`
	Command string `json:"command"`
	Pass    string `json:"pass"`
}

// TargetStatus is what the engine has recorded about a target.
type TargetStatus struct {
	// TargetUID names the target's current life: set at its first
	// discovery and replaced when a new machine identity is confirmed. It
	// is the targetUid of the generations written since.
	TargetUID string `json:"targetUid,omitempty"`
	// Identity is the target's identity, once a pass has seen it.
	Identity *Identity `json:"identity,omitempty"`
	// DerivedLabels are the labels derived from the latest facts (os,
	// os.version, family, arch). Selectors match them as well as the
	// declared labels.
	DerivedLabels map[string]string `json:"derivedLabels,omitempty"`
	// Facts are the facts recorded by the latest generation.
	Facts *Facts `json:"facts,omitempty"`
	// LastPass is the most recent discovery pass.
	LastPass *PassSummary `json:"lastPass,omitempty"`
	// Schedule says how often a pass is expected and when the next one is
	// due.
	Schedule *Schedule `json:"schedule,omitempty"`
	// LatestGeneration is the newest generation.
	LatestGeneration *GenerationRef `json:"latestGeneration,omitempty"`
	// Coverage says which kinds the latest generation read, which failed,
	// which were skipped because they need root, which are not supported
	// on the host, and how many objects it holds.
	Coverage *Coverage `json:"coverage,omitempty"`
	// Baseline is the target's baseline, if one was set, and how the
	// latest generation compares with it.
	Baseline *BaselineStatus `json:"baseline,omitempty"`
	// Connection is how the latest discover reached the target.
	Connection *Connection `json:"connection,omitempty"`
	// Conditions are the target's conditions, such as IdentityChanged.
	Conditions []Condition `json:"conditions"`
	// ObjectConditions counts the objects of the latest generation that
	// have a condition their kind declares. Set when one target is asked
	// for, not in a list.
	ObjectConditions []ObjectConditionCount `json:"objectConditions,omitempty"`
}

// Schedule is when passes are expected on a target. Lemano has no daemon:
// the schedule only says when something else (a systemd timer, cron, or
// the Ansible callback) should have run a pass, so that a pass that did
// not happen shows.
type Schedule struct {
	// Interval is the target's spec.discovery.interval, as a Go duration.
	Interval string `json:"interval"`
	// NextPassDue is one interval after the start of the latest pass,
	// whatever its result; absent before the first pass.
	NextPassDue *time.Time `json:"nextPassDue,omitempty"`
	// Overdue is set when NextPassDue is in the past.
	Overdue bool `json:"overdue,omitempty"`
}

// Identity is how the engine recognises a target: the application-specific
// ID of its machine ID, and the fingerprint of its host key.
type Identity struct {
	MachineAppID  string `json:"machineAppId,omitempty"`
	HostKeySHA256 string `json:"hostKeySha256,omitempty"`
}

// Facts describe a target as a generation records them. Volatile facts
// (boot ID, uptime) are kept with each pass instead.
type Facts struct {
	MachineAppID  string  `json:"machineAppId,omitempty"`
	HostKeySHA256 string  `json:"hostKeySha256,omitempty"`
	Hostname      string  `json:"hostname,omitempty"`
	OS            *OS     `json:"os,omitempty"`
	Family        string  `json:"family,omitempty"`
	Arch          string  `json:"arch,omitempty"`
	Kernel        *Kernel `json:"kernel,omitempty"`
	// Virtualization names the virtualization or container technology,
	// as systemd-detect-virt does; "none" on bare metal.
	Virtualization string `json:"virtualization,omitempty"`
	CPUs           *int64 `json:"cpus,omitempty"`
	MemoryBytes    *int64 `json:"memoryBytes,omitempty"`
	SSH            *SSH   `json:"ssh,omitempty"`
}

// SSH holds facts from sshd's effective configuration.
type SSH struct {
	// PermitRootLogin is sshd's PermitRootLogin setting, as sshd -T
	// prints it.
	PermitRootLogin string `json:"permitRootLogin,omitempty"`
	// Effective holds every setting sshd -T reports, by lower-case
	// keyword, with its values in the order sshd printed them. A setting
	// that holds a command or free text is recorded as the keyed hash of
	// its value ("hmac-sha256:..."), or "none"; a subsystem keeps its name
	// before the keyed hash of its command.
	Effective map[string][]string `json:"effective,omitempty"`
}

// Coverage is what a generation read: the kinds read, failed, skipped
// because they need root and not supported on the host, in reading order,
// and the number of objects of each kind.
type Coverage struct {
	KindsRead   []string `json:"kindsRead"`
	KindsFailed []string `json:"kindsFailed"`
	// KindsSkipped are the kinds skipped because they need root: on a
	// target whose privilege is user, every problem they reported is an
	// expected privilege gap and they read nothing. Their objects are absent from
	// the generation.
	KindsSkipped []string `json:"kindsSkipped,omitempty"`
	// KindsUnsupported are the kinds that cannot apply on the host at all
	// (Package on a host with neither dpkg nor rpm). They read nothing, are
	// no failure and leave the pass complete; their objects are absent
	// from the generation.
	KindsUnsupported []string `json:"kindsUnsupported,omitempty"`
	// SourcesNotRead are the files or directories that a kind that was
	// read could not read for lack of privilege. The objects read from
	// each before are kept unchanged and counted in Objects, not
	// recorded as removed.
	SourcesNotRead []SourceNotRead `json:"sourcesNotRead,omitempty"`
	Objects        map[string]int  `json:"objects"`
}

// SourceNotRead is a file or a directory a kind could not read, and the
// objects kept from an earlier generation in its place.
type SourceNotRead struct {
	Kind string `json:"kind"`
	// Source is the absolute path that could not be read.
	Source string `json:"source"`
	// PassID is the first pass that could not read it.
	PassID string `json:"passId"`
	// Kept is empty when each object is kept whole, KeptContent when
	// the file could be listed but not read: its record is the latest
	// pass's, except for the fields that describe its content, which are
	// the earlier record's; and KeptPackageCheck when the check against
	// the file's package did not finish.
	Kept string `json:"kept,omitempty"`
	// Objects are the identities ("Kind/identity") of the objects kept.
	Objects []string `json:"objects"`
}

// KeptContent is the Kept value of a file that was listed but not read:
// mode, owner and size are the latest pass's, the content fields (hashes,
// stored content) are kept from an earlier generation.
const KeptContent = "content"

// KeptPackageCheck is the Kept value of a package file whose check
// against its package (dpkg --verify, rpm -V) did not finish: whether it
// differs from its package is kept from an earlier generation, and so is
// the whole object when the pass did not list the file.
const KeptPackageCheck = "packageCheck"

// The states of a kind in a generation's coverage, as a [KindChange]
// names them.
const (
	// KindStateRead: the kind was read (possibly with errors on some of
	// its objects), or failed and kept the objects of the generation
	// before.
	KindStateRead = "read"
	// KindStateSkipped: the kind needs root and the target runs without.
	KindStateSkipped = "skipped"
	// KindStateUnsupported: the kind cannot apply on the host.
	KindStateUnsupported = "unsupported"
)

// KindStateText says a kind state in words, as the commands show it:
// "skipped (needs root)", "not supported on this host", "read".
func KindStateText(state string) string {
	switch state {
	case KindStateSkipped:
		return "skipped (needs root)"
	case KindStateUnsupported:
		return "not supported on this host"
	}
	return state
}

// OS is the operating system's identification from os-release.
type OS struct {
	ID        string   `json:"id"`
	IDLike    []string `json:"idLike"`
	VersionID string   `json:"versionId,omitempty"`
	// VersionCodename is os-release's VERSION_CODENAME, empty when the
	// distribution sets none.
	VersionCodename string `json:"versionCodename,omitempty"`
	PrettyName      string `json:"prettyName"`
}

// Kernel describes the running kernel and the installed ones.
type Kernel struct {
	Running   string   `json:"running"`
	Installed []string `json:"installed,omitempty"`
}

// Condition is one aspect of a target's state that needs attention, in
// the shape of Kubernetes conditions.
type Condition struct {
	// Type is the condition, for example IdentityChanged.
	Type string `json:"type"`
	// Status is "True" while the condition holds.
	Status string `json:"status"`
	// Reason is a one-word, CamelCase cause.
	Reason string `json:"reason"`
	// Message explains it for people.
	Message string `json:"message"`
	// LastTransitionTime is when the condition last changed.
	LastTransitionTime time.Time `json:"lastTransitionTime"`
}

// Condition types.
const (
	// ConditionIdentityChanged: the target's machine ID changed between
	// passes. No ordinary generation is written until the operator
	// confirms it with `lemano target confirm-identity`.
	ConditionIdentityChanged = "IdentityChanged"
	// ConditionHostKeyChanged: the target presented a host key other than
	// the pinned one, so the pass was refused. A reinstalled host, or a
	// connection that is being intercepted. It stays until the operator
	// pins the new key with `lemano target rekey`, or the target presents
	// the pinned key again.
	ConditionHostKeyChanged = "HostKeyChanged"
	// ConditionUnfinishedTrial: a pass found the folder of a revert's
	// trial on the host with nothing left to finish it (no timer, as after
	// a reboot during the window). It stays until a pass no longer finds
	// it: `lemano target end-trial` undoes or keeps the trial.
	ConditionUnfinishedTrial = "UnfinishedTrial"
)

// EndTrialRequest finishes a trial a pass found unfinished on a target:
// Undo puts back the files it saved, Keep keeps the current files; either
// removes its folder. ID names the trial when the target has several.
type EndTrialRequest struct {
	Filename string `json:"filename,omitempty"`
	Name     string `json:"name"`
	ID       string `json:"id,omitempty"`
	Undo     bool   `json:"undo,omitempty"`
	Keep     bool   `json:"keep,omitempty"`
}

// EndTrialResponse is what the host answered, and the pass after it.
type EndTrialResponse struct {
	Target string `json:"target"`
	ID     string `json:"id"`
	// Action is "undo" or "keep"; Result applied, skipped or failed, with
	// the host's reason.
	Action string `json:"action"`
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
	// Generation is the generation that records the trial's outcome, when
	// the trial is in the target's history.
	Generation *int64 `json:"generation,omitempty"`
	// After is the pass run once the trial is finished.
	After *DiscoverResult `json:"after,omitempty"`
}

// PassSummary is the short form of a pass, shown with a target.
type PassSummary struct {
	ID        string     `json:"id"`
	StartedAt time.Time  `json:"startedAt"`
	Result    PassResult `json:"result"`
	// Privilege is root or user; empty when the script never ran.
	Privilege string `json:"privilege,omitempty"`
	// Errors lists what the pass could not read, expected privilege gaps
	// included, so that no gap is silent.
	Errors []PassError `json:"errors,omitempty"`
}

// GenerationRef names one generation.
type GenerationRef struct {
	Seq       int64     `json:"seq"`
	TargetUID string    `json:"targetUid"`
	Hash      string    `json:"hash"`
	CreatedAt time.Time `json:"createdAt"`
}

// TargetList is a list of targets.
type TargetList struct {
	TypeMeta
	Items []Target `json:"items"`
}

// GetTargetsRequest lists the targets the store knows.
type GetTargetsRequest struct {
	// Selector, if not empty, keeps only the targets whose declared and
	// derived labels match it ("key=value,key2=value2").
	Selector string `json:"selector,omitempty"`
}

// GetTargetRequest asks for one target.
type GetTargetRequest struct {
	Name string `json:"name"`
}
