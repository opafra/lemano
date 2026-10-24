// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package crypto

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Every test here works under t.TempDir and never touches the real
// configuration directory.

// testKeyFile creates a key file in a temporary directory and returns a
// provider for it.
func testKeyFile(t *testing.T) KeyFileProvider {
	t.Helper()
	path := filepath.Join(t.TempDir(), "key")
	if err := GenerateKeyFile(context.Background(), path); err != nil {
		t.Fatalf("GenerateKeyFile: %v", err)
	}
	return KeyFileProvider{Path: path}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// sequentialKey holds the bytes 0x00 to 0x1f.
func sequentialKey() []byte {
	k := make([]byte, KeySize)
	for i := range k {
		k[i] = byte(i)
	}
	return k
}

// sequentialKeyText is sequentialKey in the key file format, computed with
// the BIP 173 reference algorithm independently of this package.
const sequentialKeyText = "LEMANO-KEY-1QQQSYQCYQ5RQWZQFPG9SCRGWPUGPZYSNZS23V9CCRYDPK8QARC0SD74F88\n"

func TestGenerateKeyFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "config", "lemano")
	path := filepath.Join(dir, "key")
	ctx := context.Background()

	if err := GenerateKeyFile(ctx, path); err != nil {
		t.Fatalf("GenerateKeyFile: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Errorf("key file mode = %04o, want 0600", got)
		}
		dirInfo, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := dirInfo.Mode().Perm(); got != 0o700 {
			t.Errorf("key directory mode = %04o, want 0700", got)
		}
	}

	first := readFile(t, path)
	text := string(first)
	if len(text) != len(sequentialKeyText) || !strings.HasPrefix(text, "LEMANO-KEY-1") ||
		!strings.HasSuffix(text, "\n") || strings.Count(text, "\n") != 1 || strings.ToUpper(text) != text {
		t.Errorf("key file is not one uppercase LEMANO-KEY-1 line of %d bytes (got %d bytes)", len(sequentialKeyText), len(text))
	}
	key, err := decodeKeyFile(first)
	if err != nil {
		t.Fatalf("decode the generated key file: %v", err)
	}
	if bytes.Equal(key, make([]byte, KeySize)) {
		t.Error("key file holds only zero bytes")
	}

	err = GenerateKeyFile(ctx, path)
	if !errors.Is(err, ErrKeyFileExists) {
		t.Errorf("second GenerateKeyFile: err = %v, want ErrKeyFileExists", err)
	}
	if !bytes.Equal(first, readFile(t, path)) {
		t.Error("second GenerateKeyFile changed the existing key")
	}

	other := filepath.Join(dir, "other-key")
	if err := GenerateKeyFile(ctx, other); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(first, readFile(t, other)) {
		t.Error("two generated keys are equal")
	}
}

func TestGenerateKeyFileRefusesSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere")
	path := filepath.Join(dir, "key")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if err := GenerateKeyFile(context.Background(), path); !errors.Is(err, ErrKeyFileExists) {
		t.Errorf("err = %v, want ErrKeyFileExists", err)
	}
	if _, err := os.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the link's target was created (Lstat err = %v)", err)
	}
}

func TestKeyFileFormat(t *testing.T) {
	got, err := encodeKeyFile(sequentialKey())
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != sequentialKeyText {
		t.Errorf("encodeKeyFile = %q, want %q", got, sequentialKeyText)
	}
	line := strings.TrimSuffix(sequentialKeyText, "\n")
	accepted := map[string]string{
		"as written": sequentialKeyText,
		"lowercase":  strings.ToLower(sequentialKeyText),
		"no newline": line,
		"CRLF":       line + "\r\n",
	}
	for name, text := range accepted {
		t.Run(name, func(t *testing.T) {
			key, err := decodeKeyFile([]byte(text))
			if err != nil {
				t.Fatalf("decodeKeyFile: %v", err)
			}
			if !bytes.Equal(key, sequentialKey()) {
				t.Errorf("decoded key = %x, want %x", key, sequentialKey())
			}
		})
	}
	if _, err := encodeKeyFile(make([]byte, 16)); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("encode a short key: err = %v, want ErrInvalidKey", err)
	}
}

func TestKeyFileRejected(t *testing.T) {
	line := strings.TrimSuffix(sequentialKeyText, "\n")
	short, err := convertBits(make([]byte, 31), 8, 5, true)
	if err != nil {
		t.Fatal(err)
	}
	shortText, err := bech32Encode(keyFileHRP, short)
	if err != nil {
		t.Fatal(err)
	}
	rejected := map[string]string{
		"empty":           "",
		"raw 32 bytes":    string(sequentialKey()),
		"mixed case":      "lemano-KEY-" + line[len("LEMANO-KEY-"):],
		"other prefix":    "AGE-SECRET-KEY-1GFPYYSJZGFPYYSJZGFPYYSJZGFPYYSJZGFPYYSJZGFPYYSJZGFPQ4EGAEX\n",
		"31-byte key":     strings.ToUpper(shortText) + "\n",
		"two lines":       sequentialKeyText + sequentialKeyText,
		"leading space":   " " + sequentialKeyText,
		"trailing space":  line + " \n",
		"checksum cut":    line[:len(line)-1] + "\n",
		"extra character": line + "Q\n",
		"hex instead":     "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f\n",
	}
	for name, text := range rejected {
		t.Run(name, func(t *testing.T) {
			key, err := decodeKeyFile([]byte(text))
			if !errors.Is(err, ErrInvalidKey) {
				t.Errorf("err = %v, want ErrInvalidKey", err)
			}
			if key != nil {
				t.Error("a key was returned with the error")
			}
			if err != nil && len(text) > 20 && strings.Contains(strings.ToLower(err.Error()), strings.ToLower(text[12:20])) {
				t.Error("error message quotes the key file")
			}
		})
	}
}

// TestKeyFileChecksumCatchesTypos changes each data character in turn to
// every other character of the alphabet; the checksum rejects each one.
func TestKeyFileChecksumCatchesTypos(t *testing.T) {
	line := strings.TrimSuffix(sequentialKeyText, "\n")
	alphabet := strings.ToUpper(bech32Charset)
	for i := len("LEMANO-KEY-1"); i < len(line); i++ {
		for _, c := range []byte(alphabet) {
			if c == line[i] {
				continue
			}
			typo := line[:i] + string(c) + line[i+1:] + "\n"
			if _, err := decodeKeyFile([]byte(typo)); !errors.Is(err, ErrInvalidKey) {
				t.Fatalf("character %d changed to %q: err = %v, want ErrInvalidKey", i, c, err)
			}
		}
	}
}

func TestKeyFileProvider(t *testing.T) {
	ctx := context.Background()
	p := testKeyFile(t)
	want, err := decodeKeyFile(readFile(t, p.Path))
	if err != nil {
		t.Fatal(err)
	}
	key, meta, err := p.Provide(ctx, nil)
	if err != nil {
		t.Fatalf("Provide: %v", err)
	}
	if !bytes.Equal(key, want) {
		t.Error("Provide returned another key than the file holds")
	}
	if meta != nil {
		t.Errorf("Provide returned metadata %q, want none", meta)
	}

	r := newTestKeyring(t, p)
	id, sealed := mustSeal(t, r, "content")
	mustOpen(t, openTestKeyring(t, r.Sealed(), p, nil), id, sealed, "content")
}

func TestKeyFileProviderErrors(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	write := func(name, data string, mode os.FileMode) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	tests := []struct {
		name     string
		path     string
		meta     []byte
		wantErr  error
		unixOnly bool
	}{
		{name: "missing", path: filepath.Join(dir, "missing"), wantErr: fs.ErrNotExist},
		{name: "raw 32 bytes", path: write("raw", string(sequentialKey()), 0o600), wantErr: ErrInvalidKey},
		{name: "empty", path: write("empty", "", 0o600), wantErr: ErrInvalidKey},
		{name: "oversized", path: write("big", strings.Repeat("Q", maxKeyFileSize+1), 0o600), wantErr: ErrInvalidKey},
		{name: "directory", path: dir, wantErr: ErrInvalidKey},
		{name: "group readable", path: write("group", sequentialKeyText, 0o640), wantErr: ErrKeyFilePermissions, unixOnly: true},
		{name: "world readable", path: write("world", sequentialKeyText, 0o604), wantErr: ErrKeyFilePermissions, unixOnly: true},
		{name: "metadata given", path: write("meta", sequentialKeyText, 0o600), meta: []byte("{}"), wantErr: ErrInvalidMetadata},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.unixOnly && runtime.GOOS == "windows" {
				t.Skip("Windows does not report Unix permission bits")
			}
			key, _, err := KeyFileProvider{Path: tt.path}.Provide(ctx, tt.meta)
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("err = %v, want %v", err, tt.wantErr)
			}
			if key != nil {
				t.Error("a key was returned with the error")
			}
		})
	}

	good := write("good", sequentialKeyText, 0o600)
	key, _, err := KeyFileProvider{Path: good}.Provide(ctx, nil)
	if err != nil {
		t.Fatalf("a valid key file: %v", err)
	}
	if !bytes.Equal(key, sequentialKey()) {
		t.Errorf("key = %x, want %x", key, sequentialKey())
	}
}

func TestDefaultKeyPath(t *testing.T) {
	home := t.TempDir()
	xdg := filepath.Join(t.TempDir(), "xdg")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows

	tests := []struct {
		name string
		xdg  string
		want string
	}{
		{"XDG_CONFIG_HOME set", xdg, filepath.Join(xdg, "lemano", "key")},
		{"XDG_CONFIG_HOME unset", "", filepath.Join(home, ".config", "lemano", "key")},
		{"XDG_CONFIG_HOME relative", "relative/dir", filepath.Join(home, ".config", "lemano", "key")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", tt.xdg)
			got, err := DefaultKeyPath()
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("DefaultKeyPath = %q, want %q", got, tt.want)
			}
		})
	}
}
