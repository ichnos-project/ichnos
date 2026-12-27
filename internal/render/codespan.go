package render

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// maxSpanBytes limits the text of a span, with the zero-width spaces that
	// spanText adds and without its ellipsis.
	maxSpanBytes = 240
	// maxBacktickRun keeps every fence far below 80 backticks. GitHub's parser
	// opens no code span with a longer fence, so the text would be live Markdown:
	// https://github.com/github/cmark-gfm/blob/master/src/inlines.c (MAXBACKTICKS)
	maxBacktickRun = 8
)

// codeSpan puts untrusted text in a one-line Markdown code span, in which GitHub
// makes no mentions, links, HTML or math. It drops hidden characters and shortens
// long text. Tools that read the raw text, as bots and CI logs do, find no mention
// in it, and no command such as "##[" for GitHub Actions or "##vso[" for Azure
// Pipelines.
//
// The span is not safe in a table cell, where a pipe ends the cell even inside a
// span, or in an HTML block, where Markdown is not parsed.
func codeSpan(text string) string {
	kept, longest := spanText(oneLine(text))
	if kept == "" {
		kept = "(empty)"
	}
	fence := strings.Repeat("`", longest+1)
	if strings.HasPrefix(kept, "`") || strings.HasSuffix(kept, "`") {
		kept = " " + kept + " "
	}
	return fence + kept + fence
}

const zeroWidthSpace = "\u200b"

// hidden reports whether c shows nothing, or changes how the text around it
// shows: control and format characters, and those that Unicode lets a font
// ignore. U+2800 is a blank that Unicode counts as a symbol.
func hidden(c rune) bool {
	return !unicode.IsGraphic(c) || c == '\u2800' ||
		unicode.In(c, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}

func oneLine(text string) string {
	text = strings.Map(func(c rune) rune {
		if hidden(c) && !unicode.IsSpace(c) {
			return -1
		}
		return c
	}, text)
	return strings.Join(strings.Fields(text), " ")
}

// spanText makes text safe to put between backticks, and returns the length of
// the longest run of backticks in it. It cuts the text to maxSpanBytes, never
// inside a break that it adds or inside the digest prefix, which would leave an @
// without a break.
func spanText(text string) (kept string, longest int) {
	const (
		// An image digest keeps its @, so that a pinned image can be copied.
		digest   = "@sha256:"
		ellipsis = "…"
	)
	var b strings.Builder
	run := 0
	for len(text) > 0 {
		_, size := utf8.DecodeRuneInString(text)
		unit := text[:size]
		switch {
		case strings.HasPrefix(text, digest):
			unit, size = digest, len(digest)
		case unit == "@":
			unit = "@" + zeroWidthSpace
		case unit == "#" && strings.HasSuffix(b.String(), "#"):
			unit = zeroWidthSpace + "#"
		}
		text = text[size:]
		if unit != "`" {
			run = 0
		} else if run++; run > maxBacktickRun {
			continue
		}
		if b.Len()+len(unit) > maxSpanBytes {
			return strings.TrimSuffix(b.String(), ellipsis) + ellipsis, longest
		}
		longest = max(longest, run)
		b.WriteString(unit)
	}
	return b.String(), longest
}

// codeSpans lists the first few of names, and counts the rest.
func codeSpans(names []string) string {
	spans := make([]string, 0, maxListed)
	for _, name := range names[:min(len(names), maxListed)] {
		spans = append(spans, codeSpan(name))
	}
	return listed(spans, len(names))
}

// listed joins the items that are shown, and counts the others of total.
func listed(shown []string, total int) string {
	list := strings.Join(shown, ", ")
	if more := total - len(shown); more > 0 {
		list += fmt.Sprintf(" and %d more", more)
	}
	return list
}
