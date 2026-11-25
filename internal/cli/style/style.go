// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package style

import (
	"strings"
	"unicode/utf8"
)

// Style says whether text is coloured. The zero value is plain.
type Style struct{ on bool }

// Plain writes no codes.
var Plain = Style{}

// New returns a style that colours when on is true.
func New(on bool) Style { return Style{on: on} }

// On reports whether the style writes codes.
func (s Style) On() bool { return s.on }

// SGR parameters of the few styles in use.
const (
	bold   = "1"
	dim    = "2"
	red    = "31"
	green  = "32"
	yellow = "33"
	reset  = "\x1b[0m"
)

func (s Style) wrap(code, text string) string {
	if !s.on || text == "" {
		return text
	}
	return "\x1b[" + code + "m" + text + reset
}

// Bold returns text in bold.
func (s Style) Bold(text string) string { return s.wrap(bold, text) }

// Dim returns text in a dimmer weight.
func (s Style) Dim(text string) string { return s.wrap(dim, text) }

// Red returns text in red.
func (s Style) Red(text string) string { return s.wrap(red, text) }

// Green returns text in green.
func (s Style) Green(text string) string { return s.wrap(green, text) }

// Yellow returns text in yellow.
func (s Style) Yellow(text string) string { return s.wrap(yellow, text) }

// Marker colours a line by its change marker: "+" green, "~" yellow, "-"
// red, any other text unchanged.
func (s Style) Marker(sign, text string) string {
	switch sign {
	case "+":
		return s.Green(text)
	case "~":
		return s.Yellow(text)
	case "-":
		return s.Red(text)
	}
	return text
}

// Strip returns text without its SGR sequences.
func Strip(text string) string {
	if !strings.Contains(text, "\x1b[") {
		return text
	}
	var b strings.Builder
	for i := 0; i < len(text); {
		if text[i] == 0x1b && i+1 < len(text) && text[i+1] == '[' {
			j := i + 2
			for j < len(text) && (text[j] == ';' || (text[j] >= '0' && text[j] <= '9')) {
				j++
			}
			if j < len(text) && text[j] == 'm' {
				i = j + 1
				continue
			}
		}
		b.WriteByte(text[i])
		i++
	}
	return b.String()
}

// Width is the number of characters text shows: its length without the
// codes, in runes, which is what aligned columns pad to.
func Width(text string) int { return utf8.RuneCountInString(Strip(text)) }

// Environment says what decides whether to colour.
type Environment struct {
	// NoColorFlag is --no-color.
	NoColorFlag bool
	// Getenv reads environment variables.
	Getenv func(string) string
	// Terminal reports whether the stream is a terminal.
	Terminal bool
}

// Enabled decides whether to colour one output stream. --no-color always
// turns colour off, since a flag given on this run overrides the
// environment; FORCE_COLOR set to anything but empty, 0 or false turns it
// on, even over NO_COLOR, as the FORCE_COLOR convention specifies; NO_COLOR
// set to anything but empty turns it off; otherwise a stream is coloured
// when it is a terminal and TERM is not dumb.
func Enabled(e Environment) bool {
	get := e.Getenv
	if get == nil {
		get = func(string) string { return "" }
	}
	if e.NoColorFlag {
		return false
	}
	switch strings.ToLower(get("FORCE_COLOR")) {
	case "", "0", "false":
	default:
		return true
	}
	if get("NO_COLOR") != "" {
		return false
	}
	return e.Terminal && get("TERM") != "dumb"
}
