// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package command is the command line of lemano-ansible, the program run
// as "lemano ansible".
package command

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/client"
	"github.com/opafra/lemano/internal/encode"
	"github.com/opafra/lemano/internal/exitcode"
	"github.com/opafra/lemano/internal/integrations/ansible"
	"github.com/opafra/lemano/internal/term"
)

// Exit codes. They are the codes lemano itself uses (see package
// exitcode for what each means).
const (
	ExitOK           = exitcode.OK
	ExitError        = exitcode.Error
	ExitUsage        = exitcode.Usage
	ExitConnection   = exitcode.Connection
	ExitIdentity     = exitcode.Identity
	ExitPartial      = exitcode.Partial
	ExitChanged      = exitcode.Changed
	ExitConfirmation = exitcode.Confirmation
	ExitInterrupted  = exitcode.Interrupted
)

// Options are what the commands need from their environment.
type Options struct {
	// Version is the release version, set at build time.
	Version string
	// Stdout receives data; Stderr receives messages and errors.
	Stdout, Stderr io.Writer
	// Stdin is read by credential get.
	Stdin io.Reader
	// StdinIsTerminal reports whether Stdin is a terminal someone can
	// answer on; nil means checking Stdin itself.
	StdinIsTerminal func() bool
	// Import runs an import; nil means [RunImport].
	Import func(ctx context.Context, req ImportRequest) (*ImportResponse, error)
	// NewClient makes the client record uses; nil means a local client
	// of the default store.
	NewClient func() (client.Interface, error)
	// ReadInventory reads a run's inventory for record; nil means
	// [ansible.RunInventory].
	ReadInventory func(ctx context.Context, q ansible.Query, cwd, home string) (*ansible.Result, error)
	// RunCore runs lemano with args, env added to its environment; nil
	// means the lemano installed beside this program, with this
	// program's standard streams.
	RunCore func(ctx context.Context, args []string, env []string) error
	// ConfiguredVault returns the vault settings ansible.cfg and the
	// environment give; nil means [ansible.ConfiguredVault].
	ConfiguredVault func(ctx context.Context, dir string) ansible.VaultConfig
	// Scan scans a playbook before a check; nil means [ansible.Scan].
	Scan func(ctx context.Context, req ansible.ScanRequest, dir string) (*ansible.ScanResult, error)
	// RunPlaybook runs ansible-playbook with args and env added to the
	// environment, and returns its exit status; nil runs the one on
	// PATH.
	RunPlaybook func(ctx context.Context, args, env []string) (int, error)
	// ConfiguredCallbacks returns the callbacks ansible.cfg enables;
	// nil means [ansible.ConfiguredCallbacks].
	ConfiguredCallbacks func(ctx context.Context, dir string) []string
	// ReadPassword reads a value from the terminal without echo; nil
	// means the controlling terminal.
	ReadPassword func(prompt string) ([]byte, error)
}

// Main runs the command line with the process's arguments and returns the
// exit code. Ctrl-C and SIGTERM cancel the running command.
func Main(version string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return Run(ctx, os.Args[1:], Options{Version: version, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr})
}

// Run runs the command line with args (without the program name) and
// returns the exit code.
func Run(ctx context.Context, args []string, opts Options) int {
	if opts.Stdin == nil {
		opts.Stdin = strings.NewReader("")
	}
	if opts.Import == nil {
		opts.Import = RunImport
	}
	a := &app{opts: opts}
	root := a.rootCommand()
	// The program is the command "ansible" of lemano: its usage says so.
	root.SetArgs(append([]string{"ansible"}, args...))
	root.SetOut(opts.Stdout)
	root.SetErr(opts.Stderr)
	err := root.ExecuteContext(ctx)
	if err == nil {
		return ExitOK
	}
	code := exitCode(err)
	if !a.started && code == ExitError {
		// Cobra failed before any command ran: an unknown command or a
		// bad flag.
		code = ExitUsage
	}
	var ee *exitError
	reported := errors.As(err, &ee) && ee.msg == ""
	switch {
	case reported:
		// Already reported by the command, in its output.
	case encode.WantsJSON(args):
		// One JSON object on standard error, instead of the line "error:".
		_ = encode.WriteError(opts.Stderr, errorBody(err, code))
	default:
		_, _ = fmt.Fprintf(opts.Stderr, "error: %s\n", err)
		var ae *v1alpha1.Error
		if errors.As(err, &ae) {
			if h := exitcode.Hint(ae); h != "" {
				_, _ = fmt.Fprintf(opts.Stderr, "hint: %s\n", h)
			}
		}
		if code == ExitUsage {
			_, _ = fmt.Fprintln(opts.Stderr, "Run 'lemano ansible --help' for usage.")
		}
	}
	return code
}

// errorBody describes a failure for the error object of -o json.
func errorBody(err error, code int) encode.ErrorBody {
	b := encode.ErrorBody{Message: err.Error(), ExitCode: code}
	var ae *v1alpha1.Error
	if errors.As(err, &ae) {
		b.Reason, b.Target, b.Hint = string(ae.Reason), ae.Target, exitcode.Hint(ae)
	} else {
		b.Reason = string(exitcode.ReasonFor(code))
	}
	if code == ExitUsage && b.Hint == "" {
		b.Hint = "Run 'lemano ansible --help' for usage."
	}
	return b
}

type app struct {
	opts    Options
	started bool
}

// Command returns the root of the command tree, whose one command is
// "ansible", to write the reference pages from. Nothing is run.
func Command(version string) *cobra.Command {
	return (&app{opts: Options{Version: version}}).rootCommand()
}

// stdinIsTerminal reports whether there is a terminal to ask on.
func (a *app) stdinIsTerminal() bool {
	if a.opts.StdinIsTerminal != nil {
		return a.opts.StdinIsTerminal()
	}
	f, isFile := a.opts.Stdin.(*os.File)
	return isFile && term.IsTerminal(f)
}

func (a *app) rootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:           "lemano",
		Short:         "The Ansible integration of lemano",
		Version:       a.opts.Version,
		SilenceErrors: true,
		SilenceUsage:  true,
		// No completion command for now: one command fewer to document.
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
		PersistentPreRun:  func(*cobra.Command, []string) { a.started = true },
	}
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return &usageError{msg: err.Error()} })
	ansible := &cobra.Command{
		Use:   "ansible",
		Short: "Use Ansible inventories and passwords with lemano",
		Example: `  lemano ansible import -i inventories/prod/hosts.yml --out targets/prod.yaml
  lemano ansible check site.yml -i inventories/prod/hosts.yml
  lemano ansible discover -i inventories/prod/hosts.yml`,
		Long: `The Ansible integration of lemano. It is a program of its own, installed
beside lemano and run as "lemano ansible": lemano itself knows nothing
of Ansible.

Write this program's flags after "ansible": lemano passes on what follows
the name and nothing before it, so "lemano --store FILE ansible ..." does
not reach it. Use the environment instead (LEMANO_STORE).

Exit codes are lemano's: 0 success, 1 other error, 2 usage (also unsafe
tasks a check refused), 7 partial (an import in which a host could not
be imported, a check in which a host could not be compared), 8 with
check --detailed-exitcode, something drifted, missing or forgotten, 130
interrupted.`,
		Args: exactArgs(),
		RunE: func(*cobra.Command, []string) error {
			return usagef("ansible needs a subcommand: import")
		},
	}
	ansible.AddCommand(a.importCommand(), a.credentialCommand(), a.recordCommand(), a.checkCommand(), a.checkResultsCommand(), a.exportCommand(), a.codifyCommand())
	ansible.AddCommand(a.wrapCommands()...)
	root.AddCommand(ansible)
	return root
}

// credentialCommand is the credential helper of the ansible:// references
// of target files (docs/reference/lemano/credential-helpers.md).
func (a *app) credentialCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:    "credential",
		Short:  "The credential helper of ansible:// password references",
		Hidden: true,
		Args:   exactArgs(),
		RunE: func(*cobra.Command, []string) error {
			return usagef("credential needs a subcommand: get")
		},
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "get",
		Short: "Answer a request for passwords, read as JSON on standard input",
		Long: `Read one request of the credential helper protocol on standard input and
print the answer as JSON on standard output. lemano runs this when it
needs the password an ansible:// reference of a target file names; it is
not meant to be run by hand.`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return ansible.CredentialGet(cmd.Context(), a.opts.Stdin, cmd.OutOrStdout())
		},
	})
	return cmd
}

// Output formats for -o.
const (
	outputTable = encode.Table
	outputJSON  = encode.JSON
	outputYAML  = encode.YAML
)

func addOutputFlag(cmd *cobra.Command, p *string) {
	cmd.Flags().StringVarP(p, "output", "o", outputTable, "output format: json or yaml (default: a table for people)")
}

func checkOutput(format string) error {
	switch format {
	case outputTable, outputJSON, outputYAML:
		return nil
	}
	return usagef("invalid --output %q: want json or yaml", format)
}

func printObject(w io.Writer, format string, v any) error { return encode.Object(w, format, v) }

// usageError is a mistake on the command line.
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error {
	return &usageError{msg: fmt.Sprintf(format, args...)}
}

// exitError carries an exit code for a failure already reported.
type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }

func exitCode(err error) int {
	var ue *usageError
	var ee *exitError
	switch {
	case err == nil:
		return ExitOK
	case errors.As(err, &ee):
		return ee.code
	case errors.As(err, &ue):
		return ExitUsage
	}
	// An error of the API gets the code lemano gives its reason.
	var ae *v1alpha1.Error
	if errors.As(err, &ae) {
		return exitcode.ForReason(ae.Reason)
	}
	return ExitError
}

func exactArgs(names ...string) cobra.PositionalArgs {
	return func(_ *cobra.Command, args []string) error {
		if len(args) != len(names) {
			return usagef("want %d argument(s): %s; got %d", len(names), strings.Join(names, " "), len(args))
		}
		return nil
	}
}
