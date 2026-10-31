// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestBuildFirstBoot(t *testing.T) {
	with := func(fs ...fact) []byte {
		return debianStream(t, func(f []fact) []fact { return append(f, fs...) })
	}
	d := buildFrom(t, with(fact{FactFirstBoot, "1757275620"}, fact{FactFirstBootSource, FirstBootMachineID}), testInput())
	if want := (&FirstBoot{Time: 1757275620, Source: FirstBootMachineID}); !cmp.Equal(d.Facts.FirstBoot, want) {
		t.Errorf("first boot = %+v, want %+v", d.Facts.FirstBoot, want)
	}
	if err := validateDocument(t, compileSchema(t), d); err != nil {
		t.Errorf("document does not match the schema: %v", err)
	}
	// A rewrite of /etc/machine-id moves it: it is reported with the
	// pass, never a reason for a generation.
	if d.Facts.Counted().FirstBoot != nil || !IsVolatile(FactFirstBoot) || !IsVolatile(FactFirstBootSource) {
		t.Error("the first boot is counted")
	}
	// Without its source, or with an unknown one, the time says nothing.
	for _, fs := range [][]fact{
		{{FactFirstBoot, "1757275620"}},
		{{FactFirstBoot, "1757275620"}, {FactFirstBootSource, "guess"}},
		{{FactFirstBoot, "soon"}, {FactFirstBootSource, FirstBootMachineID}},
	} {
		if d := buildFrom(t, with(fs...), testInput()); d.Facts.FirstBoot != nil {
			t.Errorf("%v: first boot = %+v, want none", fs, d.Facts.FirstBoot)
		}
	}
	if d := buildFrom(t, debianStream(t, nil), testInput()); d.Facts.FirstBoot != nil {
		t.Errorf("no fact: first boot = %+v", d.Facts.FirstBoot)
	}
}
