// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"
	"io"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
)

// acceptableReasons are the reasons about one path that a target file can
// accept (spec.discovery.acceptNotRead).
var acceptableReasons = []string{"unsafeFolder", "permissionDenied", "notRegular"}

// hintFolder is the folder to accept for a gap: the folder that failed the
// host's check when the message names it ("not read: a folder every user
// can change: /etc/app", an absolute path after the first ": /"), so one
// entry covers every file below it, or else the file's own folder, for a
// generation that did not record it.
func hintFolder(e v1alpha1.PassError) string {
	if strings.HasPrefix(e.Message, "not read: ") {
		if i := strings.Index(e.Message, ": /"); i >= 0 {
			return path.Clean(e.Message[i+2:])
		}
	}
	return path.Dir(e.Scope)
}

// printAcceptHint ends the report of a partial pass that is partial only
// because of gaps about single paths: it prints the lines to add to the
// target file to accept them, by reason and folder, and says what
// accepting means. It prints nothing when any other error is left.
func printAcceptHint(w io.Writer, r v1alpha1.DiscoverResult) {
	byReason := map[string]map[string]bool{}
	for _, e := range r.Errors {
		if e.Expected || e.Accepted {
			continue
		}
		if !slices.Contains(acceptableReasons, e.Reason) || !strings.HasPrefix(e.Scope, "/") {
			return
		}
		if byReason[e.Reason] == nil {
			byReason[e.Reason] = map[string]bool{}
		}
		byReason[e.Reason][hintFolder(e)] = true
	}
	if len(byReason) == 0 {
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\nTo accept these gaps for %s, add to its target file:\n\n  spec:\n    discovery:\n      acceptNotRead:\n", r.Target)
	for _, reason := range acceptableReasons {
		folders := byReason[reason]
		if len(folders) == 0 {
			continue
		}
		names := make([]string, 0, len(folders))
		for f := range folders {
			names = append(names, f)
		}
		sort.Strings(names)
		fmt.Fprintf(&b, "        - reason: %s\n          paths:\n", reason)
		for _, f := range names {
			fmt.Fprintf(&b, "            - %s\n", f)
		}
	}
	b.WriteString("\nAccepting means the pass is complete without these files, and Lemano\n" +
		"does not see changes to them. They stay listed with their reason in discover,\n" +
		"get, history and summary. The same reason on a path not listed makes the\n" +
		"pass partial again.\n")
	_, _ = io.WriteString(w, b.String())
}

// printUsersHint says, after a target's first generation, that the files
// in its users' homes were not read, and how to read them.
func printUsersHint(w io.Writer, r v1alpha1.DiscoverResult) {
	if len(r.UsersNotRead) == 0 {
		return
	}
	_, _ = fmt.Fprintf(w, "hint: %s: the files in the homes of %s are not read; to keep their own settings, name them in spec.discovery.userFiles\n",
		r.Target, escapeControl(strings.Join(r.UsersNotRead, ", ")))
}

// reasonCredentials is the reason of a file that holds credentials,
// which Lemano never reads by design.
const reasonCredentials = "credentials"

// printCredentialsCount prints one line counting the files a pass did
// not read because they hold credentials: they are the same on every
// pass, so text output counts them, and -o json and history name each.
func printCredentialsCount(w io.Writer, prefix string, errs []v1alpha1.PassError) {
	n := 0
	for _, e := range errs {
		if e.Accepted && e.Reason == reasonCredentials {
			n++
		}
	}
	if n > 0 {
		_, _ = fmt.Fprintf(w, "not read, accepted (%s): %s%d file(s) that hold credentials, never read (-o json names them)\n", reasonCredentials, prefix, n)
	}
}
