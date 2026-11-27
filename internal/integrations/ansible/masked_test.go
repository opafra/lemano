// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestEvaluateRefusesAMaskedValue(t *testing.T) {
	dir := fakeAnsible(t, "true")
	fakeAdHoc(t, dir, `printf '%s\n' 'web | SUCCESS => {' '    "msg": "{\"inventory_hostname\": \"web\", \"ansible_user\": \"ops\", \"ansible_private_key_file\": \"/tmp/$REDACTED$-e2e/key\"}"' '}'`)
	inv := &Inventory{Hosts: map[string]map[string]any{"web": {}}}

	err := Evaluate(context.Background(), Query{}, inv)

	if !errors.Is(err, ErrMasked) {
		t.Fatalf("error = %v, want ErrMasked", err)
	}
	if !strings.Contains(err.Error(), "host web") || strings.Contains(err.Error(), "/tmp/") {
		t.Errorf("the error should name the host and no value: %v", err)
	}
	if inv.Evaluated || inv.Values != nil || inv.Failed != nil {
		t.Errorf("nothing may be kept from a masked evaluation: %+v", inv)
	}
}

func TestEvaluateKeepsAValueThatLooksLikeNothingMasked(t *testing.T) {
	dir := fakeAnsible(t, "true")
	fakeAdHoc(t, dir, `printf '%s\n' 'web | SUCCESS => {' '    "msg": "{\"inventory_hostname\": \"web\", \"ansible_user\": \"redacted\"}"' '}'`)
	inv := &Inventory{Hosts: map[string]map[string]any{"web": {}}}
	if err := Evaluate(context.Background(), Query{}, inv); err != nil {
		t.Fatal(err)
	}
	if inv.Values["web"]["ansible_user"] != "redacted" {
		t.Errorf("values = %v", inv.Values)
	}
}

func TestPasswordRefusesAMaskedAnswer(t *testing.T) {
	for name, script := range map[string]string{
		// ansible-core hid the marker the answer starts with.
		"marker": `printf '%s\n' 'web | SUCCESS => {' '    "msg": "$REDACTED$-password:` + b64("p4ss") + `:-"' '}'`,
		// The password itself holds the placeholder.
		"value": `printf '` + answer("web", b64("a$REDACTED$b"), "-") + `'`,
	} {
		t.Run(name, func(t *testing.T) {
			fakePasswordAnsible(t, script)
			s, err := Password(t.Context(), passwordRequest("web", PurposeLogin, "hosts.yml"))
			if err == nil || !strings.Contains(err.Error(), "hid part of what it evaluated") {
				t.Fatalf("password = %q, error = %v", s, err)
			}
			if len(s) != 0 {
				t.Errorf("a secret was returned with the error: %q", s)
			}
		})
	}
}
