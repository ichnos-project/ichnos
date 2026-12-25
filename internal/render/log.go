package render

import (
	"strings"
	"unicode"
)

// LogLine makes a message safe to print in a terminal and in a CI log, as one
// line. A file name in it can hold control characters, or a command such as
// "##[" for GitHub Actions or "##vso[" for Azure Pipelines, whose logs read it
// anywhere in a line.
func LogLine(message string) string {
	message = strings.Map(func(c rune) rune {
		if hidden(c) {
			return unicode.ReplacementChar
		}
		return c
	}, message)
	for strings.Contains(message, "##") {
		message = strings.ReplaceAll(message, "##", "# #")
	}
	return message
}
