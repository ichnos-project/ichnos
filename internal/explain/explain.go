// Package explain says why each step of a pull request's build missed the
// cache. It names a cause only when the two records rule out every other one.
// Otherwise it gives report.CauseUnknown with the causes that are left.
package explain

import (
	"slices"
	"time"

	"github.com/ichnos-project/ichnos/internal/compare"
	"github.com/ichnos-project/ichnos/internal/match"
	"github.com/ichnos-project/ichnos/pkg/report"
	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// Report explains the misses of the pull request's build, given what differs
// between the two builds.
func Report(base, pr *snapshot.Snapshot, c *compare.Result) *report.Report {
	return reportWithin(base, pr, c, defaultLimits())
}

func reportWithin(base, pr *snapshot.Snapshot, c *compare.Result, lim limits) *report.Report {
	cache, allFailed := readCache(pr)
	r := &report.Report{
		SchemaVersion:  report.SchemaVersion,
		Status:         c.Status,
		BaseProvenance: base.Provenance,
		PRProvenance:   pr.Provenance,
		GitDiff:        c.GitDiff,
		Cache:          cache,
		Platforms:      make([]report.Platform, len(c.Platforms)),
		NotCompared:    append([]report.NotCompared{}, c.NotCompared...),
	}
	for i := range c.Platforms {
		p := &c.Platforms[i]
		e := newExplainer(&base.Platforms[p.Base], &pr.Platforms[p.PR], pr.Vertices, p.Steps, &lim)
		e.cache, e.allFailed = &cache, allFailed
		r.Platforms[i] = e.platform()
	}
	limitSize(r, &lim)
	return r
}

const none = -1

type explainer struct {
	base, pr *snapshot.Platform
	vertices []snapshot.Vertex
	steps    []compare.Step
	// ofBase and ofPR are the index in steps of each build's steps, or none for
	// a step without Dockerfile text.
	ofBase, ofPR []int
	// inBase and inPR hold the ancestor fingerprint of each build's steps.
	inBase, inPR     map[snapshot.Fingerprint]bool
	baseWalk, prWalk walker
	// remote and copied are the results of openRemotes and copied.
	remote, copied []bool
	// contexts is the result of contextsBefore.
	contexts []contextEvidence
	// baseIdentities are the compare.Identities of the base build's steps, and
	// prIdentities those of the pull request's.
	baseIdentities, prIdentities []snapshot.Fingerprint
	// same holds baseIdentities.
	same  map[snapshot.Fingerprint]bool
	known known
	// inBaseLines reports, for each step of the pull request's build, whether
	// the base build has its line.
	inBaseLines []bool
	// elsewhere is the result of fromElsewhere.
	elsewhere  []bool
	maxChanges int
	cache      *report.Cache
	allFailed  bool
}

func newExplainer(base, pr *snapshot.Platform, vertices []snapshot.Vertex, steps []compare.Step, lim *limits) *explainer {
	baseIdentities, prIdentities := compare.Identities(base.Steps), compare.Identities(pr.Steps)
	same := make(map[snapshot.Fingerprint]bool, len(baseIdentities))
	for _, f := range baseIdentities {
		same[f] = true
	}
	e := &explainer{
		base: base, pr: pr, vertices: vertices, steps: steps,
		ofBase:     slices.Repeat([]int{none}, len(base.Steps)),
		ofPR:       slices.Repeat([]int{none}, len(pr.Steps)),
		inBase:     ancestors(base),
		inPR:       ancestors(pr),
		baseWalk:   newWalker(base.Steps, lim),
		prWalk:     newWalker(pr.Steps, lim),
		remote:     openRemotes(base, pr, same, prIdentities),
		known:      knownSteps(base, pr),
		copied:     copied(pr.Steps),
		maxChanges: lim.changes,

		baseIdentities: baseIdentities, prIdentities: prIdentities, same: same,
	}
	e.inBaseLines = linesIn(base.Steps, pr.Steps)
	e.elsewhere = e.fromElsewhere()
	for i := range steps {
		if s := steps[i].Base; s >= 0 {
			e.ofBase[s] = i
		}
		if s := steps[i].PR; s >= 0 {
			e.ofPR[s] = i
		}
	}
	e.contexts = e.contextsBefore()
	return e
}

type line struct {
	op   snapshot.OpType
	text string
}

// linesIn reports, for each step of the pull request's build, whether the base
// build has a step with the same operation and text.
func linesIn(base, pr []snapshot.Step) []bool {
	lines := make(map[line]bool, len(base))
	for i := range base {
		lines[line{base[i].Op, base[i].Text}] = true
	}
	out := make([]bool, len(pr))
	for i := range pr {
		out[i] = lines[line{pr[i].Op, pr[i].Text}]
	}
	return out
}

func ancestors(p *snapshot.Platform) map[snapshot.Fingerprint]bool {
	out := make(map[snapshot.Fingerprint]bool, len(p.Steps))
	for i := range p.Steps {
		out[p.Steps[i].Fingerprints.Ancestor] = true
	}
	return out
}

func (e *explainer) platform() report.Platform {
	out := report.Platform{Platform: e.pr.Platform, Misses: []report.Miss{}}
	var missed []int
	missOf := slices.Repeat([]int{none}, len(e.pr.Steps))
	for i := range e.steps {
		s := e.steps[i].PR
		switch {
		case s < 0 || e.pr.Steps[s].Op == snapshot.OpSource || e.pr.Steps[s].Vertex < 0:
		case e.hit(s):
			out.Hits++
		default:
			missOf[s] = len(missed)
			missed = append(missed, i)
		}
	}
	follows := e.firstMissBefore(missOf)
	for _, i := range missed {
		out.Misses = append(out.Misses, e.miss(&e.steps[i], follows[e.steps[i].PR]))
	}
	return out
}

// hit reports whether a step used the cache. A builder that is kept between
// builds can report a source as cached, which says nothing about the steps
// that read it.
func (e *explainer) hit(step int) bool {
	s := &e.pr.Steps[step]
	return s.Op != snapshot.OpSource && s.Vertex >= 0 && e.vertices[s.Vertex].Cached
}

// firstMissBefore returns, for each step, the lowest index in missOf of the
// steps that it descends from, or none.
func (e *explainer) firstMissBefore(missOf []int) []int {
	first := slices.Repeat([]int{none}, len(e.pr.Steps))
	for i := range e.pr.Steps {
		for _, in := range e.pr.Steps[i].Inputs {
			for _, m := range [...]int{missOf[in], first[in]} {
				if m != none && (first[i] == none || m < first[i]) {
					first[i] = m
				}
			}
		}
	}
	return first
}

func (e *explainer) miss(c *compare.Step, follows int) report.Miss {
	s := &e.pr.Steps[c.PR]
	v := &e.vertices[s.Vertex]
	m := report.Miss{
		Step:     report.Step{Text: s.Text, Lines: s.Lines},
		Follows:  follows,
		Possible: []report.Possible{},
		Millis:   millis(v.Started, v.Completed),
	}
	if follows != none {
		m.Cause = report.CauseEarlierMiss
		n := min(len(c.Changes), e.maxChanges)
		m.Changes = append([]report.Change{}, c.Changes[:n]...)
		m.OmittedChanges = len(c.Changes) - n + c.Omitted
		if c.NotExamined {
			m.Possible = append(m.Possible, report.PossibleNotExamined)
		}
		return m
	}
	ev := e.evidence(c)
	m.Changes, m.OmittedChanges = ev.changes, ev.omitted
	switch {
	case v.LostHit:
		// The cache held the step, so no change made it miss.
		m.Cause = report.CauseEvicted
	case e.cache.NoCache && obeysNoCache(s) == always:
		// BuildKit did not look for the step, so no change made it miss either.
		m.Cause = report.CauseNoCache
	case ev.proven && !e.mayIgnoreCache(s):
		m.Cause = report.CauseInputChanged
	default:
		m.Cause, m.Possible = e.unproven(c, &ev)
		return m
	}
	if ev.notExamined {
		m.Possible = append(m.Possible, report.PossibleNotExamined)
	}
	return m
}

// mayIgnoreCache reports whether BuildKit may have been asked to ignore the
// cache for a step, and the records do not settle it. They do not say which
// stage a step belongs to.
func (e *explainer) mayIgnoreCache(s *snapshot.Step) bool {
	obeys := obeysNoCache(s)
	return len(e.cache.NoCacheStages) > 0 && obeys != never || e.cache.NoCache && obeys == sometimes
}

// contextEvidence is what differs in the build contexts that a step and those
// before it read, which no fingerprint shows.
type contextEvidence struct {
	ignoreChanged, withheld bool
	// filesUnclear is true when a step reads a local build context, and Git does
	// not show that every file which it reads there is the same.
	filesUnclear bool
}

// contextsBefore returns that for each step of the pull request's build. It
// leaves out what is behind a step that hit, except changed files: an earlier
// push can have filled the cache with them, up to that step.
func (e *explainer) contextsBefore() []contextEvidence {
	out := make([]contextEvidence, len(e.pr.Steps))
	for i := range e.pr.Steps {
		if n := e.ofPR[i]; n != none {
			c := &e.steps[n]
			out[i] = contextEvidence{ignoreChanged: c.IgnoreChanged, withheld: c.Withheld && !c.PartnerUnsure}
		}
		out[i].filesUnclear = (e.ofPR[i] == none || !e.steps[e.ofPR[i]].FilesSame) && slices.ContainsFunc(e.pr.Steps[i].Inputs, func(in int) bool {
			return e.pr.Steps[in].SourceKind == snapshot.SourceLocal
		})
		for _, in := range e.pr.Steps[i].Inputs {
			out[i].filesUnclear = out[i].filesUnclear || out[in].filesUnclear
			if !e.hit(in) {
				out[i].ignoreChanged = out[i].ignoreChanged || out[in].ignoreChanged
				out[i].withheld = out[i].withheld || out[in].withheld
			}
		}
	}
	return out
}

// unproven returns the cause of a miss that no change explains for certain.
func (e *explainer) unproven(c *compare.Step, ev *evidence) (report.Cause, []report.Possible) {
	s := &e.pr.Steps[c.PR]
	obeys := obeysNoCache(s)
	changed := len(ev.changes) > 0
	possible := []report.Possible{}
	content := s.FromLocalContext && e.contexts[c.PR].filesUnclear || (changed || c.AncestorChanged) && e.copied[c.PR]
	for _, p := range [...]struct {
		left  bool
		cause report.Possible
	}{
		{len(e.cache.NoCacheStages) > 0 && obeys != never, report.PossibleNoCacheFilter},
		{e.contexts[c.PR].ignoreChanged, report.PossibleIgnorePatterns},
		{content, report.PossibleSourceContent},
		{s.FromLocalContext && !content, report.PossibleGeneratedFile},
		{e.remote[c.PR] || ev.remote, report.PossibleRemoteSource},
		{c.Withheld || ev.withheld || e.contexts[c.PR].withheld, report.PossibleWithheldInput},
		{ev.notExamined, report.PossibleNotExamined},
	} {
		if p.left {
			possible = append(possible, p.cause)
		}
	}
	if len(possible) == 0 && c.AncestorChanged && !changed {
		// Something before the step differs, and nothing above says what.
		possible = append(possible, report.PossibleNotExamined)
	}
	if e.cache.NoCache && obeys == sometimes {
		possible = slices.Insert(possible, 0, report.PossibleNoCache)
	}
	switch {
	case len(possible) > 0 || changed:
		return report.CauseUnknown, append(possible, report.PossibleIncompleteCache)
	case e.cache.State == report.CacheNoImport:
		return report.CauseNoCacheImport, possible
	case e.allFailed:
		return report.CauseCacheImportFailed, possible
	case e.cache.State == report.CacheNotUsed:
		return report.CauseCacheNotUsed, possible
	}
	return report.CauseIncompleteCache, possible
}

type obedience int

const (
	never obedience = iota
	sometimes
	always
)

// obeysNoCache says whether BuildKit ignores the cache for a step when it is
// asked to for the step's stage. The Dockerfile frontend asks for that only for
// RUN, COPY and ADD (convert.go and convert_copy.go in
// frontend/dockerfile/dockerfile2llb at v0.34.0). A step of an ONBUILD
// instruction has the text of its FROM line, so its own keyword is unknown,
// and redaction can cover a keyword or a part of it.
func obeysNoCache(s *snapshot.Step) obedience {
	if s.Op == snapshot.OpExec {
		return always
	}
	switch match.Keyword(s.Text) {
	case "COPY", "ADD":
		return always
	case "FROM", "":
		return sometimes
	}
	if compare.KeywordRedacted(s) {
		return sometimes
	}
	return never
}

// copied reports, for each step, whether it or a step before it reads content
// from a step other than a download, whose content the records may identify.
func copied(steps []snapshot.Step) []bool {
	out := make([]bool, len(steps))
	for i := range steps {
		_, content := splitInputs(&steps[i])
		out[i] = slices.ContainsFunc(steps[i].Inputs, func(in int) bool { return out[in] }) ||
			slices.ContainsFunc(content, func(in int) bool {
				k := steps[in].SourceKind
				return k != snapshot.SourceHTTP && k != snapshot.SourceGit
			})
	}
	return out
}

// openRemotes reports, for each step of the pull request's build, whether it
// descends from a download that the records do not show to be the one that the
// base build made there. same holds the identities of the base build's steps, and
// identities are those of the pull request's.
//
// The same file does not make an ADD miss. BuildKit's key for the download
// covers the Last-Modified time too, but it also tries the content that the ADD
// copies, and that hash leaves the time out (CacheMap in
// solver/llbsolver/ops/file.go and v1TarHeaderSelect in
// cache/contenthash/tarsum.go at v0.34.0).
func openRemotes(base, pr *snapshot.Platform, same map[snapshot.Fingerprint]bool, identities []snapshot.Fingerprint) []bool {
	inBase := ancestors(base)
	open, unknown := make([]bool, len(pr.Steps)), make([]bool, len(pr.Steps))
	for i := range pr.Steps {
		s := &pr.Steps[i]
		unknown[i] = isRemote(s) && s.Material.IsZero()
		for _, in := range s.Inputs {
			unknown[i] = unknown[i] || unknown[in]
			open[i] = open[i] || open[in]
		}
		if inBase[s.Fingerprints.Ancestor] || isRemote(s) {
			// The base build has a step like this one, which says more than the
			// downloads do one by one: it shows where each of them was used.
			open[i] = !same[identities[i]]
		}
		open[i] = open[i] || unknown[i]
	}
	return open
}

func millis(from, to time.Time) int64 {
	if from.IsZero() || !to.After(from) {
		return 0
	}
	return to.Sub(from).Milliseconds()
}
