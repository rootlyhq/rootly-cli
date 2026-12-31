// Package termtext makes untrusted text safe to print to a terminal.
package termtext

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// Clean removes escape sequences and invisible control characters, keeping newlines.
// Tabs become spaces so that text keeps a predictable width.
func Clean(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t' || r == '\r':
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), r == unicode.ReplacementChar:
			return -1
		default:
			return r
		}
	}, ansi.Strip(s))
}

// Line returns s cleaned and collapsed onto a single line.
func Line(s string) string {
	return strings.Join(strings.Fields(Clean(s)), " ")
}
