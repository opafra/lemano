// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Command is the program Run starts to read the inventory, found on PATH.
const Command = "ansible-inventory"

// RunTimeout is how long ansible-inventory may run. A dynamic inventory
// asks a cloud API or a database, which takes seconds; a command that
// takes minutes is stuck.
const RunTimeout = 2 * time.Minute

// runTimeout is RunTimeout; tests shorten it.
var runTimeout = RunTimeout

// waitDelay bounds how long Run waits for the command's output after it
// was killed, in case something it started still holds the pipe.
const waitDelay = 5 * time.Second

// Query says what ansible-inventory is asked.
type Query struct {
	// Inventories are the -i values, passed through as given: a file, a
	// directory, a comma-separated host list or a plugin's source. Empty
	// means Ansible's own default (ansible.cfg, ANSIBLE_INVENTORY).
	Inventories []string
	// Limit is the --limit pattern; empty means every host.
	Limit string
	// VaultIDs are the --vault-id values and VaultPasswordFiles the
	// --vault-password-file values, as ansible-playbook takes them: they
	// decrypt the vaulted values of the inventory and its variable files.
	// Without them, Ansible's own settings apply (ansible.cfg,
	// ANSIBLE_VAULT_PASSWORD_FILE). The values are paths and labels, never
	// a password.
	VaultIDs           []string
	VaultPasswordFiles []string
}

// Args returns the arguments ansible-inventory is started with. The values
// are joined to their flags with '=' so that a value starting with '-'
// stays a value.
func (q Query) Args() []string {
	args := []string{"--list"}
	return append(args, q.selection()...)
}

// selection returns the arguments that choose the inventory and the hosts,
// common to every Ansible command Run starts.
func (q Query) selection() []string {
	var args []string
	for _, inv := range q.Inventories {
		args = append(args, "--inventory="+inv)
	}
	if q.Limit != "" {
		args = append(args, "--limit="+q.Limit)
	}
	for _, id := range q.VaultIDs {
		args = append(args, "--vault-id="+id)
	}
	for _, f := range q.VaultPasswordFiles {
		args = append(args, "--vault-password-file="+f)
	}
	return args
}

// Run starts ansible-inventory --list for q, parses what it prints, and
// then has Ansible evaluate the connection variables of the hosts (see
// [Evaluate]), so that templates and vault-encrypted values are resolved
// the way Ansible resolves them.
//
// The commands run with the caller's environment, so ansible.cfg, the
// ANSIBLE_* variables and the vault settings apply as they do for the
// user's own runs, with their standard input closed (/dev/null): they can
// never wait for a prompt. Each is stopped after a time limit. Nothing is
// recorded of what they print, whatever ansible.cfg says (see [ansibleEnv]):
// ansible-inventory prints every variable as it is written, plain-text
// passwords included.
//
// When one fails, the error carries its exit status and not its error
// output, which can quote lines of the inventory, passwords among them;
// the same command, run by hand, shows it.
func Run(ctx context.Context, q Query) (*Inventory, error) {
	if _, err := exec.LookPath(Command); err != nil {
		return nil, fmt.Errorf("%s was not found on PATH: install ansible-core, or save the output of "+
			"'ansible-inventory --list' on a machine that has it and use --from-json", Command)
	}
	// Its error output is read for the marks of a vault without a
	// password, and never shown.
	stderr := cappedBuffer{limit: maxFailureOutput}
	defer func() { clear(stderr.buf.Bytes()) }()
	out, status, err := executeCapturing(ctx, Command, q.Args(), ansibleEnv(), "", runTimeout, MaxInventorySize, &stderr)
	if err != nil {
		return nil, err
	}
	if status != 0 {
		if why := vaultProblem(stderr.buf.Bytes()); why != "" {
			return nil, fmt.Errorf("%s exited with status %d: %s", Command, status, why)
		}
		return nil, fmt.Errorf("%s exited with status %d; its error output is not shown here "+
			"because it can quote the inventory, passwords included: run %s to see it",
			Command, status, shownCommand(Command, q.Args()))
	}
	inv, err := Parse(bytes.NewReader(out))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", Command, err)
	}
	if err := Evaluate(ctx, q, inv); err != nil {
		return nil, err
	}
	return inv, nil
}

// execute runs a program found on PATH with the caller's environment plus
// env, its standard input closed and its standard error discarded, and
// returns what it wrote to standard output (at most [MaxInventorySize]
// bytes) and its exit status. It stops the program, and what the program
// started, when timeout passes or ctx is done.
func execute(ctx context.Context, name string, args, env []string, timeout time.Duration) (out []byte, status int, err error) {
	if _, err := exec.LookPath(name); err != nil {
		return nil, 0, fmt.Errorf("%s was not found on PATH: install ansible-core, or save the output of "+
			"'ansible-inventory --list' on a machine that has it and use --from-json", name)
	}
	return executeCapturing(ctx, name, args, env, "", timeout, MaxInventorySize, nil)
}

// timeoutError is the error of a program stopped after its time limit.
type timeoutError struct {
	name    string
	timeout time.Duration
}

func (e *timeoutError) Error() string {
	return fmt.Sprintf("%s did not finish in %s and was stopped", e.name, e.timeout)
}

// executeCapturing is execute with the folder to run in (empty for the
// caller's), the limit of the standard output given, and standard error
// written to stderr, which nil discards. What the
// program printed is wiped from memory when the program fails or is
// stopped: it can be a password.
func executeCapturing(ctx context.Context, name string, args, env []string, dir string, timeout time.Duration, limit int, stderr io.Writer) (out []byte, status int, err error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return nil, 0, fmt.Errorf("%s was not found on PATH", name)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	stdout := cappedBuffer{limit: limit}
	// The usual answer fits: growing would leave a copy of it behind.
	stdout.buf.Grow(min(limit, 16<<10))
	cmd := exec.CommandContext(ctx, path, args...) //nolint:gosec // G204: the programs are ansible-inventory and ansible, and the arguments are the operator's own inventory choices
	cmd.Stdout = &stdout
	cmd.Dir = dir
	cmd.Stderr = io.Discard // never shown: see Run
	if stderr != nil {
		cmd.Stderr = stderr
	}
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	cmd.WaitDelay = waitDelay
	configureProcess(cmd)

	runErr := cmd.Run()
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		clear(stdout.buf.Bytes())
		return nil, 0, &timeoutError{name: name, timeout: timeout}
	case ctx.Err() != nil:
		clear(stdout.buf.Bytes())
		return nil, 0, fmt.Errorf("%s was interrupted: %w", name, ctx.Err())
	case stdout.over:
		clear(stdout.buf.Bytes())
		return nil, 0, fmt.Errorf("%w: larger than %d MiB", ErrInventory, limit>>20)
	case runErr != nil:
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			return stdout.buf.Bytes(), ee.ExitCode(), nil
		}
		return nil, 0, fmt.Errorf("run %s: %w", name, runErr)
	}
	return stdout.buf.Bytes(), 0, nil
}

// shownCommand is the command line to run by hand for the same output.
func shownCommand(name string, args []string) string {
	parts := []string{name}
	for _, a := range args {
		parts = append(parts, shellQuote(a))
	}
	return strings.Join(parts, " ")
}

func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'\"\\$`!*?[](){}<>|&;#~") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// cappedBuffer keeps at most limit+1 bytes of what is written
// to it and drops the rest, so that a runaway command cannot fill memory.
type cappedBuffer struct {
	limit int
	buf   bytes.Buffer
	over  bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	room := c.limit + 1 - c.buf.Len()
	if room > 0 {
		c.buf.Write(p[:min(len(p), room)])
	}
	if c.buf.Len() > c.limit {
		c.over = true
	}
	return len(p), nil
}
