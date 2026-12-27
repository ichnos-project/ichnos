package explain

import (
	"unicode/utf8"

	"github.com/ichnos-project/ichnos/pkg/report"
)

// limits bound the work and the size of a report, because the author of a pull
// request controls the size of its build record.
type limits struct {
	// changes caps the changes that one miss lists, and reportChanges those of
	// a report, in which each miss keeps one.
	changes, reportChanges int
	// inputs caps the inputs that one walk examines, and reportInputs those of
	// all the walks for a report. Many misses can share their ancestors, so
	// without them the time could grow with the square of the record's size.
	inputs, reportInputs int
	// text caps the bytes of a step's text, name those of a change's or a
	// stage's name, and reportText is about how much of an encoded report the
	// texts and names of its misses can fill. A miss and each of its changes
	// repeat the text of a step, so without them a record of a few megabytes
	// could make a report of many gigabytes.
	text, name, reportText int
}

func defaultLimits() limits {
	return limits{
		changes: 20, reportChanges: 10_000,
		inputs: 1000, reportInputs: 10_000_000,
		text: 500, name: 200, reportText: 48 << 20,
	}
}

// maxEncodedByte is how long one byte of text can become in JSON, as \u003c.
const maxEncodedByte = 6

const ellipsis = "…"

// limitSize caps the changes of a report, and shortens its text.
func limitSize(r *report.Report, lim *limits) {
	// The Markdown report can name the stages again for every platform, so with
	// long names its time could grow with the square of the record's size.
	for i, stage := range r.Cache.NoCacheStages {
		r.Cache.NoCacheStages[i] = shorten(stage, lim.name)
	}
	left, texts := lim.reportChanges, 0
	eachMiss(r, func(m *report.Miss) {
		n := min(len(m.Changes), max(left, 1))
		m.OmittedChanges += len(m.Changes) - n
		m.Changes = m.Changes[:n]
		left -= len(m.Changes)
		texts += 1 + 2*len(m.Changes)
	})
	limit := lim.reportText / maxEncodedByte / max(texts, 1)
	eachMiss(r, func(m *report.Miss) {
		m.Step.Text = shorten(m.Step.Text, min(limit, lim.text))
		for i := range m.Changes {
			c := &m.Changes[i]
			c.Step.Text = shorten(c.Step.Text, min(limit, lim.text))
			c.Name = shorten(c.Name, min(limit, lim.name))
		}
	})
}

func eachMiss(r *report.Report, f func(*report.Miss)) {
	for i := range r.Platforms {
		for j := range r.Platforms[i].Misses {
			f(&r.Platforms[i].Misses[j])
		}
	}
}

// shorten returns s, or as many of its first characters as fit in limit bytes
// with an ellipsis after them.
func shorten(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	end := max(limit-len(ellipsis), 0)
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + ellipsis
}
