// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/client"
	"github.com/opafra/lemano/internal/encode"
	"github.com/opafra/lemano/internal/term"
)

// Options are what the CLI needs from its environment.
type Options struct {
	// Version is the release version, set at build time.
	Version string
	// Stdout receives data; Stderr receives messages, errors and logs.
	Stdout, Stderr io.Writer
	// Stdin is read by secret set --from-stdin and by the questions of
	// revert; nil means no input.
	Stdin io.Reader
	// StdinIsTerminal reports whether Stdin is a terminal someone can
	// answer on; nil means checking Stdin itself.
	StdinIsTerminal func() bool
	// ReadPassword reads a value from the terminal without echo; nil
	// means the controlling terminal.
	ReadPassword func(prompt string) ([]byte, error)
	// Getenv reads environment variables; nil means os.Getenv.
	Getenv func(string) string
	// SiblingDir is the folder programs that extend lemano (lemano-NAME)
	// are run from; empty means the folder of the running executable.
	SiblingDir string
	// NewClient makes the client commands use; nil means
	// client.NewLocal.
	NewClient func(client.Options) (client.Interface, error)
}

// Main runs the CLI with the process's arguments and environment and
// returns the exit code. Ctrl-C (SIGINT) and SIGTERM cancel the running
// command, which then records what it can and stops.
func Main(version string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return Run(ctx, os.Args[1:], Options{Version: version, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr})
}

// Run runs the CLI with args (without the program name) and returns the
// exit code.
func Run(ctx context.Context, args []string, opts Options) int {
	if opts.Getenv == nil {
		opts.Getenv = os.Getenv
	}
	if opts.NewClient == nil {
		opts.NewClient = client.NewLocal
	}
	if opts.Stdin == nil {
		opts.Stdin = strings.NewReader("")
	}
	if opts.StdinIsTerminal == nil {
		f, isFile := opts.Stdin.(*os.File)
		opts.StdinIsTerminal = func() bool { return isFile && term.IsTerminal(f) }
	}
	a := &app{opts: opts, args: args}
	root := a.rootCommand()
	if name, rest, ok := siblingCall(root, args); ok {
		return a.runSibling(name, rest)
	}
	if wantsHelp(args) {
		root.Long += a.siblingsHelp()
	}
	root.SetArgs(args)
	root.SetOut(streamWriter{opts.Stdout, a})
	root.SetErr(streamWriter{opts.Stderr, a})
	err := root.ExecuteContext(ctx)
	if a.client != nil {
		if cerr := a.client.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}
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
		// Already reported by the command, in its document.
	case encode.WantsJSON(args):
		// One JSON object on standard error, instead of the lines
		// "error:" and "hint:".
		_ = encode.WriteError(opts.Stderr, errorBody(err, code))
	default:
		stderr := streamWriter{opts.Stderr, a}
		printError(stderr, "", err)
		if code == ExitUsage {
			_, _ = fmt.Fprintln(stderr, "Run 'lemano --help' for usage.")
		}
	}
	return code
}

// Command returns the root of the command tree, to write its reference
// pages from. Nothing is run.
func Command(version string) *cobra.Command {
	return (&app{opts: Options{Version: version}}).rootCommand()
}

// wantsHelp reports whether args may print the root command's help.
func wantsHelp(args []string) bool {
	if len(args) == 0 || args[0] == "help" {
		return true
	}
	return len(args) == 1 && (args[0] == "--help" || args[0] == "-h")
}

// app holds what the commands share during one run.
type app struct {
	opts Options
	// Persistent flags.
	storePath string
	logLevel  string
	sshConfig string
	// passwordPrompt and sudoPasswordPrompt ask for the passwords of
	// targets whose files name none.
	passwordPrompt, sudoPasswordPrompt bool
	// noColor is --no-color.
	noColor bool
	// args are the command line, as given.
	args []string
	// started is set once a command's own code runs.
	started bool
	client  client.Interface
}

func (a *app) rootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "lemano",
		Short: "Discover Linux servers over SSH and keep their history",
		Example: `  lemano init
  lemano discover -f targets/
  lemano diff web-07 0 1`,
		Long: `Lemano discovers the state of Linux servers over SSH, without installing
anything on them, and keeps it as numbered, hash-chained generations in a
local encrypted store. It shows what changed and verifies the history.
Only lemano revert writes on a server: it puts files and kernel
parameters back to how a generation recorded them (and lemano target
end-trial finishes a trial a revert left).

Exit codes:
  0    success
  1    other error; a revert cancelled, or a trial not kept
  2    usage: unknown command or flag, missing argument, invalid selector
  3    connection: a target could not be reached (also the fresh login
       after a revert trial's write)
  4    host identity: unknown or changed host key, fingerprint mismatch,
       or a changed machine identity
  5    lock held: another command holds a target's lock
  6    integrity: the recorded history does not verify
  7    partial: a pass completed but could not read everything (on a
       target with privilege: user, what it cannot read for lack of
       privilege is skipped (needs root) and does not count); also
       revert, when a change was not applied (a file changed since the
       preview, a failed validation); programs that extend lemano use it
       for their own partial results
  8    changed: only with --detailed-exitcode: discover, when at least one
       generation was written and nothing failed; summary, when at least
       one target needs attention
  9    confirmation required: a revert that would write has nobody to
       approve it (no terminal, or -o json); it showed its plan, wrote
       nothing, and the error holds the command that approves it
  130  interrupted
With several targets the highest failure code is returned, and a failure
always takes precedence over 8. New codes may be added;
treat any code not listed here as a failure.`,
		SilenceErrors: true,
		SilenceUsage:  true,
		// No completion command for now: one command fewer to document.
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
		PersistentPreRunE: func(*cobra.Command, []string) error {
			a.started = true
			return a.checkLogLevel()
		},
	}
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return &usageError{msg: err.Error()} })
	pf := root.PersistentFlags()
	pf.StringVar(&a.storePath, "store", "", "path of the store (default $"+client.EnvStore+", else $XDG_DATA_HOME/lemano/lemano.db)")
	pf.StringVar(&a.logLevel, "log-level", "warn", "log level on standard error: debug, info, warn or error")
	pf.BoolVar(&a.passwordPrompt, "password-prompt", false, "ask on the terminal for the login password of each target whose file names none")
	pf.BoolVar(&a.sudoPasswordPrompt, "sudo-password-prompt", false, "ask on the terminal for the sudo password of each target whose file names none")
	pf.BoolVar(&a.noColor, "no-color", false, "never colour the text (colour is also off when $NO_COLOR is set, when $TERM is dumb and when the output is not a terminal; $FORCE_COLOR turns it on, over $NO_COLOR)")
	pf.StringVar(&a.sshConfig, "ssh-config", "", "ssh configuration file that targets' connection settings are read from, or none to read none (default $"+client.EnvSSHConfig+", else the files ssh reads)")

	root.AddCommand(
		a.initCommand(),
		a.versionCommand(),
		a.discoverCommand(),
		a.stateCommand(),
		a.historyCommand(),
		a.diffCommand(),
		a.summaryCommand(),
		a.revertCommand(),
		a.baselineCommand(),
		a.verifyCommand(),
		a.unlockCommand(),
		a.targetCommand(),
		a.secretCommand(),
	)
	return root
}

func (a *app) checkLogLevel() error {
	if _, err := parseLevel(a.logLevel); err != nil {
		return err
	}
	return nil
}

func parseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, usagef("invalid --log-level %q: want debug, info, warn or error", s)
}

// getClient returns the client, making it on first use from the flags.
func (a *app) getClient() (client.Interface, error) {
	if a.client != nil {
		return a.client, nil
	}
	level, err := parseLevel(a.logLevel)
	if err != nil {
		return nil, err
	}
	logger := slog.New(slog.NewTextHandler(a.opts.Stderr, &slog.HandlerOptions{Level: level}))
	c, err := a.opts.NewClient(client.Options{
		StorePath: a.storePath,
		SSHConfig: a.sshConfig,

		PasswordPrompt:     a.passwordPrompt,
		SudoPasswordPrompt: a.sudoPasswordPrompt,
		HelperDir:          a.opts.SiblingDir,
		EngineVersion:      a.opts.Version,
		Logger:             logger,
		Getenv:             a.opts.Getenv,
	})
	if err != nil {
		return nil, err
	}
	a.client = c
	return c, nil
}

// exactArgs is cobra.ExactArgs with a usage error and the names of the
// expected arguments.
func exactArgs(names ...string) cobra.PositionalArgs {
	return func(_ *cobra.Command, args []string) error {
		if len(args) != len(names) {
			return usagef("want %d argument(s): %s; got %d", len(names), strings.Join(names, " "), len(args))
		}
		return nil
	}
}
