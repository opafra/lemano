// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package targets

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// addFixtureSeeds seeds the fuzzer with every fixture and a few inputs
// shaped to reach the edges: aliases, tags, flow styles, block scalars and
// non-Lemano documents.
func addFixtureSeeds(f *testing.F) {
	f.Helper()
	err := filepath.WalkDir("testdata", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path) //nolint:gosec // the fuzz seeds are the package's own testdata files
		if err != nil {
			return err
		}
		f.Add(b)
		return nil
	})
	if err != nil {
		f.Fatal(err)
	}
	for _, seed := range []string{
		"",
		"---\n---\n",
		connDoc(),
		connDoc("    credential: file:../keys/a", "    port: 22", "    timeouts: { connect: 1s }"),
		metaDoc("  labels: { a: &x b, c: *x, NO: off, 1.10: 1.10 }"),
		connDoc("    credential: |", "      -----BEGIN KEY-----"),
		connDoc("    host: !!str h"),
		connDoc("    other: &a [*a]"),
		connDoc("    other: ? [a]", "      : b"),
		"apiVersion: lemano.dev/v1alpha1\nkind: Nope\n",
		"apiVersion: lemano.dev/v1\n",
		"apiVersion: v1\nkind: ConfigMap\n---\n- a\n---\nscalar\n",
		"apiVersion: lemano.dev/v1alpha1\nkind: Target\nmetadata: {name: a}\nspec: {connector: {type: ssh, host: [}\n",
		"\xef\xbb\xbfapiVersion: lemano.dev/v1alpha1\n",
		"a: \x00\n",
		strings.Repeat("[", 100),
	} {
		f.Add([]byte(seed))
	}
}

// FuzzParse checks that any bytes are read in bounded time and memory
// without a panic, and that what comes back is consistent: errors are
// located and never empty, and every target returned is one the connector
// accepts and the schema's rules allow.
func FuzzParse(f *testing.F) {
	addFixtureSeeds(f)
	f.Fuzz(func(t *testing.T, data []byte) {
		got, err := Parse("fuzz.yaml", data)
		if err != nil {
			var errs Errors
			if !errors.As(err, &errs) || len(errs) == 0 {
				t.Fatalf("error %v is not a non-empty Errors", err)
			}
			if got != nil {
				t.Fatalf("targets returned with an error")
			}
			for _, e := range errs {
				if e.File != "fuzz.yaml" || e.Message == "" || e.Line < 0 || e.Column < 0 {
					t.Fatalf("malformed error %+v", e)
				}
			}
			return
		}

		seen := map[string]bool{}
		for _, tg := range got {
			if seen[tg.Name] {
				t.Fatalf("duplicate name %q in a successful parse", tg.Name)
			}
			seen[tg.Name] = true
			if tg.Name == "" || len(tg.Name) > 253 {
				t.Fatalf("bad name %q", tg.Name)
			}
			for k, v := range tg.Labels {
				if !validLabelName(k) || !validLabelValue(v) {
					t.Fatalf("bad label %q=%q", k, v)
				}
			}
			ct := tg.ToConnector()
			if err := ct.Validate(); err != nil {
				t.Fatalf("the connector rejects a loaded target: %v", err)
			}
			if tg.Connector.Type != ConnectorSSH || tg.Connector.Port < 1 || tg.Connector.Port > 65535 || tg.Connector.User == "" {
				t.Fatalf("bad connector %+v", tg.Connector)
			}
			if looksSecret(tg.Connector.Credential) || looksSecret(tg.Connector.Host) || looksSecret(tg.Connector.User) {
				t.Fatalf("a secret got through into %+v", tg.Connector)
			}
		}

		// The same bytes give the same targets.
		again, err := Parse("fuzz.yaml", data)
		if err != nil {
			t.Fatalf("second parse failed: %v", err)
		}
		if diff := cmp.Diff(got, again); diff != "" {
			t.Fatalf("parse is not deterministic (-first +second):\n%s", diff)
		}
	})
}
