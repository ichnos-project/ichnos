// Package render writes a report for its readers: as JSON for programs, and as
// Markdown that is safe to post as a GitHub comment.
package render

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/ichnos-project/ichnos/pkg/report"
)

// JSON writes r as indented JSON, in the form that docs/report.md describes. A
// nil list is written as []. Hidden characters are written as \uXXXX, and so is
// the second character of "##", which starts a command anywhere in a line of a
// GitHub Actions or Azure Pipelines log. Decoding gives the original text back, so whatever shows that text
// must escape it.
func JSON(ctx context.Context, w io.Writer, r *report.Report) error {
	// A build record can hold invalid UTF-8, which json/v2 rejects by default.
	out, err := json.Marshal(r, jsontext.WithIndent("  "), jsontext.AllowInvalidUTF8(true))
	if err != nil {
		return fmt.Errorf("encoding the JSON report: %w", err)
	}
	return write(ctx, w, "JSON", append(escapeHidden(out), '\n'))
}

// write writes nothing once ctx is done, so that a canceled command leaves no
// report that looks complete.
func write(ctx context.Context, w io.Writer, format string, out []byte) error {
	err := ctx.Err()
	if err == nil {
		_, err = w.Write(out)
	}
	if err != nil {
		return fmt.Errorf("writing the %s report: %w", format, err)
	}
	return nil
}

// escapeHidden rewrites characters that can only be in the strings of doc, which
// is valid JSON: outside them, the only hidden character is the line feed.
func escapeHidden(doc []byte) []byte {
	out := make([]byte, 0, len(doc)+1)
	for i := 0; i < len(doc); {
		c, size := utf8.DecodeRune(doc[i:])
		switch {
		case c == '#' && bytes.HasSuffix(out, []byte("#")), c != '\n' && hidden(c):
			for _, unit := range utf16.AppendRune(nil, c) {
				out = fmt.Appendf(out, `\u%04x`, unit)
			}
		default:
			out = append(out, doc[i:i+size]...)
		}
		i += size
	}
	return out
}
