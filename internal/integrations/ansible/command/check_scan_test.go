// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"slices"
	"testing"
)

func TestScanSettings(t *testing.T) {
	vars, ids, files := scanSettings([]string{"-e", "a=1", "--extra-vars=@vars.yml", "-eb=2", "--vault-id", "prod@pw.txt",
		"--vault-password-file=pw2.txt", "--vault-pass-file", "pw3.txt", "-v", "--tags", "web"})
	if want := []string{"a=1", "@vars.yml", "b=2"}; !slices.Equal(vars, want) {
		t.Errorf("extra vars = %q, want %q", vars, want)
	}
	if want := []string{"prod@pw.txt"}; !slices.Equal(ids, want) {
		t.Errorf("vault ids = %q, want %q", ids, want)
	}
	if want := []string{"pw2.txt", "pw3.txt"}; !slices.Equal(files, want) {
		t.Errorf("vault files = %q, want %q", files, want)
	}
}

func TestSplitCheckArgsAttachedLimit(t *testing.T) {
	c, err := splitCheckArgs([]string{"site.yml", "-lweb:&eu"})
	if err != nil {
		t.Fatal(err)
	}
	if c.limit != "web:&eu" || len(c.extra) != 0 {
		t.Errorf("limit = %q, extra = %q", c.limit, c.extra)
	}
}
