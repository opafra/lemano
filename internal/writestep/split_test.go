// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package writestep

import (
	"bytes"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/kinds"
)

// The file helpers travel with the write step only: a discovery script,
// built from the helper library, cannot write a file.
func TestDiscoveryDoesNotCarryTheFileHelpers(t *testing.T) {
	set, err := kinds.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"lemano_write_file", "lemano_delete_file", "lemano_wf_"} {
		if strings.Contains(set.Helpers(), f) {
			t.Errorf("the helper library has %s", f)
		}
		if !strings.Contains(writeFileSh, f) {
			t.Errorf("the file helpers lack %s", f)
		}
	}
	script, err := Script(Request{Changes: []Change{Reload{Unit: "x.service"}}})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(script, []byte("lemano_wlib=")) {
		t.Error("the write step does not carry the file helpers")
	}
}
