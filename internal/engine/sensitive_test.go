// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector/fake"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/kinds"
	"github.com/opafra/lemano/internal/testutil"
	builtin "github.com/opafra/lemano/kinds"
)

// The marker secrets a host's free text hides: an admin's password in a
// cron command, a token in a sudo command, in a forced SSH command and in
// sshd's ForceCommand.
const (
	markerCron = "hunter2-cron-secret"
	markerSudo = "hunter2-sudo-secret"
	markerKey  = "hunter2-key-secret"
	markerSSHD = "hunter2-sshd-secret"
)

// cronDigest is the SHA-256 the Cron step sends as the entry's name.
var cronDigest = func() string {
	sum := sha256.Sum256([]byte("30 2 * * *\troot\tmysqldump -uroot -p" + markerCron + " --all-databases"))
	return hex.EncodeToString(sum[:])
}()

// sensitiveKinds is Sysctl with the built-in kinds that have sensitive
// fields.
func sensitiveKinds(t *testing.T) *kinds.Set {
	t.Helper()
	m := fstest.MapFS{}
	for _, dir := range []string{"cron", "sudorule", "sshauthorizedkey"} {
		for _, f := range []string{"kind.yaml", "schema.json", "read.sh"} {
			b, err := fs.ReadFile(builtin.FS, dir+"/"+f)
			if err != nil {
				t.Fatal(err)
			}
			m[dir+"/"+f] = &fstest.MapFile{Data: b}
		}
	}
	return loadTestKinds(t, m)
}

// sensitiveStream is a pass whose objects and facts hold the markers;
// suffix changes the sudo command and sshd's ForceCommand.
func sensitiveStream(suffix string) fake.Response {
	facts := testutil.SetFact(testutil.DebianFacts("web-07"), discovery.FactSSHEffective,
		"permitrootlogin no\nforcecommand /usr/local/bin/gate --token "+markerSSHD+suffix+"\nsubsystem sftp /usr/lib/sftp-server")
	return fake.Response{Stdout: testutil.Stream{Facts: facts, Objects: []testutil.Object{
		{Kind: "Cron", ID: "root/" + cronDigest, Fields: [][2]string{
			{"source", "usercrontab"}, {"user", "root"}, {"file", "/var/spool/cron/crontabs/root"},
			{"schedule", "30 2 * * *"}, {"command", "mysqldump -uroot -p" + markerCron + " --all-databases"},
		}},
		// A periodic script is named by its path, which is kept.
		{Kind: "Cron", ID: "/etc/cron.daily/logrotate", Fields: [][2]string{
			{"source", "periodic"}, {"user", "root"}, {"file", "/etc/cron.daily/logrotate"},
			{"period", "daily"}, {"command", "/etc/cron.daily/logrotate"},
		}},
		{Kind: "SudoRule", ID: "/etc/sudoers.d/backup", Fields: [][2]string{
			{"entries", "2"},
			{"rules.0.users.0", "backup"}, {"rules.0.hosts.0", "ALL"}, {"rules.0.nopasswd", "true"},
			{"rules.0.tags.0", "NOPASSWD"},
			{"rules.0.commands.0", "PUSH"}, {"rules.0.commands.1", "/usr/local/bin/backup --password " + markerSudo + suffix},
			{"aliases.0.type", "Cmnd_Alias"}, {"aliases.0.name", "PUSH"},
			{"aliases.0.commands.0", "/usr/local/bin/push --token " + markerSudo},
		}},
		{Kind: "SshAuthorizedKey", ID: "backup/SHA256:b8akR/k8lq3n/HRAtsEc2pEfq8LADhwCoWd5RUZ/BKE", Fields: [][2]string{
			{"type", "ssh-ed25519"}, {"bits", "256"}, {"file", "/home/backup/.ssh/authorized_keys"},
			{"options.0", "restrict"}, {"options.1", "command"},
			{"command", "/usr/bin/rsync --server --token=" + markerKey + " . /backup"},
		}},
	}}.Bytes()}
}

// TestSensitiveFieldsStoredAsKeyedHashes checks that the values of
// sensitive fields and of sshd's command settings are stored as the keyed
// hash of each value, and never in plain text: not in a record, not in
// the store's files, not in the logs, not in what the engine returns to
// the CLI. The same values give no new generation; a changed value
// changes its object and its fact.
func TestSensitiveFieldsStoredAsKeyedHashes(t *testing.T) {
	h := newHarness(t)
	h.eng.kinds = sensitiveKinds(t)
	h.host("web-07", sensitiveStream(""), sensitiveStream(""), sensitiveStream("-changed"))
	tg := target("web-07", nil)

	seal := func(v string) string {
		sum := sha256.Sum256([]byte(v))
		return h.store.BlobHash(sum[:]).String()
	}
	var outputs []any

	first := h.discoverFull(t, tg)
	outputs = append(outputs, first)
	if first.Generation == nil || *first.Generation != 0 {
		t.Fatalf("first pass = %+v, want generation 0", first)
	}
	// The entry's name keeps 12 digits of the keyed hash of the SHA-256
	// the step sent, never that plain SHA-256.
	cronKey := "Cron/root/" + strings.TrimPrefix(seal(cronDigest), "hmac-sha256:")[:12]
	cron := h.record(t, 0, cronKey)["status"].(map[string]any)
	if periodic := h.record(t, 0, "Cron//etc/cron.daily/logrotate")["status"].(map[string]any); periodic["period"] != "daily" {
		t.Errorf("periodic Cron = %v", periodic)
	}
	if got, want := cron["command"], seal("mysqldump -uroot -p"+markerCron+" --all-databases"); got != want {
		t.Errorf("Cron command = %v, want the keyed hash %s", got, want)
	}
	if cron["schedule"] != "30 2 * * *" {
		t.Errorf("Cron schedule = %v, want it as written", cron["schedule"])
	}
	sudo := h.record(t, 0, "SudoRule//etc/sudoers.d/backup")["status"].(map[string]any)
	rule := sudo["rules"].([]any)[0].(map[string]any)
	if diff := cmp.Diff([]any{seal("PUSH"), seal("/usr/local/bin/backup --password " + markerSudo)}, rule["commands"]); diff != "" {
		t.Errorf("SudoRule commands (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]any{"backup"}, rule["users"]); diff != "" {
		t.Errorf("SudoRule users (-want +got):\n%s", diff)
	}
	alias := sudo["aliases"].([]any)[0].(map[string]any)
	if diff := cmp.Diff([]any{seal("/usr/local/bin/push --token " + markerSudo)}, alias["commands"]); diff != "" {
		t.Errorf("SudoRule alias commands (-want +got):\n%s", diff)
	}
	key := h.record(t, 0, "SshAuthorizedKey/backup/SHA256:b8akR/k8lq3n/HRAtsEc2pEfq8LADhwCoWd5RUZ/BKE")["status"].(map[string]any)
	if got, want := key["command"], seal("/usr/bin/rsync --server --token="+markerKey+" . /backup"); got != want {
		t.Errorf("SshAuthorizedKey command = %v, want the keyed hash %s", got, want)
	}
	if diff := cmp.Diff([]any{"restrict", "command"}, key["options"]); diff != "" {
		t.Errorf("SshAuthorizedKey options (-want +got):\n%s", diff)
	}
	g0, err := h.store.Generation(t.Context(), "web-07", 0)
	if err != nil {
		t.Fatal(err)
	}
	facts, err := generationFacts(g0)
	if err != nil {
		t.Fatal(err)
	}
	wantEff := map[string][]string{
		"permitrootlogin": {"no"},
		"forcecommand":    {seal("/usr/local/bin/gate --token " + markerSSHD)},
		"subsystem":       {"sftp " + seal("/usr/lib/sftp-server")},
	}
	if facts.SSH == nil || !cmp.Equal(facts.SSH.Effective, wantEff) {
		t.Errorf("ssh.effective = %+v, want %v", facts.SSH, wantEff)
	}

	// The same values: the same keyed hashes, no generation.
	second := h.discoverFull(t, tg)
	outputs = append(outputs, second)
	if second.Result != v1alpha1.PassUnchanged || second.Generation != nil {
		t.Errorf("second pass = %+v, want unchanged", second)
	}

	// A changed sudo command and ForceCommand: the object and the fact
	// change, and nothing else.
	third := h.discoverFull(t, tg)
	outputs = append(outputs, third)
	if third.Generation == nil || *third.Generation != 1 {
		t.Fatalf("third pass = %+v, want generation 1", third)
	}
	wantObjects := v1alpha1.ObjectDiff{Added: []string{}, Removed: []string{}, Changed: []string{"SudoRule//etc/sudoers.d/backup"}}
	if third.Objects == nil || !cmp.Equal(*third.Objects, wantObjects) {
		t.Errorf("third pass objects = %+v, want %+v", third.Objects, wantObjects)
	}
	if !slices.Equal(third.Changed, []string{"ssh.effective.forcecommand"}) {
		t.Errorf("third pass facts changed = %v, want ssh.effective.forcecommand", third.Changed)
	}

	d, err := h.eng.Diff(t.Context(), "web-07", 0, 1, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// The changed setting is a sensitive fact: named, with neither value
	// and not the keyed hash that stands for them.
	wantFact := []v1alpha1.FactChange{{Name: "ssh.effective.forcecommand", Sensitive: true, Op: v1alpha1.FieldReplace}}
	if !cmp.Equal(d.Facts, wantFact) {
		t.Errorf("diff facts = %+v, want %+v", d.Facts, wantFact)
	}
	if dj, err := json.Marshal(d); err != nil || strings.Contains(string(dj), "hmac-sha256:") {
		t.Errorf("the diff shows a keyed hash (%v): %s", err, dj)
	}
	hist, err := h.eng.History(t.Context(), "web-07", true)
	if err != nil {
		t.Fatal(err)
	}
	got, err := h.eng.GetTarget(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	outputs = append(outputs, d, hist, got)
	shown, err := json.Marshal(outputs)
	if err != nil {
		t.Fatal(err)
	}

	// Nor the plain SHA-256 of the cron entry, whole or cut short.
	for _, m := range []string{markerCron, markerSudo, markerKey, markerSSHD, "hunter2", cronDigest[:12]} {
		if strings.Contains(string(h.storeBytes(t)), m) {
			t.Errorf("the store's files hold %q", m)
		}
		if strings.Contains(h.logs.String(), m) {
			t.Errorf("the logs hold %q", m)
		}
		if strings.Contains(string(shown), m) {
			t.Errorf("what the engine returns holds %q", m)
		}
	}
}
