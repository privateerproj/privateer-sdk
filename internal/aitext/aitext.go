// Package aitext cleans text that came from an AI endpoint before it goes into
// an error message. It is internal: the adapters in this module share it, and
// it is not part of the SDK's public API.
package aitext

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxErrorTextBytes caps the provider-supplied text ErrorText returns.
const MaxErrorTextBytes = 512

// ErrorText returns text a provider (or whatever sits in front of it) sent, as
// one line that is safe to put in an error message. An error message is logged,
// printed and kept in results, and a failing gateway answers with a whole HTML
// page, or text with terminal escape sequences, so ErrorText drops invalid
// UTF-8, turns every run of whitespace and control characters, ANSI escapes
// included, into one space, and cuts what remains at MaxErrorTextBytes on a
// character boundary, ending it with an ellipsis when it cut.
func ErrorText(text string) string {
	text = strings.ToValidUTF8(text, "")
	line := strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	if len(line) <= MaxErrorTextBytes {
		return line
	}
	cut := MaxErrorTextBytes
	for cut > 0 && !utf8.RuneStart(line[cut]) {
		cut--
	}
	return line[:cut] + "…"
}
