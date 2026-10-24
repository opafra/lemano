// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"bufio"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAppSpecificIDMatchesSystemd checks the derivation against values
// computed by systemd-id128 itself (see the header of the vector file).
func TestAppSpecificIDMatchesSystemd(t *testing.T) {
	f, err := os.Open(filepath.Join("testdata", "app_specific_ids.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	n := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cols := strings.Fields(line)
		if len(cols) != 4 {
			t.Fatalf("vector %q: want 4 columns", line)
		}
		app, err := ParseID128(cols[0])
		if err != nil {
			t.Fatalf("app ID %s: %v", cols[0], err)
		}
		base, err := ParseID128(cols[1])
		if err != nil {
			t.Fatalf("machine ID %s: %v", cols[1], err)
		}
		got, err := AppSpecificID(base, app)
		if err != nil {
			t.Fatalf("AppSpecificID(%s, %s): %v", cols[1], cols[0], err)
		}
		if got.String() != cols[2] {
			t.Errorf("AppSpecificID(%s, %s) = %s, systemd says %s", cols[1], cols[0], got, cols[2])
		}
		if h := hex.EncodeToString(got[:]); h != cols[3] {
			t.Errorf("AppSpecificID(%s, %s) = %s, systemd says %s", cols[1], cols[0], h, cols[3])
		}
		n++
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if n < 10 {
		t.Fatalf("read %d vectors, want at least 10", n)
	}
}

func TestLemanoAppID(t *testing.T) {
	want, err := ParseID128(AppID)
	if err != nil {
		t.Fatal(err)
	}
	if got := lemanoAppID(); got != want {
		t.Errorf("lemanoAppID() = %s, want %s", got, want)
	}
	if !want.isV4() {
		t.Error("AppID is not a version 4 UUID")
	}
}

func TestParseID128(t *testing.T) {
	want := ID128{0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef, 0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef}
	tests := []struct {
		in      string
		wantErr bool
	}{
		{"0123456789abcdef0123456789abcdef", false},
		{"0123456789ABCDEF0123456789ABCDEF", false},
		{"01234567-89ab-cdef-0123-456789abcdef", false},
		{"", true},
		{"uninitialized", true},
		{"0123456789abcdef0123456789abcde", true},
		{"0123456789abcdef0123456789abcdef0", true},
		{"0123456789abcdef0123456789abcdeg", true},
		{"01234567-89ab-cdef-0123_456789abcdef", true},
		{"0123456-789ab-cdef-0123-456789abcdef", true},
		{"0123456789abcdef0123456789abcdef\n", true},
	}
	for _, tt := range tests {
		got, err := ParseID128(tt.in)
		if tt.wantErr {
			if !errors.Is(err, ErrInvalidID) {
				t.Errorf("ParseID128(%q): got error %v, want ErrInvalidID", tt.in, err)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("ParseID128(%q) = %s, %v; want %s", tt.in, got, err, want)
		}
	}
}

func TestIDString(t *testing.T) {
	id, err := ParseID128("0123456789ABCDEF0123456789ABCDEF")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := id.String(), "01234567-89ab-cdef-0123-456789abcdef"; got != want {
		t.Errorf("String() = %s, want %s", got, want)
	}
}

func TestAppSpecificIDRefusesZero(t *testing.T) {
	if _, err := AppSpecificID(ID128{}, lemanoAppID()); !errors.Is(err, ErrInvalidID) {
		t.Errorf("got %v, want ErrInvalidID", err)
	}
}

func TestConvertRawWipesInput(t *testing.T) {
	tests := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{"00112233445566778899aabbccddeeff", "3d50e939-717c-4e54-89bc-a853ca72aff7", false},
		{"00112233-4455-6677-8899-aabbccddeeff", "3d50e939-717c-4e54-89bc-a853ca72aff7", false},
		{"00000000000000000000000000000000", "", true},
		{"not an id", "", true},
	}
	for _, tt := range tests {
		buf := []byte(tt.raw)
		got, err := convertRaw(buf)
		if (err != nil) != tt.wantErr {
			t.Errorf("convertRaw(%q): error %v, want error %v", tt.raw, err, tt.wantErr)
		}
		if err == nil && got.String() != tt.want {
			t.Errorf("convertRaw(%q) = %s, want %s", tt.raw, got, tt.want)
		}
		for i, c := range buf {
			if c != 0 {
				t.Errorf("convertRaw(%q) left byte %d of the raw ID in place", tt.raw, i)
				break
			}
		}
	}
}
