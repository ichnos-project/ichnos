package match

import (
	"cmp"
	"fmt"
	"math/bits"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ichnos-project/ichnos/internal/collect"
	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// maxSteps is the most steps that the collector keeps from a build record.
const maxSteps = 100_000

// dockerfile returns a platform with one step for each line. As BuildKit gives
// them, a line that starts with "COPY --link" has a merge step as well, and one
// that starts with "FROM onbuild" has the steps of two ONBUILD RUN triggers.
func dockerfile(lines ...string) *snapshot.Platform {
	p := &snapshot.Platform{Steps: make([]snapshot.Step, 0, len(lines))}
	for i, text := range lines {
		s := snapshot.Step{Op: snapshot.OpExec, Text: text, Lines: snapshot.Lines{Start: i + 1, End: i + 1}}
		switch {
		case strings.HasPrefix(text, "FROM"):
			s.Op = snapshot.OpSource
		case strings.HasPrefix(text, "COPY"):
			s.Op = snapshot.OpFile
		}
		p.Steps = append(p.Steps, s)
		if strings.HasPrefix(text, "COPY --link") {
			s.Op = snapshot.OpMerge
			p.Steps = append(p.Steps, s)
		}
		if strings.HasPrefix(text, "FROM onbuild") {
			s.Op = snapshot.OpExec
			p.Steps = append(p.Steps, s, s)
		}
	}
	return p
}

func TestSteps(t *testing.T) {
	for _, tt := range []struct {
		name     string
		base, pr *snapshot.Platform
		want     []Pair
	}{
		{"no steps", dockerfile(), dockerfile(), []Pair{}},
		{"nil steps", &snapshot.Platform{}, &snapshot.Platform{}, []Pair{}},
		{"no base steps", dockerfile(), dockerfile("RUN a", "RUN b"), []Pair{{-1, 0, Added}, {-1, 1, Added}}},
		{"no pull request steps", dockerfile("RUN a", "RUN b"), dockerfile(), []Pair{{0, -1, Removed}, {1, -1, Removed}}},
		{"one equal step", dockerfile("RUN a"), dockerfile("RUN a"), []Pair{{0, 0, Same}}},
		{"one changed step", dockerfile("RUN a"), dockerfile("RUN b"), []Pair{{0, 0, Replaced}}},
		{"one step with another keyword and the same operation", dockerfile("RUN a"), dockerfile("ONBUILD RUN a"), []Pair{{-1, 0, Added}, {0, -1, Removed}}},
		{"one step of another instruction", dockerfile("RUN a"), dockerfile("COPY a b"), []Pair{{-1, 0, Added}, {0, -1, Removed}}},
		{
			"every line equal", dockerfile("FROM a", "RUN b", "COPY c d"), dockerfile("FROM a", "RUN b", "COPY c d"),
			[]Pair{{0, 0, Same}, {1, 1, Same}, {2, 2, Same}},
		},
		{
			"every line different", dockerfile("FROM a", "RUN b", "COPY c d"), dockerfile("FROM e", "RUN f", "COPY g h"),
			[]Pair{{0, 0, Replaced}, {1, 1, Replaced}, {2, 2, Replaced}},
		},
		{
			"every line the same text, one added", dockerfile("RUN a", "RUN a"), dockerfile("RUN a", "RUN a", "RUN a"),
			[]Pair{{0, 0, Same}, {1, 1, Same}, {-1, 2, Added}},
		},
		{
			"every line the same text, one removed", dockerfile("RUN a", "RUN a", "RUN a"), dockerfile("RUN a", "RUN a"),
			[]Pair{{0, 0, Same}, {1, 1, Same}, {2, -1, Removed}},
		},
		{
			"repeated line at the end of a gap", dockerfile("FROM a", "RUN x", "RUN r", "COPY c d", "RUN r"), dockerfile("FROM a", "RUN r", "COPY c d", "RUN r"),
			[]Pair{{0, 0, Same}, {1, -1, Removed}, {2, 1, Same}, {3, 2, Same}, {4, 3, Same}},
		},
		{
			"step added at the start", dockerfile("RUN b"), dockerfile("RUN a", "RUN b"),
			[]Pair{{-1, 0, Added}, {0, 1, Same}},
		},
		{
			"step removed at the start", dockerfile("RUN a", "RUN b"), dockerfile("RUN b"),
			[]Pair{{0, -1, Removed}, {1, 0, Same}},
		},
		{
			"changed steps pair in order, and the last is added", dockerfile("RUN a", "RUN b", "FROM z"), dockerfile("RUN c", "RUN d", "RUN e", "FROM z"),
			[]Pair{{0, 0, Replaced}, {1, 1, Replaced}, {-1, 2, Added}, {2, 3, Same}},
		},
		{
			"changed steps pair in order, and the last is removed", dockerfile("RUN a", "RUN b", "RUN c", "FROM z"), dockerfile("RUN d", "RUN e", "FROM z"),
			[]Pair{{0, 0, Replaced}, {1, 1, Replaced}, {2, -1, Removed}, {3, 2, Same}},
		},
		{
			"changed steps do not pair across a line that both have", dockerfile("RUN a", "FROM z"), dockerfile("FROM z", "RUN b"),
			[]Pair{{0, -1, Removed}, {1, 0, Same}, {-1, 1, Added}},
		},
		{
			"changed steps of two instructions in another order", dockerfile("RUN a", "COPY b c", "FROM z"), dockerfile("COPY d e", "RUN f", "FROM z"),
			[]Pair{{1, 0, Replaced}, {0, 1, Replaced}, {2, 2, Same}},
		},
		{
			"two neighbors swapped", dockerfile("FROM z", "RUN a", "RUN b"), dockerfile("FROM z", "RUN b", "RUN a"),
			[]Pair{{0, 0, Same}, {2, 1, Moved}, {1, 2, Same}},
		},
		{
			"step moved to the end", dockerfile("RUN a", "RUN b", "RUN c"), dockerfile("RUN b", "RUN c", "RUN a"),
			[]Pair{{1, 0, Same}, {2, 1, Same}, {0, 2, Moved}},
		},
		{
			"step moved to the start", dockerfile("RUN a", "RUN b", "RUN c"), dockerfile("RUN c", "RUN a", "RUN b"),
			[]Pair{{2, 0, Moved}, {0, 1, Same}, {1, 2, Same}},
		},
		{
			"step moved next to a removed one", dockerfile("FROM z", "RUN x", "RUN a", "RUN b"), dockerfile("RUN b", "FROM z", "RUN a"),
			[]Pair{{3, 0, Moved}, {0, 1, Same}, {1, -1, Removed}, {2, 2, Same}},
		},
		{
			"removed step between crossing ones", dockerfile("COPY c d", "COPY c d", "RUN a"), dockerfile("RUN b", "COPY c d"),
			[]Pair{{2, 0, Replaced}, {0, 1, Same}, {1, -1, Removed}},
		},
		{
			"removed step before a replaced one", dockerfile("COPY c d", "RUN a"), dockerfile("RUN b"),
			[]Pair{{0, -1, Removed}, {1, 0, Replaced}},
		},
		{
			"repeated lines swapped between changed ones",
			dockerfile("RUN r", "COPY c d", "FROM z", "RUN r", "COPY c d", "FROM y"),
			dockerfile("RUN r", "COPY c d", "FROM z", "COPY c d", "RUN r", "FROM y"),
			[]Pair{{0, 0, Same}, {1, 1, Same}, {2, 2, Same}, {4, 3, Moved}, {3, 4, Same}, {5, 5, Same}},
		},
		{
			"repeated line between changed ones",
			dockerfile("RUN r", "FROM z", "RUN a", "RUN r", "RUN b"),
			dockerfile("RUN r", "FROM z", "RUN c", "RUN r", "RUN d"),
			[]Pair{{0, 0, Same}, {1, 1, Same}, {2, 2, Replaced}, {3, 3, Same}, {4, 4, Replaced}},
		},
		{
			"both steps of a changed COPY --link", dockerfile("COPY --link a b"), dockerfile("COPY --link c b"),
			[]Pair{{0, 0, Replaced}, {1, 1, Replaced}},
		},
		{
			"both steps of a moved COPY --link", dockerfile("RUN a", "RUN b", "RUN c", "COPY --link d e"), dockerfile("COPY --link d e", "RUN a", "RUN b", "RUN c"),
			[]Pair{{3, 0, Moved}, {4, 1, Moved}, {0, 2, Same}, {1, 3, Same}, {2, 4, Same}},
		},
		{
			"removed step before a moved one", dockerfile("FROM z", "COPY x y", "RUN a", "RUN b"), dockerfile("FROM z", "RUN b", "RUN a"),
			[]Pair{{0, 0, Same}, {1, -1, Removed}, {3, 1, Moved}, {2, 2, Same}},
		},
		{
			"stages with ONBUILD triggers swapped", dockerfile("FROM onbuild AS a", "FROM onbuild AS b"), dockerfile("FROM onbuild AS b", "FROM onbuild AS a"),
			[]Pair{{3, 0, Moved}, {4, 1, Moved}, {5, 2, Moved}, {0, 3, Same}, {1, 4, Same}, {2, 5, Same}},
		},
		{
			"COPY that gains --link", dockerfile("COPY a b"), dockerfile("COPY --link a b"),
			[]Pair{{0, 0, Replaced}, {-1, 1, Added}},
		},
		{
			"keywords in another case, indented or continued", dockerfile("run a", "FROM z", "RUN b"), dockerfile(" \tRun c", "FROM z", "RUN\\\nd"),
			[]Pair{{0, 0, Replaced}, {1, 1, Same}, {2, 2, Replaced}},
		},
		{
			"keyword alone", dockerfile("RUN"), dockerfile("RUN a"),
			[]Pair{{0, 0, Replaced}},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := Steps(tt.base, tt.pr)
			if !slices.Equal(got, tt.want) || got == nil {
				t.Errorf("Steps() = %v, want %v", got, tt.want)
			}
			checkPairs(t, tt.base, tt.pr, got)
		})
	}
}

// TestStepsOrder checks that steps are aligned in Dockerfile order, whatever
// their order in the snapshot, and that those without text are left out.
func TestStepsOrder(t *testing.T) {
	at := func(line int, op snapshot.OpType, text string) snapshot.Step {
		return snapshot.Step{Op: op, Text: text, Lines: snapshot.Lines{Start: line, End: line}}
	}
	base := &snapshot.Platform{Steps: []snapshot.Step{
		at(1, snapshot.OpSource, "FROM a"),
		{Op: snapshot.OpSource, SourceKind: snapshot.SourceLocal},
		at(4, snapshot.OpExec, "RUN c"),
		at(3, snapshot.OpExec, "RUN b"),
		{Op: snapshot.OpNone},
	}}
	pr := &snapshot.Platform{Steps: []snapshot.Step{
		{Op: snapshot.OpSource, SourceKind: snapshot.SourceLocal},
		at(1, snapshot.OpSource, "FROM a"),
		at(2, snapshot.OpExec, "RUN b"),
		at(3, snapshot.OpExec, "RUN c"),
		{Op: snapshot.OpNone},
	}}
	want := []Pair{{0, 1, Same}, {3, 2, Same}, {2, 3, Same}}
	if got := Steps(base, pr); !slices.Equal(got, want) {
		t.Errorf("Steps() = %v, want %v", got, want)
	}
}

// TestStepsSharedLines checks that the steps of one line keep their snapshot
// order, with enough lines that an unstable sort would swap some of them.
func TestStepsSharedLines(t *testing.T) {
	const lines = 50
	platform := func(lineAt func(i int) int) *snapshot.Platform {
		p := &snapshot.Platform{}
		for i := range lines {
			line := lineAt(i)
			s := snapshot.Step{Op: snapshot.OpFile, Text: fmt.Sprintf("COPY --link f%d .", line), Lines: snapshot.Lines{Start: line, End: line}}
			p.Steps = append(p.Steps, s)
			s.Op = snapshot.OpMerge
			p.Steps = append(p.Steps, s)
		}
		return p
	}
	base := platform(func(i int) int { return lines - i })
	pr := platform(func(i int) int { return i*7%lines + 1 })
	pairs := Steps(base, pr)
	checkPairs(t, base, pr, pairs)
	for _, p := range pairs {
		if p.Relation != Same {
			t.Errorf("Steps() has %v, want only %s pairs", p, Same)
		}
	}
}

// TestStepsAddedTrigger checks that a new trigger of one operation does not
// renumber the line's triggers of another.
func TestStepsAddedTrigger(t *testing.T) {
	trigger := func(line int, op snapshot.OpType, text string) snapshot.Step {
		return snapshot.Step{Op: op, Text: text, Lines: snapshot.Lines{Start: line, End: line}}
	}
	base := &snapshot.Platform{Steps: []snapshot.Step{
		trigger(1, snapshot.OpExec, "FROM onbuild AS a"),
		trigger(2, snapshot.OpExec, "FROM onbuild AS b"),
	}}
	pr := &snapshot.Platform{Steps: []snapshot.Step{
		trigger(1, snapshot.OpExec, "FROM onbuild AS b"),
		trigger(2, snapshot.OpFile, "FROM onbuild AS a"),
		trigger(2, snapshot.OpExec, "FROM onbuild AS a"),
	}}
	want := []Pair{{1, 0, Moved}, {-1, 1, Added}, {0, 2, Same}}
	if got := Steps(base, pr); !slices.Equal(got, want) {
		t.Errorf("Steps() = %v, want %v", got, want)
	}
}

// TestStepsRepeatedTriggers checks that two steps with equal text are never
// Replaced, even when they are different triggers of a repeated line.
func TestStepsRepeatedTriggers(t *testing.T) {
	trigger := func(line int) snapshot.Step {
		return snapshot.Step{Op: snapshot.OpExec, Text: "FROM onbuild", Lines: snapshot.Lines{Start: line, End: line}}
	}
	base := &snapshot.Platform{Steps: []snapshot.Step{trigger(1), trigger(1)}}
	pr := &snapshot.Platform{Steps: []snapshot.Step{trigger(1), trigger(2)}}
	want := []Pair{{0, 0, Same}, {1, 1, Same}}
	if got := Steps(base, pr); !slices.Equal(got, want) {
		t.Errorf("Steps() = %v, want %v", got, want)
	}
}

// TestStepsOperation checks that steps of different operations never pair,
// whether their text is equal or only their instruction is.
func TestStepsOperation(t *testing.T) {
	file := snapshot.Step{Op: snapshot.OpFile, Text: "COPY --link a b", Lines: snapshot.Lines{Start: 1, End: 1}}
	merge := file
	merge.Op = snapshot.OpMerge
	changed := merge
	changed.Text = "COPY --link c b"
	base := &snapshot.Platform{Steps: []snapshot.Step{file}}
	for _, step := range []snapshot.Step{merge, changed} {
		pr := &snapshot.Platform{Steps: []snapshot.Step{step}}
		want := []Pair{{-1, 0, Added}, {0, -1, Removed}}
		if got := Steps(base, pr); !slices.Equal(got, want) {
			t.Errorf("Steps() for %s %q = %v, want %v", step.Op, step.Text, got, want)
		}
	}
}

// TestStepsExhaustive checks every pair of Dockerfiles of up to four lines
// drawn from four.
func TestStepsExhaustive(t *testing.T) {
	files := [][]string{nil}
	for start := 0; len(files[start]) < 4; start++ {
		for _, line := range []string{"RUN a", "RUN b", "COPY c d", "FROM onbuild"} {
			files = append(files, append(slices.Clone(files[start]), line))
		}
	}
	for _, b := range files {
		for _, p := range files {
			base, pr := dockerfile(b...), dockerfile(p...)
			checkPairs(t, base, pr, Steps(base, pr))
			if t.Failed() {
				t.Fatalf("Steps(%q, %q) is wrong", b, p)
			}
		}
	}
}

// checkPairs checks what holds for the pairs of any two builds.
func checkPairs(t *testing.T, base, pr *snapshot.Platform, pairs []Pair) {
	t.Helper()
	baseLine, prLine := dockerfileOrder(base), dockerfileOrder(pr)
	seenBase, seenPR := make([]bool, len(base.Steps)), make([]bool, len(pr.Steps))
	lastInOrder, lastPR := -1, -1
	for _, p := range pairs {
		if (p.Base == -1) != (p.Relation == Added) || (p.PR == -1) != (p.Relation == Removed) {
			t.Errorf("Steps() has %v, with an index that does not fit its relation", p)
			return
		}
		if p.Base >= 0 {
			if seenBase[p.Base] {
				t.Errorf("Steps() has base step %d twice", p.Base)
			}
			seenBase[p.Base] = true
		}
		if p.PR >= 0 {
			if prLine[p.PR] <= lastPR {
				t.Errorf("Steps() has pull request step %d out of order", p.PR)
			}
			lastPR = prLine[p.PR]
			seenPR[p.PR] = true
		}
		switch p.Relation {
		case Same, Moved, Replaced:
			b, s := base.Steps[p.Base], pr.Steps[p.PR]
			if b.Op != s.Op || (b.Text == s.Text) != (p.Relation != Replaced) {
				t.Errorf("Steps() has %v for %s %q and %s %q", p, b.Op, b.Text, s.Op, s.Text)
			}
			if p.Relation == Same {
				if baseLine[p.Base] <= lastInOrder {
					t.Errorf("Steps() has %v out of base order", p)
				}
				lastInOrder = baseLine[p.Base]
			}
		case Removed:
			if baseLine[p.Base] <= lastInOrder {
				t.Errorf("Steps() has %v out of base order", p)
			}
			lastInOrder = baseLine[p.Base]
		case Added:
		default:
			t.Errorf("Steps() has the unknown relation %q", p.Relation)
		}
	}
	for i, s := range base.Steps {
		if seenBase[i] != (s.Text != "") {
			t.Errorf("Steps() has base step %d = %v, want %v", i, seenBase[i], s.Text != "")
		}
	}
	for i, s := range pr.Steps {
		if seenPR[i] != (s.Text != "") {
			t.Errorf("Steps() has pull request step %d = %v, want %v", i, seenPR[i], s.Text != "")
		}
	}
}

// dockerfileOrder returns the place of each step of p in Dockerfile order.
func dockerfileOrder(p *snapshot.Platform) []int {
	order := make([]int, len(p.Steps))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(x, y int) int {
		return cmp.Compare(p.Steps[x].Lines.Start, p.Steps[y].Lines.Start)
	})
	place := make([]int, len(order))
	for i, s := range order {
		place[s] = i
	}
	return place
}

// TestLongestRun compares longestRun with a search of every subset, for every
// order of up to six matches.
func TestLongestRun(t *testing.T) {
	var check func(order, rest []int)
	check = func(order, rest []int) {
		if len(rest) == 0 {
			checkLongestRun(t, order)
			return
		}
		for i := range rest {
			check(append(slices.Clone(order), rest[i]), slices.Delete(slices.Clone(rest), i, i+1))
		}
	}
	for n := range 7 {
		rest := make([]int, n)
		for i := range rest {
			rest[i] = i
		}
		check(nil, rest)
	}
}

func checkLongestRun(t *testing.T, order []int) {
	t.Helper()
	longest, earliestEnd := 0, -1
	for set := range uint(1) << len(order) {
		last, rising := -1, true
		for i, b := range order {
			if set&(1<<i) != 0 {
				rising = rising && b > last
				last = b
			}
		}
		n := bits.OnesCount(set)
		if rising && (n > longest || n == longest && last < earliestEnd) {
			longest, earliestEnd = n, last
		}
	}

	matches := make([]position, len(order))
	for i, b := range order {
		matches[i] = position{base: b, pr: i}
	}
	n, last := 0, -1
	for i, kept := range longestRun(matches) {
		if !kept {
			continue
		}
		if order[i] <= last {
			t.Errorf("longestRun(%v) keeps %d after %d", order, order[i], last)
		}
		n, last = n+1, order[i]
	}
	if n != longest || last != earliestEnd {
		t.Errorf("longestRun(%v) keeps %d matches that end at %d, want %d that end at %d", order, n, last, longest, earliestEnd)
	}
}

// TestStepsLab aligns the builds of every lab scenario. Each scenario lists
// the Dockerfile lines that are not the same in both builds, as
// lab/README.md describes them.
func TestStepsLab(t *testing.T) {
	type difference struct {
		base, pr int
		relation Relation
	}
	want := map[string][]difference{
		"added-copy":               {{0, 7, Added}},
		"added-env":                nil,
		"added-step":               {{0, 3, Added}},
		"added-user":               nil,
		"bind-mount":               nil,
		"cache-mount-from":         nil,
		"changed-base-image":       {{1, 1, Replaced}},
		"changed-build-arg":        nil,
		"changed-copy-file":        nil,
		"changed-dockerignore":     nil,
		"changed-instruction":      {{4, 4, Replaced}},
		"changed-next-to-added":    {{4, 4, Replaced}, {0, 5, Added}},
		"continued-line":           {{4, 4, Replaced}},
		"control":                  nil,
		"copy-link":                {{4, 4, Replaced}},
		"failed-cache-import":      nil,
		"git-context-dockerignore": nil,
		"identical-lines":          {{0, 4, Added}},
		"many-steps":               {{11, 11, Replaced}},
		"min-mode-needed":          {{7, 7, Replaced}},
		"multi-stage":              nil,
		"named-context":            nil,
		"no-cache-filter":          nil,
		"no-cache-import":          nil,
		"one-failed-cache-import":  nil,
		"overwritten-cache":        nil,
		"registry-cache":           nil,
		"remote-add":               nil,
		"removed-step":             {{3, 0, Removed}},
		"reordered-steps":          {{5, 4, Moved}},
		"rerun-stage":              {{0, 7, Added}},
		"rotating-build-arg":       nil,
		"scratch-image":            nil,
		"subdirectory-context":     nil,
		"two-cache-imports":        {{0, 7, Added}},
		"two-platforms":            nil,
		"wildcard-copy":            nil,
	}
	dirs, err := filepath.Glob(filepath.Join("..", "..", "testdata", "buildkit-*", "*"))
	if err != nil {
		t.Fatalf("Glob() error = %v", err)
	}
	found := map[string]bool{}
	for _, dir := range dirs {
		scenario := filepath.Base(dir)
		found[scenario] = true
		t.Run(filepath.Base(filepath.Dir(dir))+"/"+scenario, func(t *testing.T) {
			differences, listed := want[scenario]
			if !listed {
				t.Fatalf("scenario %s has no expected alignment", scenario)
			}
			base, pr := labSnapshot(t, dir, "base"), labSnapshot(t, dir, "pr")
			if len(base.Platforms) == 0 || len(base.Platforms) != len(pr.Platforms) {
				t.Fatalf("%s has %d and %d platforms, want the same number and at least one", scenario, len(base.Platforms), len(pr.Platforms))
			}
			for i := range base.Platforms {
				b, p := &base.Platforms[i], &pr.Platforms[i]
				pairs := Steps(b, p)
				checkPairs(t, b, p, pairs)
				var got []difference
				for _, pair := range pairs {
					if pair.Relation == Same {
						continue
					}
					d := difference{relation: pair.Relation}
					if pair.Base >= 0 {
						d.base = b.Steps[pair.Base].Lines.Start
					}
					if pair.PR >= 0 {
						d.pr = p.Steps[pair.PR].Lines.Start
					}
					got = append(got, d)
				}
				if !slices.Equal(got, differences) {
					t.Errorf("Steps() for %s on %s differs at %v, want %v", scenario, p.Platform, got, differences)
				}
			}
		})
	}
	for scenario := range want {
		if !found[scenario] {
			t.Errorf("scenario %s has no records in testdata", scenario)
		}
	}
}

func labSnapshot(t *testing.T, dir, name string) *snapshot.Snapshot {
	t.Helper()
	path := filepath.Join(dir, name+".dockerbuild")
	rec, err := collect.NewBundleCollector().Collect(t.Context(), collect.Source{Path: path})
	if err != nil {
		t.Fatalf("Collect(%q) error = %v", path, err)
	}
	s, err := collect.Snapshot(t.Context(), rec)
	if err != nil {
		t.Fatalf("Snapshot(%q) error = %v", path, err)
	}
	return s
}

type largeBuild struct {
	name     string
	base, pr *snapshot.Platform
}

// largeBuilds returns builds of n steps whose alignment takes different paths:
// all anchors in order, all anchors out of order, and one gap that holds every
// step.
func largeBuilds(n int) []largeBuild {
	lines := func(format string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf(format, i)
		}
		return out
	}
	unique := lines("RUN step %d")
	reversed := slices.Clone(unique)
	slices.Reverse(reversed)
	interleaved := make([]string, 0, n)
	for i := range n / 2 {
		interleaved = append(interleaved, unique[n/2+i], unique[i])
	}
	repeated := slices.Repeat([]string{"RUN a", "COPY b c"}, n/2)
	swapped := slices.Repeat([]string{"COPY b c", "RUN a"}, n/2)
	return []largeBuild{
		{"equal", dockerfile(unique...), dockerfile(unique...)},
		{"reversed", dockerfile(unique...), dockerfile(reversed...)},
		{"interleaved", dockerfile(unique...), dockerfile(interleaved...)},
		{"different", dockerfile(unique...), dockerfile(lines("RUN other %d")...)},
		{"repeated and swapped", dockerfile(repeated...), dockerfile(swapped...)},
	}
}

func TestStepsAtLimit(t *testing.T) {
	for _, tt := range largeBuilds(maxSteps) {
		t.Run(tt.name, func(t *testing.T) {
			checkPairs(t, tt.base, tt.pr, Steps(tt.base, tt.pr))
		})
	}
}

func BenchmarkSteps(b *testing.B) {
	for _, n := range []int{maxSteps / 10, maxSteps} {
		for _, bm := range largeBuilds(n) {
			b.Run(fmt.Sprintf("%s/%d", bm.name, n), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					Steps(bm.base, bm.pr)
				}
			})
		}
	}
}
