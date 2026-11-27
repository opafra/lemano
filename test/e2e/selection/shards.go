// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"fmt"
	"sort"
	"strings"
)

// Shard is one part of the whole end-to-end suite: the tests that one job
// runs, on a lab of its own that starts only the hosts those tests use.
// Shards run side by side on separate machines, so a shard's hosts are its
// own copies and tests of two shards never wait for each other's leases.
type Shard struct {
	// Name is the shard's name, as the Makefile and the workflow give it.
	Name string
	// Hosts are the lab's hosts (services of lab/compose.yaml) the shard
	// starts.
	Hosts []string
	// Tests are the tests that only this shard runs: the ones that name
	// the lab's hosts, and so need exactly the hosts they name.
	Tests []string
	// Iterating is set for the shards that run the tests which go over
	// every host with a target file the lab has (see EveryHost): together
	// the iterating shards cover each such host once.
	Iterating bool
}

// baseHosts are the lab's hosts that have a target file of their own (see
// lab/up.sh): the ones that the tests which go over the lab's hosts reach.
var baseHosts = []string{"debian-12", "debian-12-nosudo", "debian-13", "ubuntu-24-04", "ubuntu-26-04", "rocky-9"}

// EveryHost are the tests that run once over every host with a target file
// that the lab they start in has, in each iterating shard: a hand change
// of each kind on each host, a first discovery of each. Splitting the
// base hosts between the iterating shards splits their work too.
var EveryHost = []string{
	"TestAccountKinds",
	"TestAnsibleExportPipelining",
	"TestAttribution",
	"TestCronHandChange",
	"TestCronRead",
	"TestDnfManual",
	"TestDnfPendingUpdates",
	"TestFileHandChange",
	"TestFirewallRuleViews",
	"TestFirstDiscover",
	"TestMountHandChange",
	"TestMountRead",
	"TestObjectConditionsOnRealHosts",
	"TestPackageAndFileKinds",
	"TestPackageFileFastCheck",
	"TestPackageHandChange",
	"TestSecondDiscoverWritesNothing",
	"TestServiceHandChange",
	"TestServiceRead",
	"TestSshAuthorizedKeyHandChange",
	"TestStatePullDeclaration",
	"TestSudoRuleHandChange",
	"TestSwapRead",
	"TestUserAndGroupHandChange",
	"TestWithoutSSHConfig",
}

// leaseOnly are tests that take a lease on every host of the lab they run
// in, to keep others off while they change what every host shares (the
// kernel's firewall settings), but that use only the hosts they name.
// They are not in EveryHost.
var leaseOnly = []string{"TestAnsibleExportFreshMachine", "TestAnsibleExportUfw", "TestRevertUfwReload", "TestUfwEnabled"}

// Shards partitions the suite. The unit test of this package keeps it
// honest: every test of the table is in a shard (or in EveryHost), no test
// is in two, and a test's shard starts every host the test names.
//
// The Ansible tests are the slowest and queue for the revert hosts, which
// they hold exclusively, so each of the three shards that run them starts
// its own copies of those hosts. A new test goes to the shard that starts
// the hosts it names; when it names none, to base-c.
var Shards = []Shard{
	{
		Name:      "base-a",
		Hosts:     []string{"debian-12", "debian-12-nosudo"},
		Iterating: true,
		Tests: []string{
			"TestAttributionPlain",
			"TestAttributionSpoofedSudo",
			"TestBlindWindow",
			"TestCronNoSudoHost",
			"TestDebugLogsKeepSecrets",
			"TestDetailedExitcode",
			"TestFirewallRuleHandChange",
			"TestFirewallRuleNeedsRoot",
			"TestIdentityChanged",
			"TestNoSudoHost",
			"TestNoSudoHostHardenedPermissions",
			"TestNoSudoHostUndeclared",
			"TestOtherTargetNotHeldUp",
			"TestSSHConfigAlias",
			"TestSchedule",
			"TestSummary",
			"TestSummaryWebhookRecipe",
			"TestSysctlHandChange",
			"TestUnknownHostKeyRefused",
			"TestExpectedHostKey",
		},
	},
	{
		Name:      "base-b",
		Hosts:     []string{"debian-13", "ubuntu-24-04"},
		Iterating: true,
		Tests: []string{
			"TestChangedHostKeyRefused",
			"TestContentDiff",
			"TestContentExcludePaths",
			"TestHostnameChange",
			"TestNonUTF8FileName",
			"TestSSHConfigMatchAndInclude",
			"TestSensitiveFieldsNeverStored",
			"TestSysctlConditions",
			"TestSysctlUserNamespace",
			"TestUfwEnabled",
			"TestVerify",
		},
	},
	{
		Name:      "base-c",
		Hosts:     []string{"ubuntu-26-04", "rocky-9"},
		Iterating: true,
		Tests: []string{
			"TestAnsibleCallbackTrapFires",
			"TestAnsibleCheckScanSeesHiddenRealTasks",
			"TestAnsibleRecordSealedStore",
			"TestInit",
			"TestInitWithPassphrase",
			"TestNoStore",
			"TestReboot",
			"TestScannersFindWhatIsThere",
			"TestSecondWriterRefused",
			"TestSiblingIsNeverTakenFromPath",
			"TestSiblingRunsFromTheInstallFolder",
			"TestStaleLockTakenOver",
			"TestStoredFormsSeeWhatBytesMiss",
			"TestUnknownTarget",
			"TestUnlockForce",
			"TestUnreachableTarget",
			"TestUsageErrors",
			"TestVersion",
		},
	},
	{
		Name:  "access-jump",
		Hosts: []string{"bastion", "behind-bastion", "revert-inner", "debian-12-password", "debian-12", "debian-13", "rocky-9", "ubuntu-24-04"},
		Tests: []string{
			"TestAnsibleDiscoverVaultedPasswords",
			"TestAnsibleInventoryEndToEnd",
			"TestAnsiblePasswordsCostOneRunOfAnsible",
			"TestConnectorProxyFields",
			"TestJumpHostFromSSHConfig",
			"TestPasswordLoginAndSudo",
			"TestPasswordPromptWithoutTerminal",
			"TestProxyCommandFromSSHConfig",
			"TestProxyFieldsFromTargetFile",
			"TestRevertCLIThroughTheBastion",
			"TestRevertThroughTheBastion",
			"TestSSHConfigCannotWeakenHostKeys",
		},
	},
	{
		Name:  "access-password",
		Hosts: []string{"debian-12-password-2", "revert-password", "debian-12"},
		Tests: []string{
			"TestAnsiblePasswordIsAskedAtEachRun",
			"TestAnsiblePasswordPrecedenceIsAnsibles",
			"TestAnsibleRecordPasswordHost",
			"TestAnsibleReferenceWithoutAnsible",
			"TestRevertCLIWithSudoPassword",
			"TestRevertWithSudoPassword",
			"TestStoredSecrets",
		},
	},
	{
		Name:  "revert-debian",
		Hosts: []string{"revert-debian"},
		Tests: []string{
			"TestCheckoutKeptBlobIds",
			"TestColourOnATerminal",
			"TestNotReadUnsafeFolder",
			"TestPassTimeLimitKeepsWhatWasRead",
			"TestPathsWithSpaces",
			"TestRevertCLIUserFolder",
			"TestRevertFailedUndo",
			"TestRevertDebian",
			"TestRevertTerminal",
		},
	},
	{
		Name:  "revert-lockout",
		Hosts: []string{"revert-lockout", "revert-at", "revert-image"},
		Tests: []string{
			"TestRevertCLILockout",
			"TestRevertCLISSHUnitDropIn",
			"TestRevertCLITrialAt",
			"TestRevertTrialLockout",
			"TestSummaryTimer",
			"TestSystemImage",
		},
	},
	{
		Name:  "revert-rhel",
		Hosts: []string{"revert-rocky", "revert-ubuntu-26-04", "revert-debian", "revert-export-source", "revert-export-fresh"},
		Tests: []string{
			"TestAnsibleExportFreshMachine",
			"TestAnsibleExportUfw",
			"TestAttributionSudoRs",
			"TestPackageFastMatchesFull",
			"TestPackageFileMassChange",
			"TestRevertCLI",
			"TestRevertCLISSHSocketDropIn",
			"TestRevertRocky",
			"TestRevertUbuntu",
			"TestRevertUfwReload",
			"TestStatePullDeclaresAccessAndFirewall",
		},
	},
	{
		Name:  "ansible-1",
		Hosts: []string{"revert-rocky", "revert-fresh"},
		Tests: []string{
			"TestAnsibleCheckMaskedTemplate",
			"TestAnsibleCheckVaultedTasks",
			"TestAnsibleCodifyTwoHosts",
			"TestAnsibleExportRequiretty",
			"TestAnsibleExportRoundTrip",
			"TestAnsibleExportTwoHosts",
			"TestAnsibleRecordDelegatedTask",
		},
	},
	{
		Name:  "ansible-2",
		Hosts: []string{"revert-rocky", "revert-rocky-2"},
		Tests: []string{
			"TestAnsibleCheck",
			"TestAnsibleCodify",
			"TestAnsibleCodifyLineEdits",
			"TestAnsibleCodifySecretsAndSshd",
			"TestAnsibleRecord",
			"TestCheckout",
		},
	},
	{
		Name:  "ansible-3",
		Hosts: []string{"revert-rocky", "revert-rocky-2", "revert-fresh", "revert-debian"},
		Tests: []string{
			"TestAnsibleBetweenRuns",
			"TestAnsibleDiscoverRefusesAnUnknownHostKey",
			"TestAnsibleDiscoverVaultedGroupVars",
			"TestAnsibleRecordFatalError",
			"TestForgottenFolderAndEmptyPlay",
			"TestSecretsByPattern",
			"TestSwapFile",
			"TestUserFiles",
		},
	},
}

// ShardByName returns the shard with the name.
func ShardByName(name string) (Shard, error) {
	var names []string
	for _, s := range Shards {
		if s.Name == name {
			return s, nil
		}
		names = append(names, s.Name)
	}
	return Shard{}, fmt.Errorf("no shard %q (have %s)", name, strings.Join(names, ", "))
}

// RunTests lists the tests the shard runs, sorted.
func (s Shard) RunTests() []string {
	tests := append([]string(nil), s.Tests...)
	if s.Iterating {
		tests = append(tests, EveryHost...)
	}
	sort.Strings(tests)
	return tests
}

// RunPattern is the "go test -run" pattern for the shard's tests.
func (s Shard) RunPattern() string {
	return patternOf(s.RunTests())
}

// Restrict returns the shard's tests that are among tests, sorted.
func (s Shard) Restrict(tests []string) []string {
	var out []string
	for _, name := range s.RunTests() {
		if contains(tests, name) {
			out = append(out, name)
		}
	}
	return out
}

// patternOf is the "go test -run" pattern for the tests, empty for none.
func patternOf(tests []string) string {
	if len(tests) == 0 {
		return ""
	}
	return "^(" + strings.Join(tests, "|") + ")$"
}
