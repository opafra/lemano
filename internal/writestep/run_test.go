// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package writestep

import (
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/connector/fake"
)

func openFake(t *testing.T, resp fake.Response) (*fake.Connector, connector.Session) {
	t.Helper()
	c := fake.New()
	c.Add("t", fake.Host{Responses: []fake.Response{resp}})
	s, err := c.Open(t.Context(), connector.Target{Name: "t", Host: "t.example"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return c, s
}

func TestRunChecksTheAnswersAgainstTheRequest(t *testing.T) {
	req := Request{Changes: []Change{Write{Path: "/etc/x", Mode: "0644", Owner: "root", Group: "root", Expect: Absent, Content: []byte("x")}}}
	sha := sum([]byte("x"))
	out := "H\twrite\t1\t" + Version + "\nA\tW\t" + b64("/etc/x") + "\tapplied\t" + sha + "\t-\nZ\t1\n"

	c, s := openFake(t, fake.Response{Stdout: []byte(out)})
	res, err := Run(t.Context(), s, req, connector.SudoRequired)
	if err != nil {
		t.Fatal(err)
	}
	if a := res.Answers[0]; a.Status != Applied || a.SHA256 != sha {
		t.Errorf("%+v", a)
	}
	call := c.Calls()[0]
	if call.Sudo != connector.SudoRequired {
		t.Errorf("sudo mode %v", call.Sudo)
	}
	// The content is in the script, base64, never as plain text.
	if strings.Contains(string(call.Script), "'x'") || !strings.Contains(string(call.Script), "eA==") {
		t.Errorf("the script does not carry the content as base64")
	}

	for name, resp := range map[string]fake.Response{
		"cut off":      {Stdout: []byte("H\twrite\t1\t" + Version + "\n")},
		"wrong answer": {Stdout: []byte("H\twrite\t1\t" + Version + "\nA\tW\t" + b64("/etc/other") + "\tapplied\t-\t-\nZ\t1\n")},
		"no answer":    {Stdout: []byte("H\twrite\t1\t" + Version + "\nE\t" + b64("malformed write request") + "\nZ\t0\n")},
		"exit status":  {ExitStatus: 2, Stderr: []byte("boom\x1b[31m")},
	} {
		_, s := openFake(t, resp)
		_, err := Run(t.Context(), s, req, connector.SudoRequired)
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if strings.ContainsRune(err.Error(), 0x1b) {
			t.Errorf("%s: an escape sequence reached the error: %q", name, err)
		}
	}
}
