package explain

import (
	"cmp"
	"slices"

	"github.com/ichnos-project/ichnos/internal/compare"
	"github.com/ichnos-project/ichnos/internal/match"
	"github.com/ichnos-project/ichnos/pkg/report"
	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// evidence is what the records show about a miss that descends from no other.
type evidence struct {
	// changes are the changes of the step and of those before it, those that
	// are proven first, and then in the order of explainer.steps.
	changes []report.Change
	// omitted is how many more changes were found.
	omitted int
	// proven is true when one of the changes is certain to change the cache key
	// of the step.
	proven bool
	// remote is true when one of the changes is in a step that reads a download.
	remote bool
	// withheld is true when a step before this one hides whether it changed.
	withheld bool
	// notExamined is true when a limit stopped the comparison.
	notExamined bool
}

// found is the changes of one step, at its index in explainer.steps.
type found struct {
	at      int
	changes []report.Change
	omitted int
	remote  bool
	// proven is true when the changes are certain to change the cache key of the
	// step that missed.
	proven bool
}

// evidence looks at a step that descends from no miss, and at those before it.
func (e *explainer) evidence(c *compare.Step) evidence {
	ev := evidence{changes: []report.Change{}, withheld: e.known.withheld[c.PR], notExamined: c.NotExamined}
	own := e.found(c, !e.known.maybe[c.PR])
	own.proven = own.proven || e.provenByFile(c)
	all := []found{own}
	if c.AncestorChanged || c.Base < 0 || !e.same[e.prIdentities[c.PR]] {
		all = append(all, e.before(c, &ev)...)
	}
	slices.SortStableFunc(all, func(a, b found) int {
		if a.proven != b.proven {
			if a.proven {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.at, b.at)
	})
	ev.proven = all[0].proven
	for _, f := range all {
		n := min(len(f.changes), e.maxChanges-len(ev.changes))
		ev.changes = append(ev.changes, f.changes[:n]...)
		ev.omitted += len(f.changes) - n + f.omitted
		ev.remote = ev.remote || f.remote
	}
	return ev
}

// found returns the changes of a step of the pull request's build. decides is
// true when no step of the base build can have the cache key of the step that
// missed, and that key covers the definition of this one.
func (e *explainer) found(c *compare.Step, decides bool) found {
	return found{
		at: e.ofPR[c.PR], changes: c.Changes, omitted: c.Omitted, proven: decides && e.provenBy(c),
		remote: len(c.Changes) > 0 && readsRemote(e.pr.Steps, e.prWalk.keyed, c.PR),
	}
}

func readsRemote(steps []snapshot.Step, keyed []int, i int) bool {
	content := steps[i].Inputs[keyed[i]:]
	return slices.ContainsFunc(content, func(in int) bool { return isRemote(&steps[in]) })
}

func isRemote(s *snapshot.Step) bool {
	return s.SourceKind == snapshot.SourceHTTP || s.SourceKind == snapshot.SourceGit
}

// provenBy reports whether the changes of a step are certain to give it another
// cache key than its partner in the base build. BuildKit keys a file that a step
// copies or mounts by its content, so another source alone does not: the content
// can be the same.
func (e *explainer) provenBy(c *compare.Step) bool {
	if len(c.Changes) == 0 {
		return false
	}
	if c.Base < 0 {
		return !e.elsewhere[c.PR] || !e.inBaseLines[c.PR]
	}
	if !c.AncestorChanged {
		// The step and all before it are the same, so only a file at the same
		// URL can prove a miss: a commit does not say which files it changed.
		return hasKind(c.Changes, report.ChangeRemoteSource)
	}
	b, p := &e.base.Steps[c.Base], &e.pr.Steps[c.PR]
	// Redaction can change the fingerprints of a step in one build only.
	own := !b.Withheld && !p.Withheld &&
		(b.Op != p.Op || b.Fingerprints.Command != p.Fingerprints.Command || b.Fingerprints.Other != p.Fingerprints.Other)
	if own || hasKind(c.Changes, report.ChangeEnvironment) {
		return true
	}
	from, fromContent := b.Inputs[:e.baseWalk.keyed[c.Base]], b.Inputs[e.baseWalk.keyed[c.Base]:]
	to, toContent := p.Inputs[:e.prWalk.keyed[c.PR]], p.Inputs[e.prWalk.keyed[c.PR]:]
	return hasKind(c.Changes, report.ChangeMoved) && !slices.EqualFunc(from, to, e.paired) ||
		len(fromContent) == len(toContent) && !slices.EqualFunc(fromContent, toContent, e.maySameContent)
}

// provenByFile reports whether a changed file is certain to give a step another
// cache key than every step of the base build. No other step may be like its
// partner there, because it can have read the same content from another path.
func (e *explainer) provenByFile(c *compare.Step) bool {
	return c.FilesDiffer && !e.known.withheld[c.PR] && !c.Withheld &&
		(e.known.like[c.PR] == none || e.known.like[c.PR] == c.Base)
}

func hasKind(changes []report.Change, kind report.ChangeKind) bool {
	return slices.ContainsFunc(changes, func(c report.Change) bool { return c.Kind == kind })
}

// paired reports whether two steps are the two sides of a pair, or have no
// Dockerfile text and so are in none.
func (e *explainer) paired(base, pr int) bool { return e.ofBase[base] == e.ofPR[pr] }

// maySameContent reports whether the two sources can hold the same content:
// false for two downloads with other digests, and for two here-documents that differ.
func (e *explainer) maySameContent(base, pr int) bool {
	b, p := &e.base.Steps[base], &e.pr.Steps[pr]
	switch {
	case b.Withheld || p.Withheld:
		return true
	case b.SourceKind == snapshot.SourceHTTP && p.SourceKind == snapshot.SourceHTTP:
		return b.Material.IsZero() || p.Material.IsZero() || b.Material == p.Material
	case compare.IsDocument(b) && compare.IsDocument(p):
		return b.Fingerprints.Command == p.Fingerprints.Command
	}
	return true
}

// fromElsewhere reports, for each step of the pull request's build, whether it
// or a step before it hit without being in the base build. Another build then
// filled the cache, as an earlier push of the same pull request can.
func (e *explainer) fromElsewhere() []bool {
	out := make([]bool, len(e.pr.Steps))
	for i := range e.pr.Steps {
		s := &e.pr.Steps[i]
		out[i] = e.hit(i) && !e.inBase[s.Fingerprints.Ancestor] ||
			slices.ContainsFunc(s.Inputs, func(in int) bool { return out[in] })
	}
	return out
}

// before returns the changes of the steps before c, and notes in ev what hides
// more of them. It leaves out what the records do not tie to c: a change behind
// a step that hit, because the cache held that step with everything before it,
// and a step that the other build has before c too, as it can be in another
// stage's pair. It returns nothing when there are too many steps to look at.
func (e *explainer) before(c *compare.Step, ev *evidence) []found {
	inPR, ok := e.prWalk.walk(c.PR, e.hit)
	if !ok {
		ev.notExamined = true
		return nil
	}
	var inBase []visit
	if c.Base >= 0 {
		inBase, ok = e.baseWalk.walk(c.Base, func(s int) bool {
			i := e.ofBase[s]
			return i != none && e.steps[i].PR >= 0 && e.hit(e.steps[i].PR)
		})
		if !ok {
			ev.notExamined = true
			return nil
		}
	}
	isNew := !e.known.maybe[c.PR]
	basePast, prPast := map[snapshot.Fingerprint]bool{}, map[int]bool{}
	for _, v := range inBase {
		basePast[e.baseIdentities[v.step]] = true
	}
	if c.Base < 0 || c.PartnerUnsure {
		basePast = e.same
	}
	var out []found
	for _, v := range inPR {
		prPast[v.step] = true
		i := e.ofPR[v.step]
		if v.behindHit || i == none || basePast[e.prIdentities[v.step]] {
			continue
		}
		s := &e.steps[i]
		ev.withheld = ev.withheld || s.Withheld
		ev.notExamined = ev.notExamined || s.NotExamined
		out = append(out, e.found(s, v.keyed && isNew))
	}
	for _, v := range inBase {
		i := e.ofBase[v.step]
		if v.behindHit || i == none || e.inPR[e.base.Steps[v.step].Fingerprints.Ancestor] {
			continue
		}
		before := &e.steps[i]
		switch {
		case before.PR < 0:
			ev.withheld = ev.withheld || before.Withheld
			out = append(out, found{
				at: i, changes: before.Changes, proven: v.keyed && len(before.Changes) > 0 && isNew,
				remote: len(before.Changes) > 0 && readsRemote(e.base.Steps, e.baseWalk.keyed, v.step),
			})
		case before.Relation == match.Moved && !prPast[before.PR] && (before.Withheld || c.Withheld):
			ev.withheld = true
		case before.Relation == match.Moved && !prPast[before.PR]:
			s := &e.pr.Steps[before.PR]
			moved := report.Change{Kind: report.ChangeMoved, Step: report.Step{Text: s.Text, Lines: s.Lines}}
			out = append(out, found{at: i, changes: []report.Change{moved}, proven: v.keyed && isNew})
		}
	}
	return out
}

// keyedInputs returns, for each step, how many of its inputs splitInputs puts
// first. It reads the text of a step, which can be long, so what looks at a step
// many times uses this.
func keyedInputs(steps []snapshot.Step) []int {
	out := make([]int, len(steps))
	for i := range steps {
		keyed, _ := splitInputs(&steps[i])
		out[i] = len(keyed)
	}
	return out
}

// splitInputs splits the inputs of a step into those whose definition is in its
// cache key, as the file system that it runs on is, and those that BuildKit keys
// by the content that the step reads (CacheMap in solver/llbsolver/ops/file.go
// and exec.go at v0.34.0). The first input of a RUN is its file system, unless
// the snapshot says that all are keyed by content. The first input of a COPY is
// too, unless the COPY has only one: then that is what it copies, onto an empty
// file system.
func splitInputs(s *snapshot.Step) (keyed, content []int) {
	switch {
	case len(s.Inputs) == 0:
		return nil, nil
	case s.ContentKeyed:
		return nil, s.Inputs
	case s.Op == snapshot.OpExec:
		return s.Inputs[:1], s.Inputs[1:]
	case s.Op != snapshot.OpFile || obeysNoCache(s) == never:
		return s.Inputs, nil
	case len(s.Inputs) == 1:
		return nil, s.Inputs
	}
	return s.Inputs[:1], s.Inputs[1:]
}

// visit is a step that another descends from.
type visit struct {
	step int
	// keyed is true when the cache key of the step that the walk started from
	// covers the definition of this one.
	keyed bool
	// behindHit is true for a step that hit, and for one that is reached only
	// through such a step.
	behindHit bool
}

// walker walks the steps of one build. It keeps its buffers from one walk to
// the next.
type walker struct {
	steps []snapshot.Step
	// keyed is the result of keyedInputs.
	keyed []int
	// seen is the number of the last walk that reached each step.
	seen   []int
	number int
	visits []visit
	// lim.reportInputs is how many more inputs the walks for the report can
	// examine.
	lim *limits
}

func newWalker(steps []snapshot.Step, lim *limits) walker {
	return walker{steps: steps, keyed: keyedInputs(steps), seen: make([]int, len(steps)), lim: lim}
}

// walk returns the steps that the step from descends from, each once and by its
// strongest tie: keyed before not, and then not behind a hit. The result is
// valid until the next walk. It is false when there are too many inputs.
func (w *walker) walk(from int, hit func(int) bool) ([]visit, bool) {
	w.number++
	w.visits = w.visits[:0]
	left := w.lim.inputs
	// Each tie has a queue, and a later queue only gets a step from an earlier
	// one, so the first visit to a step is its strongest.
	var queues [4][]int
	rank := func(v visit) int {
		n := 0
		if v.behindHit {
			n += 2
		}
		if !v.keyed {
			n++
		}
		return n
	}
	expand := func(s int, v visit) bool {
		inputs := w.steps[s].Inputs
		keyed, content := inputs[:w.keyed[s]], inputs[w.keyed[s]:]
		n := len(keyed) + len(content)
		if n > left || n > w.lim.reportInputs {
			return false
		}
		left -= n
		w.lim.reportInputs -= n
		n = rank(v)
		queues[n] = append(queues[n], keyed...)
		v.keyed = false
		n = rank(v)
		queues[n] = append(queues[n], content...)
		return true
	}
	if !expand(from, visit{keyed: true}) {
		return nil, false
	}
	for n := range queues {
		for i := 0; i < len(queues[n]); i++ {
			s := queues[n][i]
			if w.seen[s] == w.number {
				continue
			}
			v := visit{step: s, keyed: n%2 == 0, behindHit: n >= 2}
			if !v.behindHit && hit(s) {
				v.behindHit = true
			}
			w.seen[s] = w.number
			w.visits = append(w.visits, v)
			if !expand(s, v) {
				return nil, false
			}
		}
	}
	return w.visits, true
}
