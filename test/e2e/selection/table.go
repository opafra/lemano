// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

// Label is a property of a test that decides when and how it runs.
type Label uint8

const (
	// Smoke marks the short tests that run with every selection that is
	// not empty: they exercise what every pass uses (the connection, the
	// framing of a pass, the store, the command line), so a change to that
	// shared code, which no narrower test claims, is still tried.
	Smoke Label = 1 << iota
	// Slow marks a test that takes minutes alone (an Ansible project
	// applied to a host, a scenario that changes a host through several
	// passes, a wait the test cannot shorten).
	Slow
	// Exclusive marks a test that holds a lab host to itself while it
	// runs (see lease_e2e_test.go), so it queues behind every other test
	// that uses the host.
	Exclusive
	// Disruptive marks a test that changes one of the lab's shared hosts
	// (not a host made for the tests that write on it) and puts it back.
	Disruptive
	// VM marks a test that needs the virtual machine of the lab's second
	// tier (a kernel of its own, SELinux): it belongs to no shard of the
	// container lab and skips there.
	VM
)

// Test is one top-level end-to-end test and what it exercises.
type Test struct {
	// Name is the test function's name.
	Name string
	// File is the file of the test in test/e2e.
	File string
	// Labels are the test's properties.
	Labels Label
	// Paths are the repository-relative globs of the code the test runs:
	// a change to a file that matches selects the test. "**" matches any
	// number of folders, "*" one name, "{a,b}" either. Keep them as narrow
	// as is safe.
	Paths []string
}

// Ignored are the changes that no end-to-end test depends on: they select
// nothing. A change under test/e2e is handled apart (see Select).
var Ignored = []string{
	"docs/**", "site/**", "**/*.md", "skills/**", "scripts/**",
	"**/LICENSE", ".gitattributes", ".gitignore", ".golangci.yml",
	".github/**", ".claude-plugin/**", ".codex-plugin/**", ".agents/**",
	"Makefile",
	// What generates the reference pages of the commands, which are
	// documentation.
	"cmd/gendocs/**", "internal/clidoc/**",
	// Tests of a package, and what only they read.
	"**/*_test.go", "internal/**/testdata/**", "kinds/*/tests/**",
	"integrations/ansible/collection/tests/**", "internal/testutil/**",
	"test/integration/**",
	// The selection itself decides which tests run, not what they do; its
	// own unit tests cover it.
	"test/e2e/selection/**",
}

// Everything are the changes that every test depends on: the whole suite
// runs. The lab's hosts and the modules the binary is built from change
// what every test sees.
var Everything = []string{"lab/**", "go.mod", "go.sum"}

// The code that several tests exercise.
var (
	// What a pass runs on every target, which the smoke tests claim.
	passCore = []string{
		"internal/connector/*.go", "internal/connector/ssh/**", "internal/connector/fake/**",
		"internal/discovery/{frame.sh,evidence.sh,identity.sh,evidence.go,script.go,build.go,data.go,document.go,facts.go,merge.go,reason.go,appid.go,doc.go}",
		"internal/engine/{discover,engine,connection,facts,fields,objects,objectdetail,schema,targets,history,errors,inventory,doc}.go",
		"internal/store/{store,errors,generation,generations,objects,passes,migrate,doc}.go", "internal/store/migrations/0001_*.sql", "internal/store/migrations/0007_*.sql",
		"internal/wire/**", "internal/canonical/**", "internal/encode/**", "api/**", "client/**",
		"internal/cli/{root,discover,target_list,state,state_list,state_show,state_pull,history,output,outfile,exit,connection,doc}.go",
		"internal/exitcode/**", "internal/term/**", "internal/targets/**", "schemas/**",
		"internal/kinds/**", "kinds/{helpers.sh,kinds.go}", "cmd/lemano/**",
	}
	// Reading a host: every kind runs through these.
	readKinds = []string{"kinds/**", "internal/kinds/**", "internal/files/**", "internal/discovery/content.go"}
	// The command line itself, before anything touches a store or a host.
	commandLine = []string{"internal/cli/{root,exit,output,version,doc}.go", "internal/exitcode/**", "cmd/lemano/**"}
	// Host keys.
	hostKeys = []string{"internal/connector/ssh/**", "internal/connector/{errors,hostkey}.go", "internal/cli/{connection,target_rekey}.go", "internal/store/targets.go"}
	// Logins with a password, the secret store, and the credential helper.
	logins = []string{"internal/connector/{credential,secret}.go", "internal/sibling/credential.go", "internal/cli/secret.go", "internal/engine/secrets.go", "internal/store/{secrets,keyring}.go", "internal/store/migrations/0003_*.sql", "client/credential.go", "api/**/secret.go"}
	// How a target is reached: the ssh configuration, jump hosts, proxy commands.
	reaching = []string{"internal/connector/{sshconfig/**,resolution.go,route.go,timeouts.go}", "internal/targets/{proxyjump,parse,load,convert,target,labels}.go"}
	// The package manager's file check.
	packageFiles = []string{"kinds/package/**", "internal/discovery/pkgfiles.*", "internal/engine/{pkgfiles,firstcheck}.go", "internal/store/packagefiles.go", "internal/store/migrations/0006_*.sql", "api/**/firstcheck.go"}
	// Dnf's own history and cache.
	dnfPaths = []string{"kinds/package/**", "internal/dnfhistory/**", "internal/discovery/dnf.go", "internal/engine/dnf.go"}
	// Secrets by name and content, wherever content leaves the store.
	secretRules = []string{"internal/files/**", "internal/engine/{content,contents,secrets}.go", "internal/discovery/content.go", "internal/integrations/ansible/{export,exportrender,exportsources,codifyexport}.go"}
	// The comparison of two generations as the command line shows it.
	diffPaths = []string{"internal/cli/{diff,diff_content,state_list}.go", "internal/linediff/**", "internal/engine/{content,contents,attribution}.go"}
	// Reverting a host: the plan, the write step, the trial.
	revertPaths = []string{
		"internal/writestep/**", "internal/engine/{revert*,trialerrors}.go", "internal/cli/{revert,target_end_trial}.go", "client/{writestep,locker}.go",
		"api/**/revert.go", "internal/store/migrations/0004_*.sql", "internal/files/**", "kinds/{file,sysctl,service,sshauthorizedkey}/**", "kinds/helpers.sh",
	}
	// What the Ansible tests share: the program, the inventory, the runs.
	ansibleCore = []string{
		"internal/integrations/ansible/{run,inventory,config,ref,names,sshargs,proc_other,proc_unix,text,merge,folders,doc,generated,render,convert,credential,password,vault,vaultenv,import,masked}.go",
		"internal/integrations/ansible/evalcallback.py", "internal/integrations/ansible/command/**", "cmd/lemano-ansible/**", "internal/sibling/sibling.go", "internal/cli/sibling.go",
	}
	ansibleCheck  = []string{"internal/integrations/ansible/{check,checktext,compare,evaluate,explain,scan}.go", "internal/integrations/ansible/{scan.py,explain/**}", "test/e2e/testdata/check/**"}
	ansibleRecord = []string{"internal/integrations/ansible/record.go", "integrations/ansible/collection/{plugins,meta}/**", "internal/engine/{outside,firstcheck,baseline}.go", "internal/store/migrations/0005_*.sql", "internal/store/migrations/0009_*.sql", "internal/store/baselines.go", "internal/cli/baseline.go"}
	ansibleCodify = []string{"internal/integrations/ansible/{codify,codifyexport,codifylines,codifypin,codifytext,yamlblock,yamledit}.go", "internal/linediff/**", "test/e2e/testdata/codify*/**"}
	ansibleExport = []string{"internal/integrations/ansible/{export,exportorder,exportplaces,exportreadme,exportrender,exportsources,exportswap}.go", "internal/integrations/ansible/explain/**"}
	// The kinds an export carries.
	exportKinds = []string{"kinds/{package,file,user,group,sudorule,sshauthorizedkey,cron,sysctl,service,firewallrule}/**", "kinds/helpers.sh"}
	// Vault options and the passwords an inventory vaults.
	vaults = []string{"internal/integrations/ansible/{vault,vaultenv,password,credential}.go", "internal/integrations/ansible/command/{vaultenv,vaultflags}.go"}
)

func cat(lists ...[]string) []string {
	var out []string
	for _, l := range lists {
		out = append(out, l...)
	}
	return out
}

// Table lists every top-level test of test/e2e. The unit test of this
// package keeps it honest: it fails for a test that is missing, an entry
// that names no test, and a path pattern that matches no file.
var Table = []Test{
	// The command line, the store and the pass: the smoke set.
	{"TestFirstDiscover", "discover_e2e_test.go", Smoke, cat(passCore, []string{"internal/connector/**"})},
	{"TestSecondDiscoverWritesNothing", "discover_e2e_test.go", Smoke, cat(passCore, []string{"internal/store/**"})},
	{"TestInit", "init_e2e_test.go", Smoke, []string{"internal/cli/init.go", "internal/engine/init.go", "internal/crypto/**", "internal/store/{store,migrate}.go"}},
	{"TestInitWithPassphrase", "init_e2e_test.go", Smoke, []string{"internal/cli/init.go", "internal/engine/init.go", "internal/crypto/**"}},
	{"TestVersion", "usage_e2e_test.go", Smoke, commandLine},
	{"TestUsageErrors", "usage_e2e_test.go", Smoke, commandLine},
	{"TestNoStore", "usage_e2e_test.go", Smoke, commandLine},
	{"TestUnknownTarget", "usage_e2e_test.go", Smoke, commandLine},
	{"TestUnknownHostKeyRefused", "hostkey_e2e_test.go", Smoke, hostKeys},
	{"TestChangedHostKeyRefused", "hostkey_e2e_test.go", Smoke, hostKeys},
	{"TestExpectedHostKey", "hostkey_e2e_test.go", 0, cat(hostKeys, []string{"internal/targets/{parse,target}.go", "internal/engine/targets.go", "schemas/target.json"})},
	{"TestSecondWriterRefused", "lock_e2e_test.go", Smoke, []string{"internal/lock/**", "internal/store/locks.go", "internal/engine/lock.go", "internal/cli/unlock.go", "client/locker.go"}},
	{"TestUnreachableTarget", "unreachable_e2e_test.go", Smoke, []string{"internal/connector/**", "internal/engine/{discover,connection}.go", "internal/store/passes.go"}},
	{"TestPackageAndFileKinds", "files_e2e_test.go", Smoke, readKinds},
	{"TestAccountKinds", "accounts_e2e_test.go", Smoke, readKinds},

	// Reading each kind and what is derived from it.
	{"TestObjectConditionsOnRealHosts", "conditions_e2e_test.go", 0, []string{"kinds/**", "internal/cond/**", "internal/kinds/**", "internal/engine/conditions.go"}},
	{"TestStatePullDeclaration", "state_pull_e2e_test.go", 0, []string{"kinds/**", "internal/kinds/spec.go", "internal/engine/declar*.go", "internal/cli/{state_pull,declaration_yaml,outdir}.go", "api/v1alpha1/declaration.go"}},
	{"TestStatePullDeclaresAccessAndFirewall", "state_pull_access_e2e_test.go", Exclusive, []string{"kinds/**", "internal/kinds/spec.go", "internal/engine/declar*.go", "internal/cli/{state_pull,declaration_yaml,outdir}.go", "api/v1alpha1/declaration.go"}},
	{"TestSysctlConditions", "conditions_e2e_test.go", Exclusive | Disruptive, []string{"kinds/sysctl/**", "internal/cond/**", "internal/kinds/conditions.go", "internal/engine/conditions.go"}},
	{"TestCronRead", "cron_e2e_test.go", 0, []string{"kinds/cron/**", "kinds/helpers.sh"}},
	{"TestCronNoSudoHost", "cron_e2e_test.go", 0, []string{"kinds/cron/**", "internal/discovery/reason.go"}},
	{"TestCronHandChange", "cron_e2e_test.go", Exclusive | Disruptive, []string{"kinds/cron/**", "internal/cli/diff.go"}},
	{"TestMountRead", "mount_e2e_test.go", 0, []string{"kinds/{mount,containermount}/**"}},
	{"TestMountHandChange", "mount_e2e_test.go", Exclusive | Disruptive, []string{"kinds/{mount,containermount}/**", "internal/cli/diff.go"}},
	{"TestServiceRead", "service_e2e_test.go", 0, []string{"kinds/service/**"}},
	{"TestServiceHandChange", "service_e2e_test.go", Exclusive | Disruptive, []string{"kinds/service/**", "internal/cli/diff.go"}},
	{"TestSysctlHandChange", "sysctl_e2e_test.go", Exclusive | Disruptive, []string{"kinds/sysctl/**", "internal/cli/diff.go"}},
	{"TestSysctlUserNamespace", "sysctl_e2e_test.go", 0, []string{"kinds/sysctl/**", "internal/discovery/reason.go"}},
	{"TestFirewallRuleViews", "firewallrule_e2e_test.go", 0, []string{"kinds/firewallrule/**"}},
	{"TestFirewallRuleHandChange", "firewallrule_e2e_test.go", Exclusive | Disruptive, []string{"kinds/firewallrule/**", "internal/cli/diff.go"}},
	{"TestFirewallRuleNeedsRoot", "firewallrule_e2e_test.go", 0, []string{"kinds/firewallrule/**", "internal/discovery/reason.go"}},
	{"TestPackageHandChange", "handchange_e2e_test.go", Exclusive | Disruptive, []string{"kinds/{package,file}/**", "internal/files/**", "internal/cli/diff.go"}},
	{"TestFileHandChange", "handchange_e2e_test.go", Exclusive | Disruptive, []string{"kinds/file/**", "internal/files/**", "internal/cli/diff.go", "internal/discovery/content.go"}},
	{"TestUserAndGroupHandChange", "handchange_e2e_test.go", Exclusive | Disruptive, []string{"kinds/{user,group}/**", "internal/cli/diff.go"}},
	{"TestSshAuthorizedKeyHandChange", "handchange_e2e_test.go", Exclusive | Disruptive, []string{"kinds/sshauthorizedkey/**", "kinds/file/read.sh", "kinds/helpers.sh", "internal/files/{keyring,sshserver}.go", "internal/cli/diff.go"}},
	{"TestSudoRuleHandChange", "handchange_e2e_test.go", Exclusive | Disruptive, []string{"kinds/sudorule/**", "internal/cli/diff.go"}},
	{"TestCheckout", "checkout_e2e_test.go", Exclusive | Slow, []string{"kinds/checkout/**", "internal/engine/checkoutfiles.go", "internal/store/checkoutfiles.go", "internal/store/migrations/0008_*.sql", "internal/integrations/ansible/{export,exportsources}.go"}},
	{"TestSwapRead", "swap_e2e_test.go", 0, []string{"kinds/swap/**"}},
	{"TestSwapFile", "swap_e2e_test.go", Exclusive, []string{"kinds/swap/**", "integrations/ansible/collection/plugins/callback/record.py", "internal/integrations/ansible/{exportswap,export,exportrender,check,compare}.go"}},
	{"TestCheckoutKeptBlobIds", "checkout_e2e_test.go", Exclusive, []string{"kinds/checkout/**", "internal/engine/checkoutfiles.go", "internal/store/checkoutfiles.go", "internal/store/migrations/0008_*.sql"}},
	{"TestDnfManual", "dnf_e2e_test.go", 0, dnfPaths},
	{"TestDnfPendingUpdates", "dnf_e2e_test.go", Exclusive | Disruptive, dnfPaths},
	{"TestAttribution", "attribution_e2e_test.go", 0, []string{"internal/attribution/**", "internal/engine/attribution.go", "internal/cli/attribution.go", "api/**/attribution.go", "kinds/package/**"}},
	{"TestAttributionSpoofedSudo", "attribution_spoof_e2e_test.go", Exclusive | Disruptive, []string{"internal/attribution/**", "internal/discovery/evidence.sh", "internal/engine/attribution.go"}},
	{"TestAttributionSudoRs", "attribution_sudors_e2e_test.go", Exclusive | Disruptive, []string{"internal/attribution/**", "internal/discovery/evidence.sh", "internal/engine/attribution.go"}},
	{"TestAttributionPlain", "attribution_e2e_test.go", Exclusive | Disruptive, []string{"internal/attribution/**", "internal/engine/attribution.go", "internal/cli/attribution.go", "internal/cli/summary.go", "api/**/attribution.go"}},
	{"TestSensitiveFieldsNeverStored", "sensitive_e2e_test.go", Exclusive | Disruptive, []string{"kinds/{cron,sudorule,sshauthorizedkey}/**", "internal/kinds/sensitive.go", "internal/engine/{fields,secrets}.go", "internal/files/**"}},
	{"TestContentDiff", "content_diff_e2e_test.go", Exclusive | Disruptive, cat(diffPaths, secretRules, []string{"kinds/file/**"})},
	{"TestContentExcludePaths", "files_e2e_test.go", 0, []string{"internal/files/exclude.go", "internal/engine/{content,contents}.go", "internal/discovery/content.go", "internal/targets/{target,parse,validate}.go", "kinds/file/**"}},
	{"TestNonUTF8FileName", "nonutf8_e2e_test.go", Exclusive | Disruptive, []string{"kinds/file/**", "internal/discovery/{build,data,facts}.go", "internal/engine/objects.go"}},
	{"TestPassTimeLimitKeepsWhatWasRead", "passlimit_e2e_test.go", 0, []string{"internal/engine/{inventory,objects,discover}.go", "internal/discovery/{frame.sh,reason.go}", "internal/cli/discover.go"}},
	{"TestNotReadUnsafeFolder", "notread_e2e_test.go", Exclusive, []string{"internal/cli/{notread,accepthint}.go", "internal/engine/notread.go", "internal/discovery/reason.go", "internal/store/migrations/0010_*.sql", "internal/targets/**", "kinds/file/**", "kinds/helpers.sh"}},
	{"TestPathsWithSpaces", "pathspaces_e2e_test.go", Exclusive, []string{"internal/targets/**", "kinds/file/**", "kinds/helpers.sh"}},
	{"TestSystemImage", "image_e2e_test.go", Exclusive, cat([]string{"internal/engine/{firstcheck,coverage}.go", "kinds/package/**", "kinds/file/**", "test/e2e/testdata/forgotten-revert-image.json"}, ansibleCheck)},
	{"TestSecretsByPattern", "secretpattern_e2e_test.go", Exclusive, secretRules},
	{"TestStoredSecrets", "secret_e2e_test.go", Exclusive, logins},
	{"TestDebugLogsKeepSecrets", "logging_e2e_test.go", 0, []string{"internal/cli/{root,init}.go", "internal/crypto/**", "internal/connector/ssh/**"}},
	{"TestScannersFindWhatIsThere", "scan_e2e_test.go", 0, []string{"internal/files/secret*.go"}},
	{"TestStoredFormsSeeWhatBytesMiss", "storedforms_e2e_test.go", 0, []string{"internal/store/**"}},
	{"TestNoSudoHost", "discover_e2e_test.go", 0, []string{"internal/connector/ssh/**", "internal/discovery/{reason,frame.sh,facts}.go", "internal/engine/{discover,connection}.go", "internal/targets/**"}},
	{"TestNoSudoHostUndeclared", "discover_e2e_test.go", 0, []string{"internal/connector/ssh/**", "internal/discovery/{reason,frame.sh,facts}.go", "internal/engine/{discover,connection}.go", "internal/targets/**"}},
	{"TestNoSudoHostHardenedPermissions", "scenarios_e2e_test.go", Exclusive | Disruptive, []string{"kinds/{cron,file}/**", "internal/discovery/reason.go", "internal/files/**"}},
	{"TestUfwEnabled", "scenarios_e2e_test.go", Exclusive | Disruptive, []string{"kinds/firewallrule/**"}},
	{"TestHostnameChange", "discover_e2e_test.go", Exclusive | Disruptive, []string{"internal/cli/{diff,history,state_list}.go", "internal/engine/{discover,history}.go", "internal/store/generations.go"}},
	{"TestIdentityChanged", "identity_e2e_test.go", Exclusive | Disruptive, []string{"internal/discovery/identity.sh", "internal/discovery/appid.go", "internal/cli/{target_confirm_identity,target_rekey}.go", "internal/engine/{discover,targets}.go", "internal/store/targets.go"}},
	{"TestReboot", "reboot_e2e_test.go", Exclusive | Disruptive, []string{"internal/discovery/{identity.sh,facts.go,merge.go}"}},

	// Package files: the fast check against the package manager's own.
	{"TestPackageFileFastCheck", "pkgcheck_e2e_test.go", 0, packageFiles},
	{"TestPackageFileMassChange", "pkgmass_e2e_test.go", Exclusive, packageFiles},
	{"TestPackageFastMatchesFull", "pkgparity_e2e_test.go", Exclusive, packageFiles},

	// Passes, history, scheduling, summaries.
	{"TestDetailedExitcode", "schedule_e2e_test.go", Slow, []string{"internal/cli/discover.go", "internal/exitcode/**", "internal/engine/{discover,history}.go"}},
	{"TestSchedule", "schedule_e2e_test.go", Slow, []string{"internal/cli/{get,discover}.go", "internal/engine/{targets,history}.go", "internal/targets/**"}},
	{"TestVerify", "verify_e2e_test.go", 0, []string{"internal/cli/verify.go", "internal/store/{verify,generation,generations}.go", "internal/canonical/**", "internal/crypto/**"}},
	{"TestBlindWindow", "unreachable_e2e_test.go", 0, []string{"internal/engine/{discover,history}.go", "internal/cli/history.go", "internal/store/passes.go"}},
	{"TestSummary", "summary_e2e_test.go", Exclusive | Disruptive | Slow, []string{"internal/cli/{summary,metrics,attribution}.go", "internal/engine/{summary,attribution}.go", "api/**/summary.go", "internal/attribution/**"}},
	{"TestSummaryTimer", "summary_e2e_test.go", Exclusive | Slow, []string{"internal/cli/{summary,metrics}.go", "internal/engine/summary.go"}},
	{"TestSummaryWebhookRecipe", "summary_e2e_test.go", 0, []string{"internal/cli/{summary,metrics}.go", "internal/engine/summary.go"}},
	{"TestOtherTargetNotHeldUp", "lock_e2e_test.go", 0, []string{"internal/lock/**", "internal/store/locks.go", "internal/engine/lock.go", "client/locker.go"}},
	{"TestStaleLockTakenOver", "lock_e2e_test.go", 0, []string{"internal/lock/**", "internal/store/locks.go", "internal/engine/lock.go"}},
	{"TestUnlockForce", "lock_e2e_test.go", 0, []string{"internal/lock/**", "internal/store/locks.go", "internal/cli/unlock.go", "client/locker.go"}},
	{"TestSiblingRunsFromTheInstallFolder", "sibling_e2e_test.go", 0, []string{"internal/sibling/sibling.go", "internal/cli/sibling.go", "cmd/lemano/**", "cmd/lemano-ansible/**"}},
	{"TestSiblingIsNeverTakenFromPath", "sibling_e2e_test.go", 0, []string{"internal/sibling/sibling.go", "internal/cli/sibling.go"}},

	// Reaching hosts: configuration files, jump hosts, passwords.
	{"TestSSHConfigAlias", "sshconfig_e2e_test.go", Slow, reaching},
	{"TestSSHConfigMatchAndInclude", "sshconfig_e2e_test.go", 0, reaching},
	{"TestJumpHostFromSSHConfig", "sshconfig_e2e_test.go", 0, reaching},
	{"TestProxyCommandFromSSHConfig", "sshconfig_e2e_test.go", 0, reaching},
	{"TestSSHConfigCannotWeakenHostKeys", "sshconfig_e2e_test.go", 0, cat(reaching, hostKeys)},
	{"TestWithoutSSHConfig", "sshconfig_e2e_test.go", 0, reaching},
	{"TestConnectorProxyFields", "sshconfig_e2e_test.go", 0, reaching},
	{"TestProxyFieldsFromTargetFile", "sshconfig_e2e_test.go", 0, reaching},
	{"TestPasswordLoginAndSudo", "password_e2e_test.go", Exclusive, cat(logins, []string{"internal/connector/ssh/**"})},
	{"TestPasswordPromptWithoutTerminal", "password_e2e_test.go", 0, cat(logins, []string{"internal/term/**"})},

	// Reverting a host.
	{"TestRevertDebian", "revert_e2e_test.go", Exclusive, revertPaths},
	{"TestRevertUbuntu", "revert_e2e_test.go", Exclusive, revertPaths},
	{"TestRevertRocky", "revert_e2e_test.go", Exclusive, revertPaths},
	{"TestRevertThroughTheBastion", "revert_e2e_test.go", Exclusive, cat(revertPaths, reaching)},
	{"TestRevertWithSudoPassword", "revert_e2e_test.go", Exclusive, cat(revertPaths, logins)},
	{"TestRevertTrialLockout", "revert_e2e_test.go", Exclusive, revertPaths},
	{"TestRevertCLI", "revert_cli_e2e_test.go", Exclusive, revertPaths},
	{"TestRevertCLIThroughTheBastion", "revert_cli_e2e_test.go", Exclusive | Slow, cat(revertPaths, reaching)},
	{"TestRevertCLIWithSudoPassword", "revert_cli_e2e_test.go", Exclusive, cat(revertPaths, logins)},
	{"TestRevertCLILockout", "revert_cli_e2e_test.go", Exclusive, revertPaths},
	{"TestRevertCLISSHUnitDropIn", "revert_cli_e2e_test.go", Exclusive, revertPaths},
	{"TestRevertCLISSHSocketDropIn", "revert_cli_e2e_test.go", Exclusive, revertPaths},
	{"TestRevertCLITrialAt", "revert_at_e2e_test.go", Exclusive | Slow, revertPaths},
	{"TestRevertFailedUndo", "revert_failedundo_e2e_test.go", Exclusive | Slow, revertPaths},
	{"TestRevertSELinux", "revert_selinux_e2e_test.go", Exclusive | Disruptive | VM, revertPaths},
	{"TestRevertTrialReboot", "revert_reboot_e2e_test.go", Exclusive | Disruptive | VM, revertPaths},
	{"TestRevertTerminal", "revert_terminal_e2e_test.go", Exclusive, cat(revertPaths, []string{"internal/term/**"})},
	{"TestRevertCLIUserFolder", "revert_userfolder_e2e_test.go", Exclusive, revertPaths},
	{"TestRevertUfwReload", "revert_ufw_e2e_test.go", Exclusive | Disruptive | Slow, cat(revertPaths, []string{"kinds/firewallrule/**"})},
	{"TestColourOnATerminal", "colour_e2e_test.go", Exclusive, []string{"internal/cli/**", "internal/term/**"}},

	// Ansible: the inventory, passwords, vault.
	{"TestAnsibleCallbackTrapFires", "ansible_e2e_test.go", 0, ansibleRecord},
	{"TestAnsibleInventoryEndToEnd", "ansible_e2e_test.go", Exclusive, cat(ansibleCore, reaching, []string{"internal/engine/inventory.go"})},
	{"TestAnsiblePasswordIsAskedAtEachRun", "ansible_e2e_test.go", 0, cat(vaults, ansibleCore)},
	{"TestAnsibleReferenceWithoutAnsible", "ansible_e2e_test.go", 0, vaults},
	{"TestAnsiblePasswordsCostOneRunOfAnsible", "ansible_e2e_test.go", 0, vaults},
	{"TestAnsiblePasswordPrecedenceIsAnsibles", "ansible_e2e_test.go", 0, vaults},
	{"TestAnsibleDiscoverVaultedPasswords", "vault_password_e2e_test.go", Exclusive, cat(vaults, []string{"internal/integrations/ansible/command/**"})},
	{"TestAnsibleDiscoverVaultedGroupVars", "check_vault_e2e_test.go", Exclusive, cat(vaults, []string{"internal/integrations/ansible/{inventory,run}.go"})},
	{"TestAnsibleDiscoverRefusesAnUnknownHostKey", "hostkey_policy_e2e_test.go", Exclusive, cat(hostKeys, []string{"internal/integrations/ansible/{record,inventory}.go", "internal/integrations/ansible/command/hostkeys.go"})},

	// Ansible: check.
	{"TestAnsibleCheck", "check_e2e_test.go", Exclusive | Slow, cat(ansibleCore, ansibleCheck, ansibleRecord)},
	{"TestAnsibleCheckScanSeesHiddenRealTasks", "check_scan_e2e_test.go", 0, cat(ansibleCheck, []string{"internal/integrations/ansible/command/check.go"})},
	{"TestAnsibleCheckMaskedTemplate", "check_masked_e2e_test.go", Exclusive, cat(ansibleCheck, ansibleRecord, vaults)},
	{"TestAnsibleCheckVaultedTasks", "check_vault_e2e_test.go", Exclusive, cat(ansibleCheck, vaults)},
	{"TestUserFiles", "userfiles_e2e_test.go", Exclusive | Slow, cat(ansibleCheck, ansibleExport, []string{"internal/engine/added.go", "internal/files/**", "internal/targets/**", "kinds/file/**", "kinds/helpers.sh"})},
	{"TestForgottenFolderAndEmptyPlay", "forgotten_folder_e2e_test.go", Exclusive | Slow, cat(ansibleCheck, []string{"internal/integrations/ansible/folders.go", "kinds/file/**", "internal/files/**"})},

	// Ansible: record.
	{"TestAnsibleRecord", "record_e2e_test.go", Exclusive | Slow, cat(ansibleCore, ansibleRecord)},
	{"TestAnsibleRecordPasswordHost", "record_e2e_test.go", Exclusive | Slow, cat(ansibleCore, ansibleRecord, logins)},
	{"TestAnsibleRecordSealedStore", "record_e2e_test.go", 0, cat(ansibleRecord, []string{"internal/integrations/ansible/command/record.go", "internal/crypto/**"})},
	{"TestAnsibleBetweenRuns", "record_e2e_test.go", Exclusive | Slow, cat(ansibleCore, ansibleRecord)},
	{"TestAnsibleRecordDelegatedTask", "record_delegate_e2e_test.go", Exclusive | Slow, cat(ansibleCore, ansibleRecord)},
	{"TestAnsibleRecordFatalError", "record_delegate_e2e_test.go", Exclusive | Slow, cat(ansibleCore, ansibleRecord)},

	// Ansible: codify and export.
	{"TestAnsibleCodify", "codify_e2e_test.go", Exclusive | Slow, cat(ansibleCore, ansibleCodify)},
	{"TestAnsibleCodifyTwoHosts", "codify_hosts_e2e_test.go", Exclusive | Slow, ansibleCodify},
	{"TestAnsibleCodifyLineEdits", "codify_lines_e2e_test.go", Exclusive | Slow, ansibleCodify},
	{"TestAnsibleCodifySecretsAndSshd", "codify_secrets_e2e_test.go", Exclusive | Slow, cat(ansibleCodify, secretRules)},
	{"TestAnsibleExportRoundTrip", "export_e2e_test.go", Exclusive | Slow, cat(ansibleCore, ansibleExport, exportKinds, secretRules)},
	{"TestAnsibleExportTwoHosts", "export_e2e_test.go", Exclusive, cat(ansibleExport, exportKinds)},
	{"TestAnsibleExportFreshMachine", "export_fresh_e2e_test.go", Exclusive | Disruptive | Slow, cat(ansibleExport, exportKinds)},
	{"TestAnsibleExportPipelining", "export_pipelining_e2e_test.go", 0, []string{"internal/integrations/ansible/{exportrender,exportplaces,generated}.go"}},
	{"TestAnsibleExportRequiretty", "export_pipelining_e2e_test.go", Exclusive, []string{"internal/integrations/ansible/{exportrender,exportplaces,generated}.go"}},
	{"TestAnsibleExportUfw", "export_ufw_e2e_test.go", Exclusive | Disruptive, cat(ansibleExport, []string{"kinds/firewallrule/**", "kinds/service/**"})},
}
