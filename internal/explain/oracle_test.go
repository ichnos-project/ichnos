package explain

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ichnos-project/ichnos/internal/compare"
	"github.com/ichnos-project/ichnos/pkg/report"
	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// modelInputs returns the inputs of a step whose cache keys are in the step's
// own, and those whose content is, as BuildKit v0.34.0 does it. It is written out
// rather than shared with the code under test, so that a mistake there is not
// repeated here.
func modelInputs(s *snapshot.Step) (keyed, content []int) {
	copies := s.Op == snapshot.OpFile && (strings.HasPrefix(s.Text, "COPY") || strings.HasPrefix(s.Text, "ADD"))
	for n, in := range s.Inputs {
		if copies && (n > 0 || len(s.Inputs) == 1) || s.Op == snapshot.OpExec && (n > 0 || s.ContentKeyed) {
			content = append(content, in)
		} else {
			keyed = append(keyed, in)
		}
	}
	return keyed, content
}

// mayEqual reports whether step i of one build and step j of the other have one
// cache key if all the content that the records do not identify is the same.
func mayEqual(b, p []snapshot.Step, i, j int) bool {
	x, y := &b[i], &p[j]
	if x.Op != y.Op || x.SourceKind != y.SourceKind || x.Environment != y.Environment ||
		x.Fingerprints.Command != y.Fingerprints.Command || x.Fingerprints.Other != y.Fingerprints.Other {
		return false
	}
	keyedX, contentX := modelInputs(x)
	keyedY, contentY := modelInputs(y)
	return slices.EqualFunc(keyedX, keyedY, func(k, l int) bool { return mayEqual(b, p, k, l) }) &&
		slices.EqualFunc(contentX, contentY, func(k, l int) bool {
			from, to := &b[k], &p[l]
			switch {
			case from.SourceKind == snapshot.SourceHTTP && to.SourceKind == snapshot.SourceHTTP:
				return from.Material.IsZero() || to.Material.IsZero() || from.Material == to.Material
			case from.Op == snapshot.OpFile && to.Op == snapshot.OpFile && from.Text == "" && to.Text == "":
				return from.Fingerprints.Command == to.Fingerprints.Command
			}
			return true
		})
}

// certainlyEqual reports whether the two steps have one cache key even if no
// content that the records do not identify is the same.
func certainlyEqual(b, p []snapshot.Step, i, j int) bool {
	x, y := &b[i], &p[j]
	remote := x.SourceKind == snapshot.SourceHTTP || x.SourceKind == snapshot.SourceGit
	return x.Op == y.Op && x.SourceKind == y.SourceKind && x.Environment == y.Environment &&
		x.SourceKind != snapshot.SourceLocal && (!remote || !x.Material.IsZero()) && x.Material == y.Material &&
		x.Fingerprints == y.Fingerprints &&
		slices.EqualFunc(x.Inputs, y.Inputs, func(k, l int) bool { return certainlyEqual(b, p, k, l) })
}

// stepOf returns the step of a miss. Only one step of a build has its line.
func stepOf(p []snapshot.Step, m *report.Miss) int {
	return slices.IndexFunc(p, func(s snapshot.Step) bool { return s.Op != snapshot.OpSource && s.Lines == m.Step.Lines })
}

// inBase reports whether a step of the base build is equal to step j.
func inBase(b, p []snapshot.Step, j int, equal func(b, p []snapshot.Step, i, j int) bool) bool {
	for i := range b {
		if equal(b, p, i, j) {
			return true
		}
	}
	return false
}

// untrue returns a definite cause in r that the model disproves, or "". The
// steps are those of the two builds before anything was withheld.
func untrue(b, p []snapshot.Step, r *report.Report) string {
	for _, m := range r.Platforms[0].Misses {
		j := stepOf(p, &m)
		wrong := ""
		switch m.Cause {
		case report.CauseInputChanged:
			if inBase(b, p, j, mayEqual) {
				wrong = "the base build can have run it"
			}
		case report.CauseNoCacheImport, report.CauseCacheImportFailed, report.CauseCacheNotUsed, report.CauseIncompleteCache:
			if !inBase(b, p, j, certainlyEqual) {
				wrong = "the base build may never have run it"
			}
		case report.CauseEarlierMiss, report.CauseNoCache, report.CauseEvicted, report.CauseUnknown:
		}
		if wrong != "" {
			return fmt.Sprintf("%s, but %s\nbase\n%spull request\n%s", summary(&r.Platforms[0], &m), wrong, describe(b), describe(p))
		}
	}
	return ""
}

func describe(steps []snapshot.Step) string {
	out := ""
	for i, s := range steps {
		out += fmt.Sprintf("  %d %s%s %q reads %v, vertex %d\n", i, s.Op, s.SourceKind, s.Text, s.Inputs, s.Vertex)
	}
	return out
}

// stages makes a build of one to three stages whose lines often repeat those of
// another. next(n) chooses a number below n, and version stands for what the
// build found behind each URL.
func stages(next func(int) int, version int) []snapshot.Step {
	var steps []snapshot.Step
	add := func(s snapshot.Step) int {
		steps = append(steps, s)
		return len(steps) - 1
	}
	var ends []int
	for range 1 + next(3) {
		var last int
		switch image := []string{"a", "b"}[next(2)]; {
		case next(4) == 0:
			last = none
		case len(ends) > 0 && next(3) == 0:
			last = ends[next(len(ends))]
		default:
			last = add(from(image))
		}
		root := func(more ...int) []int {
			if last == none {
				return more
			}
			return append([]int{last}, more...)
		}
		for range 1 + next(3) {
			vertex, name := []int{missed, missed, hit, silent}[next(4)], next(3)
			copies := func(text, own string, source int) snapshot.Step {
				return with(file(fmt.Sprintf(text, name), vertex, root(source)...), command(own))
			}
			switch next(8) {
			case 0, 1:
				last = add(run(fmt.Sprint("make", name), vertex, root()...))
			case 2:
				last = add(copies("ADD r#%d .", "add", add(git("r", fmt.Sprint(name)))))
			case 3:
				url := source(snapshot.SourceHTTP, fmt.Sprint("u", name), fmt.Sprint(name*version%2))
				if version == 0 {
					url.Material = snapshot.Fingerprint{}
				}
				last = add(copies("ADD u%d/f .", "add", add(url)))
			case 4:
				last = add(copies("COPY --from=i%d f .", "copy", add(source(snapshot.SourceImage, fmt.Sprint("i", name)))))
			case 5:
				s := copies("COPY %d/f .", "copy", add(source(snapshot.SourceLocal, "context")))
				s.Fingerprints.Paths = id(name)
				last = add(s)
			case 6:
				last = add(copies("COPY <<EOF%d /f", "document", add(with(file("", silent), command(fmt.Sprint(name))))))
			case 7:
				if len(ends) == 0 {
					continue
				}
				mount := run(fmt.Sprintf("--mount=from=s%d m", name), vertex, root(ends[next(len(ends))])...)
				mount.ContentKeyed = last == none
				last = add(with(mount, command("mount")))
			}
		}
		if last != none {
			ends = append(ends, last)
		}
	}
	if len(steps) == 0 {
		add(from("a"))
	}
	return steps
}

// collapse makes one step of equal ones, as BuildKit does, and gives each its
// line and fingerprints.
func collapse(steps []snapshot.Step) []snapshot.Step {
	built := build(0, steps...).Platforms[0].Steps
	index := make([]int, len(steps))
	var out []snapshot.Step
	for i, s := range built {
		inputs := s.Inputs
		s.Inputs = nil
		for _, in := range inputs {
			s.Inputs = append(s.Inputs, index[in])
		}
		index[i] = slices.IndexFunc(out, func(o snapshot.Step) bool {
			return o.Op == s.Op && o.SourceKind == s.SourceKind && o.Fingerprints == s.Fingerprints && slices.Equal(o.Inputs, s.Inputs)
		})
		if index[i] < 0 {
			index[i] = len(out)
			out = append(out, s)
		}
	}
	return out
}

// redact withholds some of the lines, each as if it held a credential, after it
// writes some of the RUN lines in another way that gives the same command.
func redact(steps []snapshot.Step, next func(int) int) []snapshot.Step {
	steps = slices.Clone(steps)
	for i := range steps {
		s := &steps[i]
		if name, ok := strings.CutPrefix(s.Text, "RUN "); ok && !strings.HasPrefix(name, "--") {
			forms := [...]string{s.Text, "run  " + name, `RUN ["/bin/sh","-c","` + name + `"]`, "RUN " + name[:1] + "\\\n" + name[1:], "RUN <<E\n" + name + "\nE"}
			s.Text = forms[next(len(forms))]
		}
		if s.Op != snapshot.OpSource && s.Text != "" && next(6) == 0 {
			s.Withheld, s.Fingerprints.Command = true, id("***")
			// What is withheld can be outside the line, as in a build argument.
			if next(3) > 0 {
				s.Text = s.Text[:next(len(s.Text)+1)] + "***"
			}
		}
		if s.SourceKind != snapshot.SourceGit {
			s.Fingerprints.Ancestor = snapshot.Fingerprint{}
		}
	}
	return steps
}

// checkModel makes two builds with next and returns what the model disproves in
// their report, or "". It adds the causes of the report to causes.
func checkModel(next func(int) int, hide bool, causes map[report.Cause]int) string {
	b, p := collapse(stages(next, 1)), collapse(stages(next, next(3)))
	base, pr := b, p
	if hide {
		base, pr = redact(b, next), redact(p, next)
	}
	baseBuild, prBuild := build(1, base...), build(next(2), pr...)
	if next(4) == 0 {
		prBuild.Vertices = append(prBuild.Vertices, snapshot.Vertex{Kind: snapshot.VertexCacheImport, Errored: true})
	}
	r := Report(baseBuild, prBuild, compare.Builds(baseBuild, prBuild))
	for _, m := range r.Platforms[0].Misses {
		causes[m.Cause]++
	}
	if p := problem(r, defaultLimits()); p != "" {
		return p
	}
	return untrue(b, p, r)
}

// numbers returns a function that gives numbers below n, the same ones for each
// seed (xorshift64).
func numbers(seed uint64) func(n int) int {
	return func(n int) int {
		seed ^= seed << 13
		seed ^= seed >> 7
		seed ^= seed << 17
		return int(seed>>33) % n
	}
}

// TestCausesAreTrue checks the causes of many small builds against the model.
func TestCausesAreTrue(t *testing.T) {
	for _, hide := range []bool{false, true} {
		t.Run(fmt.Sprint("withheld ", hide), func(t *testing.T) {
			next := numbers(1)
			causes := map[report.Cause]int{}
			for range 10_000 {
				if wrong := checkModel(next, hide, causes); wrong != "" {
					t.Fatal(wrong)
				}
			}
			for _, c := range []report.Cause{
				report.CauseInputChanged, report.CauseIncompleteCache, report.CauseCacheNotUsed,
				report.CauseNoCacheImport, report.CauseCacheImportFailed, report.CauseUnknown,
			} {
				if causes[c] < 10 {
					t.Errorf("only %d misses have cause %s, so the test shows little about it", causes[c], c)
				}
			}
		})
	}
}

// keyedBefore returns the steps whose cache keys are in that of step i.
func keyedBefore(steps []snapshot.Step, i int) []int {
	keyed, _ := modelInputs(&steps[i])
	out := slices.Clone(keyed)
	for _, in := range keyed {
		out = append(out, keyedBefore(steps, in)...)
	}
	return out
}

// whyUndecided returns why the report cannot name the cause of the miss of step
// j, although no step of the base build can have its key, or "".
func whyUndecided(b, p []snapshot.Step, j int, pairs []compare.Step) string {
	before := keyedBefore(p, j)
	partner := -1
	pairOf := map[int]int{}
	for _, c := range pairs {
		if c.PR == j {
			partner = c.Base
		}
		if c.Base >= 0 {
			pairOf[c.Base] = c.PR
		}
	}
	for _, i := range before {
		if p[i].Vertex == hit {
			return "a hit covers the change"
		}
	}
	if partner >= 0 {
		inBase := keyedBefore(b, partner)
		for i, pr := range pairOf {
			if pr >= 0 && slices.Contains(inBase, i) != slices.Contains(before, pr) {
				return "a line before it is paired with one in another place"
			}
		}
	}
	return ""
}

// TestProvenMissesAreNotUnknown checks the other direction: with nothing
// withheld, a miss has a definite cause when the model shows that the base build
// cannot have run the step, or that it did. The test counts the exceptions,
// where the report cannot name the change. Both builds start each stage from an
// image, because no change says that a stage now starts from scratch.
func TestProvenMissesAreNotUnknown(t *testing.T) {
	fromScratch := func(steps []snapshot.Step) bool {
		for i := range steps {
			if keyed, _ := modelInputs(&steps[i]); len(keyed) == 0 && steps[i].Op != snapshot.OpSource && steps[i].Text != "" {
				return true
			}
		}
		return false
	}
	next := numbers(3)
	exceptions := map[string]int{}
	isNew, same := 0, 0
	for range 15_000 {
		b, p := collapse(stages(next, 1)), collapse(stages(next, next(3)))
		if fromScratch(b) || fromScratch(p) {
			continue
		}
		base, pr := build(1, b...), build(1, p...)
		b, p = base.Platforms[0].Steps, pr.Platforms[0].Steps
		c := compare.Builds(base, pr)
		r := Report(base, pr, c)
		for _, m := range r.Platforms[0].Misses {
			if m.Cause == report.CauseEarlierMiss {
				continue
			}
			j := stepOf(p, &m)
			why := ""
			switch {
			case !inBase(b, p, j, mayEqual):
				isNew++
				if m.Cause != report.CauseUnknown {
					continue
				}
				why = whyUndecided(b, p, j, c.Platforms[0].Steps)
			case inBase(b, p, j, certainlyEqual):
				same++
				if m.Cause != report.CauseUnknown {
					continue
				}
			default:
				continue
			}
			if why == "" {
				t.Fatalf("%s, but the records settle it\nbase\n%spull request\n%s", summary(&r.Platforms[0], &m), describe(b), describe(p))
			}
			exceptions[why]++
		}
	}
	total := 0
	for _, n := range exceptions {
		total += n
	}
	t.Logf("%d new steps and %d of the base build, with exceptions %v", isNew, same, exceptions)
	if isNew < 1000 || same < 100 || total*10 > isNew {
		t.Errorf("%d exceptions in %d new steps and %d of the base build", total, isNew, same)
	}
}

// TestModel checks that the model itself tells the cases apart.
func TestModel(t *testing.T) {
	url := func(digest ...string) snapshot.Step { return source(snapshot.SourceHTTP, "u", digest...) }
	context := source(snapshot.SourceLocal, "c")
	for _, tt := range []struct {
		name         string
		base, pr     snapshot.Step
		may, certain bool
	}{
		{"equal file", url("1"), url("1"), true, true},
		{"another file", url("1"), url("2"), false, false},
		{"unknown file", url(), url("2"), true, false},
		{"unknown files", url(), url(), true, false},
		{"another commit", git("r", "1"), git("r", "2"), true, false},
		{"context", context, context, true, false},
	} {
		add := func(s snapshot.Step) []snapshot.Step {
			return build(0, from("a"), s, file("ADD x .", missed, 0, 1)).Platforms[0].Steps
		}
		b, p := add(tt.base), add(tt.pr)
		if may, certain := mayEqual(b, p, 2, 2), certainlyEqual(b, p, 2, 2); may != tt.may || certain != tt.certain {
			t.Errorf("%s: mayEqual, certainlyEqual = %v, %v, want %v, %v", tt.name, may, certain, tt.may, tt.certain)
		}
	}
}
