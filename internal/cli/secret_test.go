// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/client"
)

// runWith runs the CLI with stdin and a terminal reader.
func runWith(t *testing.T, fc *fakeClient, stdin string, read func(string) ([]byte, error), args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(t.Context(), args, Options{
		Stdout: &stdout, Stderr: &stderr, Stdin: strings.NewReader(stdin), ReadPassword: read,
		Getenv:    func(string) string { return "" },
		NewClient: func(client.Options) (client.Interface, error) { return fc, nil },
	})
	return code, stdout.String(), stderr.String()
}

func TestSecretSet(t *testing.T) {
	var got []string
	fc := &fakeClient{t: t, setSecret: func(r v1alpha1.SetSecretRequest) (*v1alpha1.SetSecretResponse, error) {
		got = append(got, string(r.Value))
		return &v1alpha1.SetSecretResponse{Name: r.Name, Replaced: len(got) > 1}, nil
	}}
	code, out, _ := runWith(t, fc, "s3cret-from-stdin\n", nil, "secret", "set", "lab/pw", "--from-stdin")
	if code != 0 || !strings.Contains(out, "Secret lab/pw stored; name it as secret://lab/pw") {
		t.Fatalf("exit %d: %s", code, out)
	}
	answers := [][]byte{[]byte("typed-1"), []byte("typed-1")}
	read := func(string) ([]byte, error) { a := answers[0]; answers = answers[1:]; return a, nil }
	code, out, _ = runWith(t, fc, "", read, "secret", "set", "lab/pw")
	if code != 0 || !strings.Contains(out, "replaced") {
		t.Fatalf("exit %d: %s", code, out)
	}
	if len(got) != 2 || got[0] != "s3cret-from-stdin" || got[1] != "typed-1" {
		t.Errorf("values = %q", got)
	}
	if strings.Contains(out, "typed-1") {
		t.Error("the value was printed")
	}

	answers = [][]byte{[]byte("one"), []byte("two")}
	if code, _, stderr := runWith(t, fc, "", read, "secret", "set", "lab/pw"); code != ExitUsage || !strings.Contains(stderr, "differ") {
		t.Errorf("two different values: exit %d, %s", code, stderr)
	}
	if code, _, stderr := runWith(t, fc, "", func(string) ([]byte, error) { return nil, errors.New("no terminal") }, "secret", "set", "x"); code == 0 || !strings.Contains(stderr, "no terminal") {
		t.Errorf("without a terminal: exit %d, %s", code, stderr)
	}
	if code, _, _ := runWith(t, fc, "", nil, "secret", "set", "x", "--from-stdin"); code != ExitUsage {
		t.Errorf("empty standard input: exit %d", code)
	}
	if code, _, _ := runWith(t, fc, "", nil, "secret", "set", "x", "value-as-argument"); code != ExitUsage {
		t.Errorf("a value given as an argument: exit %d", code)
	}
}

func TestSecretList(t *testing.T) {
	when := time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)
	fc := &fakeClient{t: t, listSecrets: func() (*v1alpha1.SecretList, error) {
		return &v1alpha1.SecretList{Items: []v1alpha1.SecretInfo{{Name: "lab/pw", CreatedAt: when, UpdatedAt: when}}}, nil
	}}
	code, out, _ := run(t, fc, "secret", "list")
	if code != 0 || !strings.Contains(out, "lab/pw") || !strings.Contains(out, "2026-10-27T09:00:00Z") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	code, out, _ = run(t, fc, "secret", "list", "-o", "json")
	if code != 0 || !strings.Contains(out, `"name": "lab/pw"`) || strings.Contains(out, "value") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}
