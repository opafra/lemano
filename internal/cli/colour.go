// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"io"
	"os"

	"github.com/opafra/lemano/internal/cli/style"
	"github.com/opafra/lemano/internal/term"
)

// streamWriter is an output stream of the command that knows whether text
// written to it is coloured. The print functions ask it through [styleOf],
// so a writer that is not one (a test's buffer) is plain. The answer is
// given when asked, not when the writer is made, because --no-color is
// known only after the flags are read.
type streamWriter struct {
	io.Writer
	a *app
}

// Style is the style of the stream.
func (w streamWriter) Style() style.Style {
	if wantsMachineOutput(w.a.args) {
		return style.Plain
	}
	f, isFile := w.Writer.(*os.File)
	return style.New(style.Enabled(style.Environment{
		NoColorFlag: w.a.noColor,
		Getenv:      w.a.opts.Getenv,
		Terminal:    isFile && term.IsTerminal(f),
	}))
}

// wantsMachineOutput reports whether the arguments ask for JSON or YAML
// with -o: even the error that ends such a run holds no colour. Arguments
// after "--" are not flags.
func wantsMachineOutput(args []string) bool {
	for i, a := range args {
		switch a {
		case "--":
			return false
		case "-o", "--output":
			if i+1 < len(args) && (args[i+1] == outputJSON || args[i+1] == outputYAML) {
				return true
			}
		case "-o=json", "-ojson", "--output=json", "-o=yaml", "-oyaml", "--output=yaml":
			return true
		}
	}
	return false
}

// styled is a writer with a style given at once, for text that is made in
// a buffer before it is written.
type styled struct {
	io.Writer
	st style.Style
}

// Style is the style the writer was given.
func (w styled) Style() style.Style { return w.st }

// conditionText colours a condition's name: Failed red, any other yellow.
func conditionText(st style.Style, name string) string {
	if name == "Failed" {
		return st.Red(name)
	}
	return st.Yellow(name)
}

// styleOf returns the style of w: plain unless w is a stream of the
// command that colours.
func styleOf(w io.Writer) style.Style {
	if s, ok := w.(interface{ Style() style.Style }); ok {
		return s.Style()
	}
	return style.Plain
}
