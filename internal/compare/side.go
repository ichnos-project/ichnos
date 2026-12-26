package compare

import (
	"strings"

	"github.com/ichnos-project/ichnos/internal/match"
	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// side is one build's platform, with what a comparison needs of each line. Many
// steps can be compared with one step, whose text can be long, so everything
// that reads a whole text happens once for each step.
type side struct {
	steps    []snapshot.Step
	texts    []text
	contexts map[int]buildContext
	lines    map[line]uses
	// patterns holds the lines that redaction changed, up to maxPatterns and
	// one more for each instruction.
	patterns    map[instruction][]Pattern
	maxPatterns int
	// held caches canHold of the other build for each step.
	held []answer
}

// text is what a comparison needs of a step's text.
type text struct {
	keyword string
	// words identifies the text, apart from its white space.
	words digest
	// refs identifies the stages and images that its from= options name.
	refs digest
	// redacted is true when redaction changed the text.
	redacted bool
	// trigger is true for a step that comes from an ONBUILD instruction of its
	// base image. BuildKit gives it the text and lines of the FROM line, so they
	// do not show what the step does, or that a line was added, removed or
	// edited.
	trigger bool
}

type line struct {
	op    snapshot.OpType
	words digest
}

// uses says how many steps have a line, and whether any is behind something
// withheld.
type uses struct {
	steps    int
	withheld bool
}

type instruction struct {
	op snapshot.OpType
	// keyword is empty when redaction covers it, or a part of it.
	keyword string
}

// Pattern is a redacted line: what comes before its first redaction and after
// its last one.
type Pattern struct{ before, after string }

// NewPattern returns the pattern of a line that redaction changed.
func NewPattern(line string) Pattern {
	before, _, _ := strings.Cut(line, redacted)
	return Pattern{before: before, after: line[strings.LastIndex(line, redacted)+len(redacted):]}
}

// Matches reports whether line can be what redaction changed. White space has to
// be the same as in the redacted line.
func (p Pattern) Matches(line string) bool {
	return len(line) >= len(p.before)+len(p.after) && strings.HasPrefix(line, p.before) && strings.HasSuffix(line, p.after)
}

type answer uint8

const (
	notAsked answer = iota
	yes
	no
)

// redacted is what redaction writes in place of what it removes. Text can hold
// it for another reason, so it counts only in what the snapshot marks as
// withheld.
const redacted = "***"

// Redacted reports whether redaction may have changed a text that the snapshot
// marks as withheld.
func Redacted(text string) bool { return strings.Contains(text, redacted) }

func nameRedacted(v snapshot.EnvVar) bool { return v.Withheld && Redacted(v.Name) }

func newSide(p *snapshot.Platform, maxPatterns int) *side {
	d := &side{
		steps: p.Steps, texts: make([]text, len(p.Steps)), contexts: readContexts(p),
		lines: make(map[line]uses, len(p.Steps)), patterns: map[instruction][]Pattern{},
		maxPatterns: maxPatterns, held: make([]answer, len(p.Steps)),
	}
	for i := range p.Steps {
		s := &p.Steps[i]
		t := text{
			keyword: match.Keyword(s.Text), words: hashWords(s.Text), refs: hashRefs(s.Text),
			redacted: s.Withheld && Redacted(s.Text),
		}
		t.trigger = s.Op != snapshot.OpSource && t.keyword == "FROM"
		d.texts[i] = t
		l := line{op: s.Op, words: t.words}
		u := d.lines[l]
		d.lines[l] = uses{steps: u.steps + 1, withheld: u.withheld || s.WithheldAncestor}
		if t.redacted {
			d.addPattern(s, t.keyword)
		}
	}
	return d
}

func (d *side) addPattern(s *snapshot.Step, keyword string) {
	if KeywordRedacted(s) {
		keyword = ""
	}
	k := instruction{op: s.Op, keyword: keyword}
	if len(d.patterns[k]) <= d.maxPatterns {
		d.patterns[k] = append(d.patterns[k], NewPattern(oneSpace(s.Text)))
	}
}

// KeywordRedacted reports whether redaction covers the instruction keyword of a
// step, or the end of it, so that the letters before it may not be the keyword.
func KeywordRedacted(s *snapshot.Step) bool {
	return s.Withheld && strings.HasPrefix(strings.TrimLeft(s.Text, " \t")[len(match.Keyword(s.Text)):], redacted)
}

// LineEndRedacted reports whether the first redaction in a text comes after an
// escape character, so that it may cover the end of a continued line. What is
// before it is then not how the joined line starts.
func LineEndRedacted(text string) bool {
	before, _, found := strings.Cut(text, redacted)
	before = strings.TrimRight(before, " \t")
	return found && (strings.HasSuffix(before, "\\") || strings.HasSuffix(before, "`"))
}

// canHold reports whether step i of the other build can be one of the lines of
// this one. A credential of one build only can redact a line in that build
// only, so a line that looks added or removed can be a redacted line here. And
// behind something withheld, ancestor fingerprints do not tell apart two steps
// with the same text.
func (d *side) canHold(other *side, i int) bool {
	if other.held[i] == notAsked {
		other.held[i] = no
		if d.holds(&other.steps[i], &other.texts[i]) {
			other.held[i] = yes
		}
	}
	return other.held[i] == yes
}

// uses returns the uses of the line of step i.
func (d *side) uses(i int) uses {
	return d.lines[line{op: d.steps[i].Op, words: d.texts[i].words}]
}

func (d *side) holds(s *snapshot.Step, t *text) bool {
	if u := d.lines[line{op: s.Op, words: t.words}]; u.steps > 0 && (u.withheld || s.WithheldAncestor) {
		return true
	}
	normal := ""
	for _, keyword := range [...]string{t.keyword, ""} {
		patterns := d.patterns[instruction{op: s.Op, keyword: keyword}]
		if len(patterns) > d.maxPatterns {
			return true
		}
		for _, p := range patterns {
			if normal == "" {
				normal = oneSpace(s.Text)
			}
			if p.Matches(normal) {
				return true
			}
		}
	}
	return false
}

// oneSpace returns text with each run of white space as one space.
func oneSpace(text string) string { return strings.Join(strings.Fields(text), " ") }

func hashWords(text string) digest {
	h := newListHash()
	for word := range strings.FieldsSeq(text) {
		h.add([]byte(word))
	}
	return h.sum()
}

func hashRefs(text string) digest {
	h := newListHash()
	_, rest, found := strings.Cut(text, "from=")
	for found {
		var ref string
		ref, rest, found = strings.Cut(rest, "from=")
		if end := strings.IndexAny(ref, ", \t\r\n\\"); end >= 0 {
			ref = ref[:end]
		}
		h.add([]byte(ref))
	}
	return h.sum()
}
