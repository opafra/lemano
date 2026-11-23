// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"encoding/json"
	"time"
)

// The types below are what the tests read from "-o json" output. They are
// written out here, with the field names spelled as literals, and are not
// the API types of the engine: the names are part of what the command-line
// tool promises, and a test that shared the engine's types would follow a
// renamed field instead of catching it. Each type holds only the fields
// some test checks.

type discoverOutput struct {
	Run     string           `json:"run"`
	Results []discoverResult `json:"results"`
}

type discoverResult struct {
	Target     string      `json:"target"`
	PassID     string      `json:"passId"`
	Result     string      `json:"result"`
	Generation *int64      `json:"generation"`
	Rebooted   bool        `json:"rebooted"`
	Privilege  string      `json:"privilege"`
	Changed    []string    `json:"changed"`
	HostKey    *hostKey    `json:"hostKey"`
	Connection *connection `json:"connection"`
	Errors     []passError `json:"errors"`
	Error      *apiError   `json:"error"`
	Objects    *objectDiff `json:"objects"`
	Coverage   *coverage   `json:"coverage"`
	Content    *struct {
		Files int   `json:"files"`
		Bytes int64 `json:"bytes"`
	} `json:"content"`
	Volatile *struct {
		Facts map[string]any `json:"facts"`
	} `json:"volatile"`
	PackageCheck *struct {
		Mode     string     `json:"mode"`
		LastFull *time.Time `json:"lastFull"`
	} `json:"packageCheck"`
}

type objectDiff struct {
	Added   []string                 `json:"added"`
	Removed []string                 `json:"removed"`
	Changed []string                 `json:"changed"`
	Fields  map[string][]fieldChange `json:"fields"`
}

func sameFieldChange(a, b fieldChange) bool {
	return a.Path == b.Path && a.Op == b.Op && a.Sensitive == b.Sensitive &&
		string(a.From) == string(b.From) && string(a.To) == string(b.To)
}

// fieldChange is one changed field of an object, as diff gives it. From
// and To are left as JSON so a test can tell an absent value from null.
type fieldChange struct {
	Path      string          `json:"path"`
	Op        string          `json:"op"`
	From      json.RawMessage `json:"from"`
	To        json.RawMessage `json:"to"`
	Sensitive bool            `json:"sensitive"`
}

type coverage struct {
	KindsRead      []string        `json:"kindsRead"`
	KindsFailed    []string        `json:"kindsFailed"`
	KindsSkipped   []string        `json:"kindsSkipped"`
	SourcesNotRead []sourceNotRead `json:"sourcesNotRead"`
	Objects        map[string]int  `json:"objects"`
}

type sourceNotRead struct {
	Kind    string   `json:"kind"`
	Source  string   `json:"source"`
	PassID  string   `json:"passId"`
	Kept    string   `json:"kept"`
	Objects []string `json:"objects"`
}

// notRead returns the source not read of a kind at a path, if listed.
func notRead(list []sourceNotRead, kind, source string) (sourceNotRead, bool) {
	for _, n := range list {
		if n.Kind == kind && n.Source == source {
			return n, true
		}
	}
	return sourceNotRead{}, false
}

type hostKey struct {
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
	NewlyPinned bool   `json:"newlyPinned"`
}

type passError struct {
	Kind     string `json:"kind"`
	Scope    string `json:"scope"`
	Message  string `json:"message"`
	Expected bool   `json:"expected"`
	Reason   string `json:"reason"`
	Accepted bool   `json:"accepted"`
}

type apiError struct {
	Reason     string      `json:"reason"`
	Message    string      `json:"message"`
	Target     string      `json:"target"`
	Holder     *lockHolder `json:"holder"`
	HostKey    *hostKey    `json:"hostKey"`
	PinnedKeys []hostKey   `json:"pinnedKeys"`
	JumpHost   string      `json:"jumpHost"`
}

type lockHolder struct {
	PID     int    `json:"pid"`
	Command string `json:"command"`
}

type targetObject struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Connector struct {
			Privilege string `json:"privilege"`
			Timeouts  struct {
				Connect string `json:"connect"`
			} `json:"timeouts"`
		} `json:"connector"`
		Discovery struct {
			UserFiles *struct {
				Users  []string `json:"users"`
				Preset bool     `json:"preset"`
				Paths  []string `json:"paths"`
			} `json:"userFiles"`
		} `json:"discovery"`
	} `json:"spec"`
	Status *targetStatus `json:"status"`
}

type targetList struct {
	Items []targetObject `json:"items"`
}

type targetStatus struct {
	Connection    *connection       `json:"connection"`
	TargetUID     string            `json:"targetUid"`
	DerivedLabels map[string]string `json:"derivedLabels"`
	Facts         *facts            `json:"facts"`
	LastPass      *struct {
		ID        string      `json:"id"`
		Result    string      `json:"result"`
		Privilege string      `json:"privilege"`
		Errors    []passError `json:"errors"`
	} `json:"lastPass"`
	LatestGeneration *struct {
		Seq int64 `json:"seq"`
	} `json:"latestGeneration"`
	Coverage *coverage `json:"coverage"`
	Schedule *struct {
		Interval    string  `json:"interval"`
		NextPassDue *string `json:"nextPassDue"`
		Overdue     bool    `json:"overdue"`
	} `json:"schedule"`
	Baseline *struct {
		Seq        int64 `json:"seq"`
		Generation int64 `json:"generation"`
		InSync     int   `json:"inSync"`
		Changed    int   `json:"changed"`
		Added      int   `json:"added"`
		Missing    int   `json:"missing"`
	} `json:"baseline"`
	Conditions []struct {
		Type   string `json:"type"`
		Status string `json:"status"`
		Reason string `json:"reason"`
	} `json:"conditions"`
}

type facts struct {
	MachineAppID  string `json:"machineAppId"`
	HostKeySHA256 string `json:"hostKeySha256"`
	Hostname      string `json:"hostname"`
	OS            *struct {
		ID         string   `json:"id"`
		IDLike     []string `json:"idLike"`
		VersionID  string   `json:"versionId"`
		PrettyName string   `json:"prettyName"`
	} `json:"os"`
	Family string `json:"family"`
	Arch   string `json:"arch"`
	Kernel *struct {
		Running string `json:"running"`
	} `json:"kernel"`
	Virtualization string `json:"virtualization"`
	CPUs           *int64 `json:"cpus"`
	MemoryBytes    *int64 `json:"memoryBytes"`
	SSH            *struct {
		PermitRootLogin string `json:"permitRootLogin"`
	} `json:"ssh"`
}

func (s *targetStatus) hasCondition(name string) bool {
	if s == nil {
		return false
	}
	for _, c := range s.Conditions {
		if c.Type == name && c.Status == "True" {
			return true
		}
	}
	return false
}

type historyOutput struct {
	Target      string `json:"target"`
	Interval    string `json:"interval"`
	Generations []struct {
		Seq       int64    `json:"seq"`
		TargetUID string   `json:"targetUid"`
		Trigger   string   `json:"trigger"`
		Status    string   `json:"status"`
		Changed   []string `json:"changed"`
	} `json:"generations"`
	Passes []struct {
		ID         string      `json:"id"`
		DurationMs int64       `json:"durationMs"`
		Result     string      `json:"result"`
		Rebooted   bool        `json:"rebooted"`
		Privilege  string      `json:"privilege"`
		Generation *int64      `json:"generation"`
		Errors     []passError `json:"errors"`
		// PackageCheck is full, fast or off.
		PackageCheck string `json:"packageCheck"`
		// StepMs is each inventory step's time, by kind.
		StepMs map[string]int64 `json:"stepMs"`
	} `json:"passes"`
	BlindWindows []struct {
		From              string  `json:"from"`
		To                *string `json:"to"`
		UnreachablePasses int     `json:"unreachablePasses"`
	} `json:"blindWindows"`
}

type diffOutput struct {
	Target        string `json:"target"`
	From          int64  `json:"from"`
	To            int64  `json:"to"`
	FromTargetUID string `json:"fromTargetUid"`
	ToTargetUID   string `json:"toTargetUid"`
	Facts         []struct {
		Name string          `json:"name"`
		Old  json.RawMessage `json:"old"`
		New  json.RawMessage `json:"new"`
	} `json:"facts"`
	Objects  objectDiff      `json:"objects"`
	NotRead  []sourceNotRead `json:"notRead"`
	Baseline *struct {
		Seq int64 `json:"seq"`
	} `json:"baseline"`
	States map[string]string `json:"states"`
}

type verifyOutput struct {
	Target      string `json:"target"`
	OK          bool   `json:"ok"`
	Generations int    `json:"generations"`
	Break       *struct {
		Seq  int64  `json:"seq"`
		Kind string `json:"kind"`
	} `json:"break"`
}
