package compare

import (
	"slices"

	"github.com/ichnos-project/ichnos/internal/match"
	"github.com/ichnos-project/ichnos/pkg/report"
	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// compareSteps returns what differs for each pair of steps, in the order of
// pairs. It takes the environment variables that it compares from lim.
func compareSteps(base, pr *snapshot.Platform, pairs []match.Pair, lim *Limits) []Step {
	c := comparer{
		base: newSide(base, lim.Redacted), pr: newSide(pr, lim.Redacted),
		partner:      slices.Repeat([]int{-1}, len(base.Steps)),
		sameAncestor: make(map[snapshot.Fingerprint]int, len(base.Steps)),
		same:         make(map[snapshot.Fingerprint]int, len(base.Steps)),
		inBase:       Identities(base.Steps), inPR: Identities(pr.Steps),
		envs: newEnvironments(base, pr, lim),
	}
	for i := range base.Steps {
		c.sameAncestor[base.Steps[i].Fingerprints.Ancestor] = i
		c.same[c.inBase[i]] = i
	}
	for _, p := range pairs {
		if p.Base >= 0 {
			c.partner[p.Base] = p.PR
		}
	}
	steps := make([]Step, len(pairs))
	for i, p := range pairs {
		steps[i] = c.step(p)
	}
	return steps
}

type comparer struct {
	base, pr *side
	// partner is the pull request's step for each base step, or -1.
	partner []int
	// sameAncestor is a base step with each ancestor fingerprint.
	sameAncestor map[snapshot.Fingerprint]int
	// inBase and inPR are the identities of each build's steps, and same is a
	// base step with each identity.
	inBase, inPR []snapshot.Fingerprint
	same         map[snapshot.Fingerprint]int
	envs         *environments
}

func (c *comparer) step(pair match.Pair) Step {
	out := Step{Pair: pair, Changes: []report.Change{}}
	if pair.Relation == match.Removed {
		onlyIn(&out, c.base, pair.Base, c.pr, report.ChangeRemoved)
		return out
	}
	p := &c.pr.steps[pair.PR]
	partner := pair.Base
	// BuildKit runs equal steps of two stages once, so when only one build lets
	// the stages share a step, the step can have another stage's partner, or
	// none. An image that a stage no longer loads still changed that stage, so
	// an image keeps its partner. A step that read the same downloads comes before
	// one that only has the same ancestor fingerprint.
	if partner < 0 || p.SourceKind != snapshot.SourceImage && c.inBase[partner] != c.inPR[pair.PR] {
		if twin, ok := c.same[c.inPR[pair.PR]]; ok {
			partner = twin
		} else if twin, ok := c.sameAncestor[p.Fingerprints.Ancestor]; ok &&
			(partner < 0 || c.base.steps[partner].Fingerprints.Ancestor != p.Fingerprints.Ancestor) {
			partner = twin
		}
	}
	if partner < 0 {
		onlyIn(&out, c.pr, pair.PR, c.base, report.ChangeAdded)
		return out
	}
	c.both(&out, partner, pair.PR)
	return out
}

// onlyIn compares step i of own, which has no partner in other.
func onlyIn(out *Step, own *side, i int, other *side, kind report.ChangeKind) {
	s, text := &own.steps[i], &own.texts[i]
	out.Withheld = s.WithheldAncestor
	switch {
	case text.redacted || other.canHold(own, i):
		out.Withheld = true
	case !text.trigger:
		out.Changes = append(out.Changes, report.Change{Kind: kind, Step: reportStep(s)})
	case kind == report.ChangeAdded:
		out.Changes = append(out.Changes, report.Change{Kind: report.ChangeOther, Step: reportStep(s)})
	}
}

// both compares step i of the base build with step j of the pull request's.
func (c *comparer) both(out *Step, i, j int) {
	b, p := &c.base.steps[i], &c.pr.steps[j]
	from, to := &c.base.texts[i], &c.pr.texts[j]
	out.AncestorChanged = b.Fingerprints.Ancestor != p.Fingerprints.Ancestor
	in := c.sources(b, p)
	out.Withheld = b.WithheldAncestor || p.WithheldAncestor || in.withheld
	out.IgnoreChanged = in.ignoreChanged

	if from.redacted || to.redacted || out.AncestorChanged && c.canBeAnother(out.Relation, i, j) {
		// The two may not be the same line, so what differs shows no change.
		out.Withheld, out.PartnerUnsure = true, true
		return
	}
	add := func(kind report.ChangeKind, name string) {
		out.Changes = append(out.Changes, report.Change{Kind: kind, Name: name, Step: reportStep(p)})
	}
	if out.Relation == match.Moved && out.AncestorChanged && !out.Withheld && c.readsOtherSteps(b, p) {
		add(report.ChangeMoved, "")
	}
	env := c.envs.compare(b.Environment, p.Environment)
	out.Omitted, out.NotExamined = env.omitted, env.notExamined
	// The other fields hold the names of the environment, so a change of the
	// names accounts for a change of those fields.
	fields := b.Fingerprints.Other != p.Fingerprints.Other && !env.namesDiffer
	own := definitionChanged(b, p, fields) || b.Fingerprints.Paths != p.Fingerprints.Paths
	own = own || in.documentChanged
	if b.Withheld || p.Withheld {
		// Redaction can be all that changed these.
		fields = false
	}
	switch {
	case b.SourceKind == snapshot.SourceImage && p.SourceKind == snapshot.SourceImage:
		if own && !b.Withheld && !p.Withheld {
			add(report.ChangeBaseImage, "")
		}
	case out.Relation == match.Replaced && !to.trigger && (own || from.words != to.words && c.readsOtherSources(i, j, &in)):
		add(report.ChangeInstruction, "")
		if fields {
			add(report.ChangeOther, "")
		}
	case own && !b.Withheld && !p.Withheld:
		add(report.ChangeOther, "")
	}
	if in.imageChanged {
		add(report.ChangeBaseImage, "")
	}
	if in.remoteChanged {
		add(report.ChangeRemoteSource, "")
	}
	for _, name := range env.changed {
		add(report.ChangeEnvironment, name)
	}
}

// canBeAnother reports whether what was withheld can have paired step i of the
// base build with the wrong step, j, of the pull request's.
func (c *comparer) canBeAnother(relation match.Relation, i, j int) bool {
	if relation == match.Replaced {
		return c.base.canHold(c.pr, j) || c.pr.canHold(c.base, i)
	}
	b, p := c.base.uses(i), c.pr.uses(j)
	return (b.withheld || p.withheld) && (b.steps > 1 || p.steps > 1)
}

// definitionChanged reports whether the operations of two steps differ, given
// whether their other fields do.
func definitionChanged(b, p *snapshot.Step, fields bool) bool {
	if b.Op != p.Op || b.SourceKind != p.SourceKind {
		return true
	}
	switch p.SourceKind {
	case snapshot.SourceLocal, snapshot.SourceGit:
		// The command of these holds the paths that every step reads from the
		// context, or the commit, which change when the source does not. A
		// source reads no other step, so its ancestor fingerprint is its own.
		return b.Fingerprints.Ancestor != p.Fingerprints.Ancestor
	case "", snapshot.SourceHTTP, snapshot.SourceImage, snapshot.SourceOther:
	}
	return fields || b.Fingerprints.Command != p.Fingerprints.Command
}

// sources is what differs in the steps without Dockerfile text that a step
// reads directly.
type sources struct {
	changed bool
	// imageChanged and remoteChanged say what kind of source it is that
	// changed. An image, a file or a repository in only one of the builds
	// counts. A new commit of the same repository does not.
	imageChanged, remoteChanged bool
	commitChanged               bool
	// documentChanged is for a here-document, which is part of the line.
	documentChanged         bool
	ignoreChanged, withheld bool
}

// sources compares those steps in the order that the step reads them.
func (c *comparer) sources(b, p *snapshot.Step) sources {
	var out sources
	from, to := textless(c.base.steps, b), textless(c.pr.steps, p)
	differs := func(steps ...*snapshot.Step) {
		out.changed = true
		for _, s := range steps {
			out.imageChanged = out.imageChanged || s.SourceKind == snapshot.SourceImage
			out.remoteChanged = out.remoteChanged || s.SourceKind == snapshot.SourceGit || s.SourceKind == snapshot.SourceHTTP
		}
	}
	for i := range max(len(from), len(to)) {
		if i >= len(from) {
			differs(&c.pr.steps[to[i]])
			continue
		}
		if i >= len(to) {
			differs(&c.base.steps[from[i]])
			continue
		}
		x, y := &c.base.steps[from[i]], &c.pr.steps[to[i]]
		switch {
		case x.Withheld || y.Withheld:
			out.withheld = true
		case definitionChanged(x, y, x.Fingerprints.Other != y.Fingerprints.Other):
			differs(x, y)
			out.documentChanged = out.documentChanged || IsDocument(x) && IsDocument(y)
		case y.SourceKind == snapshot.SourceHTTP:
			out.remoteChanged = out.remoteChanged || !x.Material.IsZero() && !y.Material.IsZero() && x.Material != y.Material
		case y.SourceKind == snapshot.SourceGit:
			out.commitChanged = out.commitChanged || x.Fingerprints.Command != y.Fingerprints.Command
		case y.SourceKind == snapshot.SourceLocal:
			k, inBase := c.base.contexts[from[i]]
			l, inPR := c.pr.contexts[to[i]]
			if !inBase || !inPR || k.withheld || l.withheld {
				out.withheld = true
			} else if k.patterns != l.patterns {
				out.ignoreChanged = true
			}
		}
	}
	return out
}

// IsDocument reports whether a step holds a here-document of the COPY or ADD
// that reads it. BuildKit gives such a step no text and no input.
func IsDocument(s *snapshot.Step) bool {
	return s.Op == snapshot.OpFile && s.Text == "" && len(s.Inputs) == 0
}

func textless(steps []snapshot.Step, s *snapshot.Step) []int {
	var out []int
	for _, in := range s.Inputs {
		if steps[in].Text == "" {
			out = append(out, in)
		}
	}
	return out
}

// readsOtherSources reports whether a line with new text reads another source,
// stage or Git ref, which the definition of its step does not hold.
func (c *comparer) readsOtherSources(i, j int, in *sources) bool {
	from, to := &c.base.texts[i], &c.pr.texts[j]
	return in.changed || in.commitChanged && to.keyword == "ADD" ||
		from.refs != to.refs && c.readsOtherSteps(&c.base.steps[i], &c.pr.steps[j])
}

// readsOtherSteps reports whether the steps with Dockerfile text that p reads
// are not the partners of those that b reads.
func (c *comparer) readsOtherSteps(b, p *snapshot.Step) bool {
	var from, to []int
	for _, in := range b.Inputs {
		if c.base.steps[in].Text != "" {
			from = append(from, c.partner[in])
		}
	}
	for _, in := range p.Inputs {
		if c.pr.steps[in].Text != "" {
			to = append(to, in)
		}
	}
	return !slices.Equal(from, to)
}

func reportStep(s *snapshot.Step) report.Step {
	return report.Step{Text: s.Text, Lines: s.Lines}
}
