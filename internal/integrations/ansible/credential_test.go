// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func credentialGet(t *testing.T, request string) (credentialResponse, string, error) {
	t.Helper()
	var out bytes.Buffer
	err := CredentialGet(t.Context(), strings.NewReader(request), &out)
	var resp credentialResponse
	if err == nil {
		if jerr := json.Unmarshal(out.Bytes(), &resp); jerr != nil {
			t.Fatalf("the answer is not JSON: %v\n%s", jerr, out.String())
		}
	}
	return resp, out.String(), err
}

func TestCredentialGetAnswersBothPurposesFromOneRun(t *testing.T) {
	dir := fakePasswordAnsible(t, `
echo run >> "$0.runs"
printf '%s\n' "$@" > "$0.args"
printf '`+answer("Web_01", b64("login-pw"), b64("sudo-pw"))+`'
`)
	targetsDir := t.TempDir()
	ref := "ansible://Web_01?inventory=inv/hosts.yml"
	req, _ := json.Marshal(map[string]any{
		"reference": ref, "target": "web-01", "purposes": []string{"login", "sudo"}, "directory": targetsDir,
		"aFieldFromTheFuture": map[string]int{"x": 1},
	})
	resp, _, err := credentialGet(t, string(req))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Passwords["login"] != "login-pw" || resp.Passwords["sudo"] != "sudo-pw" || resp.Errors != nil {
		t.Errorf("response = %+v", resp)
	}
	runs, _ := os.ReadFile(filepath.Join(dir, AdHoc+".runs")) //nolint:gosec // G304: a test reads the files it wrote
	if string(runs) != "run\n" {
		t.Errorf("Ansible ran %q for the two passwords", runs)
	}
	// The relative inventory is read against the target file's folder.
	args, _ := os.ReadFile(filepath.Join(dir, AdHoc+".args")) //nolint:gosec // G304: a test reads the files it wrote
	if want := "--inventory=" + filepath.Join(targetsDir, "inv", "hosts.yml"); !strings.Contains(string(args), want) {
		t.Errorf("Ansible got %q, want %q among its arguments", args, want)
	}
}

func TestCredentialGetReportsWhatIsMissingPerPurpose(t *testing.T) {
	fakePasswordAnsible(t, `printf '`+answer("web", b64("login-pw"), "-")+`'`)
	resp, raw, err := credentialGet(t, `{"reference":"ansible://web","target":"t","purposes":["login","sudo"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Passwords["login"] != "login-pw" || resp.Passwords["sudo"] != "" || !strings.Contains(resp.Errors["sudo"], "ansible_become_password") {
		t.Errorf("response = %s", raw)
	}
}

func TestCredentialGetRefusesAnUnintelligibleRequest(t *testing.T) {
	fakePasswordAnsible(t, `printf 'ran'; exit 9`)
	const leaked = "p4ssw0rd-in-the-request"
	for name, req := range map[string]string{
		"not JSON":        `hello ` + leaked,
		"no reference":    `{"purposes":["login"]}`,
		"another scheme":  `{"reference":"vault://x","purposes":["login"]}`,
		"a bad reference": `{"reference":"ansible://a:b","purposes":["login"]}`,
		"no purpose":      `{"reference":"ansible://web","purposes":[]}`,
		"another purpose": `{"reference":"ansible://web","purposes":["root"]}`,
		"too large":       `{"reference":"ansible://web","purposes":["login"],"pad":"` + strings.Repeat("x", 70<<10) + `"}`,
	} {
		_, raw, err := credentialGet(t, req)
		if err == nil || raw != "" {
			t.Errorf("%s: err %v, output %q", name, err, raw)
			continue
		}
		if strings.Contains(err.Error(), leaked) {
			t.Errorf("%s: the error repeats the request: %v", name, err)
		}
	}
}

// A failure of Ansible reaches the caller as a reason per purpose that
// holds nothing Ansible printed.
func TestCredentialGetNeverRepeatsWhatAnsiblePrinted(t *testing.T) {
	const leaked = "s3cr3t-from-the-inventory"
	fakePasswordAnsible(t, `echo "'x' is undefined `+leaked+`" >&2; echo "`+leaked+`"; exit 2`)
	resp, raw, err := credentialGet(t, `{"reference":"ansible://web","target":"t","purposes":["login"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Errors["login"] == "" || strings.Contains(raw, leaked) {
		t.Errorf("response = %s", raw)
	}
}
