// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/internal/encode"
	"github.com/opafra/lemano/internal/sibling"
)

// siblingFolder is the folder programs that extend lemano are run from:
// Options.SiblingDir, else the folder of the running executable.
func (a *app) siblingFolder() (string, error) {
	if a.opts.SiblingDir != "" {
		return a.opts.SiblingDir, nil
	}
	return sibling.Folder()
}

// siblingCall reports whether args ask for a sibling program rather than
// one of lemano's own commands: the first argument is a name that no
// command has. The core knows no names: whether a program of that name
// exists is only looked at when it is asked for.
func siblingCall(root *cobra.Command, args []string) (name string, rest []string, ok bool) {
	if len(args) == 0 || !sibling.ValidName(args[0]) {
		return "", nil, false
	}
	if args[0] == "help" || args[0] == "completion" {
		return "", nil, false
	}
	for _, c := range root.Commands() {
		if c.Name() == args[0] || c.HasAlias(args[0]) {
			return "", nil, false
		}
	}
	return args[0], args[1:], true
}

// runSibling runs lemano-name from the folder of this lemano and returns
// its exit code.
func (a *app) runSibling(name string, args []string) int {
	folder, err := a.siblingFolder()
	if err == nil {
		var code int
		code, err = sibling.Run(folder, name, args, sibling.Streams{In: a.opts.Stdin, Out: a.opts.Stdout, Err: a.opts.Stderr})
		if err == nil {
			return code
		}
	}
	var nf *sibling.NotFoundError
	json := encode.WantsJSON(args)
	if errors.As(err, &nf) {
		if json {
			_ = encode.WriteError(a.opts.Stderr, errorBody(usagef("unknown command %q: %s", name, nf), ExitUsage))
			return ExitUsage
		}
		_, _ = fmt.Fprintf(a.opts.Stderr, "error: unknown command %q: %s\nRun 'lemano --help' for usage.\n", name, nf)
		return ExitUsage
	}
	if json {
		_ = encode.WriteError(a.opts.Stderr, errorBody(err, ExitError))
		return ExitError
	}
	printError(a.opts.Stderr, "", err)
	return ExitError
}

// siblingsHelp lists the programs installed beside lemano, for the help.
func (a *app) siblingsHelp() string {
	folder, err := a.siblingFolder()
	if err != nil {
		return ""
	}
	names := sibling.List(folder)
	if len(names) == 0 {
		return ""
	}
	return "\nPrograms installed beside lemano, run as lemano NAME ...: " + strings.Join(names, ", ") + "\n"
}
