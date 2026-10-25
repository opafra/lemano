// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package kinds

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

var update = flag.Bool("update", false, "rewrite the expected output of the kinds' step tests")

// A step test is a folder kinds/<kind>/tests/<case>/ with:
//
//	case.json      the fake tools and links the case needs
//	root/          files the step reads, under LEMANO_ROOT (optional)
//	expected.json  the objects and errors the step must print
//
// The step runs with the helper library, LEMANO_ROOT set to a copy of
// root/, and a PATH holding only basic tools and the fake ones: a tool
// that is neither is missing.
type stepCase struct {
	Description string `json:"description"`
	// Tools maps a command name to the output its fake prints.
	Tools map[string]fakeTool `json:"tools"`
	// Links maps a path under root/ to the target of a symbolic link made
	// there (links are not kept in the repository as links).
	Links map[string]string `json:"links"`
	// Executable lists paths under root/ that are made executable (the
	// repository does not keep the mode of a file).
	Executable []string `json:"executable"`
}

type fakeTool struct {
	// Stdout names a file of the case folder printed on standard output.
	Stdout string `json:"stdout"`
	Exit   int    `json:"exit"`
}

type stepOutput struct {
	Objects []stepObject `json:"objects"`
	Errors  []stepError  `json:"errors"`
}

type stepObject struct {
	ID     string         `json:"id"`
	Status map[string]any `json:"status"`
}

type stepError struct {
	Scope   string `json:"scope"`
	Message string `json:"message"`
}

// basicTools are the commands a step may use without faking them.
var basicTools = []string{
	"sh", "awk", "sed", "grep", "base64", "tr", "sort", "cut", "uniq", "readlink", "cat",
	"wc", "head", "tail", "date", "find", "stat", "sha256sum", "id", "uname", "timeout",
	"env", "ls", "basename", "dirname", "xargs", "od", "printf",
}

func TestKindSteps(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the steps target Linux")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	set, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range set.All() {
		dir := filepath.Join("..", "..", "kinds", k.Dir, "tests")
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Errorf("kind %s has no tests folder: %v", k.Name, err)
			continue
		}
		n := 0
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			if _, err := os.Stat(filepath.Join(dir, e.Name(), "case.json")); err != nil {
				continue
			}
			n++
			t.Run(k.Name+"/"+e.Name(), func(t *testing.T) {
				runStepCase(t, set, k, filepath.Join(dir, e.Name()))
			})
		}
		if n == 0 {
			t.Errorf("kind %s has no step test", k.Name)
		}
	}
}

func runStepCase(t *testing.T, set *Set, k *Kind, dir string) {
	var c stepCase
	readJSON(t, filepath.Join(dir, "case.json"), &c)

	tmp := t.TempDir()
	bin := filepath.Join(tmp, "bin")
	root := filepath.Join(tmp, "root")
	if err := os.MkdirAll(bin, 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "root")); err == nil {
		if err := os.CopyFS(root, os.DirFS(filepath.Join(dir, "root"))); err != nil {
			t.Fatal(err)
		}
	} else if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatal(err)
	}
	// A mounted checkout may give every file every mode: files are made
	// plain, then the executable ones as the case lists them.
	if err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		return os.Chmod(p, 0o644) //nolint:gosec // a test file the step must find plain
	}); err != nil {
		t.Fatal(err)
	}
	for _, p := range c.Executable {
		if err := os.Chmod(filepath.Join(root, filepath.FromSlash(p)), 0o755); err != nil { //nolint:gosec // a test file the step must find executable
			t.Fatal(err)
		}
	}
	for link, target := range c.Links {
		p := filepath.Join(root, filepath.FromSlash(link))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range basicTools {
		if _, faked := c.Tools[name]; faked {
			continue
		}
		if p, err := exec.LookPath(name); err == nil {
			if err := os.Symlink(p, filepath.Join(bin, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, tool := range c.Tools {
		out, err := filepath.Abs(filepath.Join(dir, tool.Stdout))
		if err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\ncat '" + strings.ReplaceAll(out, "'", `'\''`) + "'\nexit " + itoa(tool.Exit) + "\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil { //nolint:gosec // a test's fake tool must be executable
			t.Fatal(err)
		}
	}

	// Scripts in the case's bin/ are fake tools that answer by their
	// arguments; they read the case's files through $LEMANO_CASE.
	caseDir, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fakes, err := os.ReadDir(filepath.Join(dir, "bin")); err == nil {
		for _, f := range fakes {
			b, err := os.ReadFile(filepath.Join(dir, "bin", f.Name())) //nolint:gosec // a fixture of the repository
			if err != nil {
				t.Fatal(err)
			}
			_ = os.Remove(filepath.Join(bin, f.Name()))
			if err := os.WriteFile(filepath.Join(bin, f.Name()), b, 0o755); err != nil { //nolint:gosec // a test's fake tool must be executable
				t.Fatal(err)
			}
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sh, _ := exec.LookPath("sh")
	cmd := exec.CommandContext(ctx, sh, "-c", "set -eu\n"+set.Helpers()+"\n"+k.ReadScript) //nolint:gosec // the embedded step under test
	cmd.Env = []string{
		"PATH=" + bin, "LC_ALL=C", "LEMANO_KIND=" + k.Name, "LEMANO_OP=discover",
		"LEMANO_ROOT=" + root, "LEMANO_COMMAND_TIMEOUT=60", "LEMANO_CASE=" + caseDir,
	}
	cmd.Stdin = nil
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	if err != nil {
		t.Fatalf("step failed: %v\nstderr:\n%s", err, stderr.String())
	}
	if stderr.Len() > 0 {
		t.Errorf("step wrote to standard error:\n%s", stderr.String())
	}
	got := parseStepOutput(t, k, stdout)

	expected := filepath.Join(dir, "expected.json")
	if *update {
		b, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(expected, append(b, '\n'), 0o644); err != nil { //nolint:gosec // a test fixture checked into the repository
			t.Fatal(err)
		}
		return
	}
	var want stepOutput
	readJSON(t, expected, &want)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("%s: output (-want +got):\n%s", c.Description, diff)
	}
}

// parseStepOutput reads the records a step printed: every line must be an
// O or E record of the kind, and every object must match the schema.
func parseStepOutput(t *testing.T, k *Kind, out []byte) stepOutput {
	t.Helper()
	fieldsOf := map[string][]Field{}
	var order []string
	res := stepOutput{Objects: []stepObject{}, Errors: []stepError{}}
	for i, line := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		switch {
		case f[0] == "O" && len(f) == 5 && f[1] == k.Name:
			id := decode64(t, i, f[2])
			if _, seen := fieldsOf[id]; !seen {
				order = append(order, id)
			}
			fieldsOf[id] = append(fieldsOf[id], Field{Name: f[3], Value: []byte(decode64(t, i, f[4]))})
		case f[0] == "E" && len(f) == 4 && f[1] == k.Name:
			res.Errors = append(res.Errors, stepError{Scope: decode64(t, i, f[2]), Message: decode64(t, i, f[3])})
		default:
			t.Errorf("line %d is not an O or E record of %s: %q", i+1, k.Name, line)
		}
	}
	for _, id := range order {
		status, err := k.DecodeStatus(fieldsOf[id])
		if err == nil {
			err = k.ValidateStatus(status)
		}
		if err != nil {
			t.Errorf("object %s: %v", id, err)
			continue
		}
		res.Objects = append(res.Objects, stepObject{ID: id, Status: jsonRound(t, status)})
	}
	sort.Slice(res.Objects, func(i, j int) bool { return res.Objects[i].ID < res.Objects[j].ID })
	return res
}

func decode64(t *testing.T, line int, s string) string {
	t.Helper()
	b, err := base64.StdEncoding.Strict().DecodeString(s)
	if err != nil {
		t.Errorf("line %d: a field is not base64", line+1)
	}
	return string(b)
}

// jsonRound gives a status the types it has once read back from JSON, so
// it compares with expected.json.
func jsonRound(t *testing.T, v map[string]any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // a fixture of the repository
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
