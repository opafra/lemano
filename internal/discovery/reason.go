// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"slices"
	"strings"

	"github.com/opafra/lemano/internal/files"
)

// The reasons a pass did not read something. Each is derived from the
// fixed message the host or the engine gives, so the records of the host
// script stay as they are and every reader sees the same name.
const (
	// ReasonUnsafeFolder: the file is in a folder that users other than
	// the one who would read it can change, so reading it could follow a
	// link swapped in after the check.
	ReasonUnsafeFolder = "unsafeFolder"
	// ReasonPermissionDenied: the account the pass ran as may not read
	// it.
	ReasonPermissionDenied = "permissionDenied"
	// ReasonVanished: it was listed and no longer exists when read. A
	// race between listing and reading, not a gap.
	ReasonVanished = "vanished"
	// ReasonHostKernel: a kernel parameter of the host, outside the user
	// namespace the pass runs in. Not a gap.
	ReasonHostKernel = "hostKernel"
	// ReasonNotRegular: it is a symbolic link or a special file, which
	// are not read.
	ReasonNotRegular = "notRegular"
	// ReasonInvalidPath: the path is empty or not a valid name.
	ReasonInvalidPath = "invalidPath"
	// ReasonUnreadable: the read began and failed or ran out of time.
	ReasonUnreadable = "unreadable"
	// ReasonChanged: the content changed between the two scripts of a
	// pass, or never arrived.
	ReasonChanged = "contentChanged"
	// ReasonPassTimeLimit: the pass ran out of its time limit before it
	// was read.
	ReasonPassTimeLimit = "passTimeLimit"
	// ReasonStepFailed: a step stopped, failed or ran out of time, or a
	// tool it needs failed or is missing.
	ReasonStepFailed = "stepFailed"
	// ReasonStream: a problem with the record stream or the script.
	ReasonStream = "stream"
	// ReasonConnection: a problem with the connection.
	ReasonConnection = "connection"
	// ReasonCredentials: the file holds credentials by its name or its
	// content, which are never read or kept. Not a gap.
	ReasonCredentials = "credentials"
	// ReasonOverLimit: a file the target adds is larger than its limit,
	// or past the number of files the target may add. Not a gap: the
	// target sets the limits.
	ReasonOverLimit = "overLimit"
	// ReasonNoSuchUser: a user the target's userFiles names does not
	// exist on the host. Not a gap: there is nothing to read.
	ReasonNoSuchUser = "noSuchUser"
	// ReasonOther: none of the above.
	ReasonOther = "other"
)

// AcceptableReasons are the reasons a target file may accept for a path:
// a gap about one path that an operator can judge. A failed step, a time
// limit and a stream error are never accepted.
var AcceptableReasons = []string{ReasonUnsafeFolder, ReasonPermissionDenied, ReasonNotRegular}

// Accept is an entry of a target's spec.discovery.acceptNotRead: errors
// of the reason whose scope is covered by one of the paths are accepted.
type Accept struct {
	Reason string
	// Paths are matched like excludePaths: absolute paths, patterns
	// within one path element, a folder covers everything below it.
	Paths []string
}

// MessagePassTimeLimit is what the engine records for a kind or a file
// the pass did not read before its time limit ran out.
const MessagePassTimeLimit = "not read: the pass time limit ran out"

// The fixed messages of the host script that name a reason.
const (
	messageNotRegular  = "not a regular file"
	messageVanished    = "no longer exists"
	messageInvalidPath = "not a valid path"
	messageNotReadFmt  = "not read: "
	// messageAsOwner: the file is in a folder its owner can change, and
	// the owner cannot read it.
	messageAsOwner = "not read: the user who can change its folder cannot read it"
	// messageNoFolder: the folder of the file does not exist when read.
	messageNoFolder = "not read: the folder does not exist"
	// messageCredentialName: the host did not read a file that holds
	// credentials by its name.
	messageCredentialName = "not read: a file that holds credentials" //nolint:gosec // G101: a message, not a credential
	// MessageCredentialContent: the engine kept nothing of a content that
	// holds credentials.
	MessageCredentialContent = "not kept: the content holds credentials" //nolint:gosec // G101: as above
	// MessageNoSuchUser: a user userFiles names is not on the host.
	MessageNoSuchUser = "not read: no such user on the host"
	// MessageOverLimit starts the messages of the limits on added files.
	MessageOverLimit = "not kept: over the limit"
	// messageHostKernel: a kernel parameter of the host.
	messageHostKernel = "not readable in a user namespace: owned by the host kernel"
)

// unsafeFolderMessages are the messages of the host's folder rule (the
// fixed texts of lemano_folder_owner): no single account may open the
// file, because users who differ from the one who would read it can
// change a folder on its way. Each may be followed by ": " and the
// folder that failed the check. A "not read" message that is not listed
// here or above is not acceptable: it names no folder rule.
var unsafeFolderMessages = []string{
	"not read: a folder every user can change",
	"not read: a folder a group of users can change",
	"not read: folders of different users",
	"not read: a folder another user can change, and setpriv, which acts as that user, is not installed",
}

// FolderOf splits a "not read" message that names the folder that failed
// the host's folder rule ("not read: a folder every user can change:
// /etc/app") into the fixed text and the folder. A message without a
// folder (older generations, other reasons) is returned whole with an
// empty folder. The fixed texts hold no ": /", so the folder, an
// absolute path, starts at the first one.
func FolderOf(message string) (text, folder string) {
	if !strings.HasPrefix(message, messageNotReadFmt) {
		return message, ""
	}
	if i := strings.Index(message, ": /"); i >= 0 {
		return message[:i], message[i+2:]
	}
	return message, ""
}

// Classify sets the Reason of e from its kind, scope and message, and
// marks it Accepted when it is a race (vanished), a kernel parameter of
// the host (hostKernel), a file that holds credentials (credentials), a
// limit the target sets (overLimit), a user userFiles names that the host
// lacks (noSuchUser), or when one of accept covers it. An expected
// privilege gap is left as it is.
func Classify(e *Error, accept []Accept) {
	e.Reason = ReasonOf(e.Kind, e.Scope, e.Message)
	if e.Expected {
		return
	}
	if e.Reason == ReasonVanished || e.Reason == ReasonHostKernel || e.Reason == ReasonCredentials || e.Reason == ReasonOverLimit || e.Reason == ReasonNoSuchUser {
		e.Accepted = true
		return
	}
	if !slices.Contains(AcceptableReasons, e.Reason) || !strings.HasPrefix(e.Scope, "/") {
		return
	}
	for _, a := range accept {
		if a.Reason == e.Reason && files.MatchPaths(a.Paths, e.Scope) {
			e.Accepted = true
			return
		}
	}
}

// ReasonOf names why something was not read, from the kind, scope and
// message of its error.
func ReasonOf(kind, scope, message string) string {
	message, _ = FolderOf(message)
	switch kind {
	case "wire", "script":
		return ReasonStream
	case "connector":
		return ReasonConnection
	}
	switch {
	case message == messageNotRegular:
		return ReasonNotRegular
	case message == messageVanished, message == messageNoFolder:
		return ReasonVanished
	case message == messageHostKernel:
		return ReasonHostKernel
	case message == messageCredentialName, message == MessageCredentialContent:
		return ReasonCredentials
	case strings.HasPrefix(message, MessageOverLimit):
		return ReasonOverLimit
	case message == MessageNoSuchUser:
		return ReasonNoSuchUser
	case message == messageInvalidPath:
		return ReasonInvalidPath
	case message == messageAsOwner:
		return ReasonPermissionDenied
	case slices.Contains(unsafeFolderMessages, message):
		return ReasonUnsafeFolder
	case message == MessagePassTimeLimit:
		return ReasonPassTimeLimit
	case strings.HasPrefix(message, messageNotReadFmt):
		return ReasonOther
	case message == "the content could not be read":
		return ReasonUnreadable
	case PermissionDenied(message):
		return ReasonPermissionDenied
	case strings.HasPrefix(message, "read failed with exit status"),
		strings.HasPrefix(message, "read stopped after"):
		return ReasonUnreadable
	case message == "content not received", message == "the content changed during the pass":
		return ReasonChanged
	case scope == "" || strings.Contains(message, "failed") || strings.Contains(message, "stopped after") ||
		strings.Contains(message, "command not found") || strings.Contains(message, "did not finish"):
		return ReasonStepFailed
	}
	return ReasonOther
}
