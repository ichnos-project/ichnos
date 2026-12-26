package match

import (
	"cmp"
	"slices"
	"sort"
	"strings"

	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// Steps aligns the steps of one platform that have Dockerfile text, by that
// text and their operation. It leaves out a step without text, which a caller
// reaches through the inputs of the steps that read it.
//
// Each step with text is in exactly one pair. The pairs are in the order of
// the pull request's Dockerfile, with each Removed pair where its step was:
// Same and Removed pairs together are in the order of the base's Dockerfile.
func Steps(base, pr *snapshot.Platform) []Pair {
	a := newAlignment(dockerfileSteps(base), dockerfileSteps(pr))
	anchors := a.anchors()
	kept := longestRun(anchors)
	for i, m := range anchors {
		if !kept[i] {
			a.pair(m, Moved)
		}
	}
	next := position{}
	for i, m := range anchors {
		if kept[i] {
			a.fillGap(next, m)
			a.pair(m, Same)
			next = position{base: m.base + 1, pr: m.pr + 1}
		}
	}
	a.fillGap(next, position{base: len(a.base), pr: len(a.pr)})
	return a.pairs()
}

// step is a step that has Dockerfile text.
type step struct {
	key
	index int
}

// key is what two steps share when they are the same step of the same line of
// a Dockerfile. The operation tells apart the copy and the merge of a
// COPY --link. The number tells apart the steps of a line that have the same
// operation: BuildKit gives each ONBUILD trigger the location of the FROM line
// that runs it.
type key struct {
	text   string
	op     snapshot.OpType
	number int
}

func dockerfileSteps(p *snapshot.Platform) []step {
	steps := make([]step, 0, len(p.Steps))
	for i, s := range p.Steps {
		if s.Text != "" {
			steps = append(steps, step{text: s.Text, op: s.Op, index: i})
		}
	}
	slices.SortFunc(steps, func(x, y step) int {
		return cmp.Or(
			cmp.Compare(p.Steps[x.index].Lines.Start, p.Steps[y.index].Lines.Start),
			cmp.Compare(x.index, y.index),
		)
	})
	line := 0
	numbers := map[snapshot.OpType]int{}
	for i, s := range steps {
		if start := p.Steps[s.index].Lines.Start; start != line {
			line = start
			clear(numbers)
		}
		steps[i].number = numbers[s.op]
		numbers[s.op]++
	}
	return steps
}

// position is a place in each build's list of steps.
type position struct {
	base, pr int
}

const unpaired = -1

// alignment holds the steps of both builds in Dockerfile order, and the pairs
// found so far.
type alignment struct {
	base, pr []step
	// basePaired reports, for each base step, whether it has a partner.
	basePaired []bool
	// partner is the position in base of each pr step's partner, or unpaired.
	partner []int
	// relation is how each pr step relates to its partner.
	relation []Relation
}

func newAlignment(base, pr []step) *alignment {
	a := &alignment{
		base:       base,
		pr:         pr,
		basePaired: make([]bool, len(base)),
		partner:    make([]int, len(pr)),
		relation:   make([]Relation, len(pr)),
	}
	for i := range pr {
		a.partner[i] = unpaired
		a.relation[i] = Added
	}
	return a
}

func (a *alignment) pair(m position, r Relation) {
	a.basePaired[m.base] = true
	a.partner[m.pr] = m.base
	a.relation[m.pr] = r
}

// anchors returns where each step is that appears exactly once in both
// builds, in the order of the pull request's Dockerfile.
func (a *alignment) anchors() []position {
	base, pr := uniquePositions(a.base), uniquePositions(a.pr)
	var anchors []position
	for i, s := range a.pr {
		b, inBase := base[s.key]
		if inBase && b != repeated && pr[s.key] != repeated {
			anchors = append(anchors, position{base: b, pr: i})
		}
	}
	return anchors
}

const repeated = -1

// uniquePositions returns the position of each key, or repeated for a key that
// several steps have.
func uniquePositions(steps []step) map[key]int {
	positions := make(map[key]int, len(steps))
	for i, s := range steps {
		if _, seen := positions[s.key]; seen {
			i = repeated
		}
		positions[s.key] = i
	}
	return positions
}

// longestRun reports which matches, given in pull request order, are in the
// longest run that is also in base order. Of runs with the same length, it
// keeps the one that ends earliest in the base build. When two neighbors swap
// places, that keeps the one now second, so the first line that differs is the
// one that moved.
func longestRun(matches []position) []bool {
	// ends holds, for each length of run, the last match of the run of that
	// length that ends earliest in the base build.
	var ends []int
	previous := make([]int, len(matches))
	for i, m := range matches {
		n := sort.Search(len(ends), func(n int) bool { return matches[ends[n]].base >= m.base })
		if n > 0 {
			previous[i] = ends[n-1]
		}
		if n == len(ends) {
			ends = append(ends, i)
		} else {
			ends[n] = i
		}
	}
	kept := make([]bool, len(matches))
	if len(ends) == 0 {
		return kept
	}
	i := ends[len(ends)-1]
	for range ends {
		kept[i] = true
		i = previous[i]
	}
	return kept
}

// fillGap pairs the steps from start up to end that have no partner yet. It
// matches equal steps from the start before those from the end, because
// BuildKit reuses the cache from the start: of a line and its new copy, the
// first one hits.
func (a *alignment) fillGap(start, end position) {
	var base, pr []int
	for i := start.base; i < end.base; i++ {
		if !a.basePaired[i] {
			base = append(base, i)
		}
	}
	for i := start.pr; i < end.pr; i++ {
		if a.partner[i] == unpaired {
			pr = append(pr, i)
		}
	}
	for len(base) > 0 && len(pr) > 0 && a.equal(position{base: base[0], pr: pr[0]}) {
		a.pair(position{base: base[0], pr: pr[0]}, Same)
		base, pr = base[1:], pr[1:]
	}
	for len(base) > 0 && len(pr) > 0 {
		last := position{base: base[len(base)-1], pr: pr[len(pr)-1]}
		if !a.equal(last) {
			break
		}
		a.pair(last, Same)
		base, pr = base[:len(base)-1], pr[:len(pr)-1]
	}
	if len(base) > 0 && len(pr) > 0 {
		a.pairByInstruction(base, pr)
	}
}

func (a *alignment) equal(m position) bool {
	return a.base[m.base].key == a.pr[m.pr].key
}

// pairByInstruction pairs, in order, the steps that have the same instruction
// keyword and operation. Two of them can have equal text, when the line is
// repeated elsewhere, and then they are not Replaced.
func (a *alignment) pairByInstruction(base, pr []int) {
	waiting := make(map[key][]int)
	for _, b := range base {
		k := a.base[b].instruction()
		waiting[k] = append(waiting[k], b)
	}
	var equal []position
	for _, p := range pr {
		k := a.pr[p].instruction()
		if len(waiting[k]) == 0 {
			continue
		}
		m := position{base: waiting[k][0], pr: p}
		waiting[k] = waiting[k][1:]
		if a.base[m.base].text == a.pr[m.pr].text {
			equal = append(equal, m)
		} else {
			a.pair(m, Replaced)
		}
	}
	for i, kept := range longestRun(equal) {
		if kept {
			a.pair(equal[i], Same)
		} else {
			a.pair(equal[i], Moved)
		}
	}
}

// instruction returns the operation of k and the keyword of its text.
func (k key) instruction() key {
	return key{text: Keyword(k.text), op: k.op}
}

// Keyword returns the instruction keyword of a Dockerfile line, such as COPY,
// in upper case, because Dockerfile keywords have no case. The keyword ends at
// the first byte that is not a letter, as a line continuation can follow it
// directly.
func Keyword(text string) string {
	text = strings.TrimLeft(text, " \t")
	end := strings.IndexFunc(text, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
	})
	if end >= 0 {
		text = text[:end]
	}
	return strings.ToUpper(text)
}

func (a *alignment) pairs() []Pair {
	// nextSame is, for each pull request step, the position in base of the
	// next Same step from there on. Moved and Replaced steps can be out of base
	// order, so they must not bring a removed step ahead of a Same one.
	nextSame := make([]int, len(a.pr))
	limit := len(a.base)
	for i := len(a.pr) - 1; i >= 0; i-- {
		if a.relation[i] == Same {
			limit = a.partner[i]
		}
		nextSame[i] = limit
	}

	pairs := make([]Pair, 0, max(len(a.base), len(a.pr)))
	next := 0
	removedBefore := func(end int) {
		for ; next < end; next++ {
			if !a.basePaired[next] {
				pairs = append(pairs, Pair{Base: a.base[next].index, PR: -1, Relation: Removed})
			}
		}
	}
	for i, s := range a.pr {
		p := Pair{Base: -1, PR: s.index, Relation: a.relation[i]}
		if b := a.partner[i]; b != unpaired {
			removedBefore(min(b, nextSame[i]))
			p.Base = a.base[b].index
		}
		pairs = append(pairs, p)
	}
	removedBefore(len(a.base))
	return pairs
}
