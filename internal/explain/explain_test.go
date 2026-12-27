package explain

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ichnos-project/ichnos/internal/compare"
	"github.com/ichnos-project/ichnos/pkg/report"
	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// problem returns what breaks the promises of every report: no nil list, a cause
// with what goes with it, and the caps. It returns "" when it keeps them.
func problem(r *report.Report, lim limits) string {
	if r.NotCompared == nil || r.Platforms == nil || r.Cache.Imports == nil || r.Cache.NoCacheStages == nil {
		return "the report has a nil list"
	}
	for _, stage := range r.Cache.NoCacheStages {
		if len(stage) > lim.name {
			return fmt.Sprintf("the report has a stage name of %d bytes", len(stage))
		}
	}
	total, empty := 0, 0
	for _, p := range r.Platforms {
		if p.Misses == nil {
			return "a platform has a nil list"
		}
		for i, m := range p.Misses {
			total += len(m.Changes)
			if len(m.Changes) <= 1 {
				empty++
			}
			switch {
			case m.Changes == nil || m.Possible == nil:
				return fmt.Sprintf("miss %d has a nil list", i)
			case (m.Cause == report.CauseEarlierMiss) != (m.Follows >= 0) || m.Follows >= i:
				return fmt.Sprintf("miss %d has cause %q and follows %d", i, m.Cause, m.Follows)
			case m.Cause == report.CauseUnknown && len(m.Possible) == 0,
				m.Cause != report.CauseUnknown && len(m.Possible) > 0 && !slices.Equal(m.Possible, []report.Possible{report.PossibleNotExamined}),
				len(m.Possible) == 1 && m.Possible[0] == report.PossibleNotExamined && m.Cause == report.CauseUnknown:
				return fmt.Sprintf("miss %d has cause %q and possible causes %q", i, m.Cause, m.Possible)
			case m.Cause == report.CauseInputChanged && len(m.Changes) == 0:
				return fmt.Sprintf("miss %d has a changed input and no change", i)
			case len(m.Changes) > lim.changes || len(m.Step.Text) > lim.text:
				return fmt.Sprintf("miss %d has %d changes and %d bytes of text", i, len(m.Changes), len(m.Step.Text))
			}
			for _, c := range m.Changes {
				if len(c.Name) > lim.name || len(c.Step.Text) > lim.text {
					return fmt.Sprintf("miss %d has a change with %d bytes of text and a name of %d", i, len(c.Step.Text), len(c.Name))
				}
			}
		}
	}
	if total > lim.reportChanges+empty {
		return fmt.Sprintf("the report has %d changes", total)
	}
	return ""
}

const (
	missed  = 0
	hit     = 1
	lostHit = 2
	// silent is the index of no vertex: BuildKit reported nothing.
	silent = -1
)

// id returns a fingerprint of what tells one value from another in a test.
func id(v ...any) snapshot.Fingerprint { return sha256.Sum256(fmt.Appendf(nil, "%q", v)) }

// build is a build of one platform whose steps' Vertex is one of the constants
// above. Each step gets its line from its index unless it has one or has no
// text, and the fingerprints and flags that the collector would give it.
func build(imports int, steps ...snapshot.Step) *snapshot.Snapshot {
	steps = slices.Clone(steps)
	used := false
	contexts := []snapshot.Context{}
	for i := range steps {
		s := &steps[i]
		if s.Text != "" && s.Lines.Start == 0 {
			s.Lines = snapshot.Lines{Start: i + 1, End: i + 1}
		}
		used = used || s.Vertex == hit
		if s.Fingerprints.Command.IsZero() {
			s.Fingerprints.Command = id(s.Text)
		}
		s.WithheldAncestor = s.WithheldAncestor || s.Withheld
		s.FromLocalContext = s.SourceKind == snapshot.SourceLocal
		s.FromGit = s.SourceKind == snapshot.SourceGit
		s.FromHTTP = s.SourceKind == snapshot.SourceHTTP
		past := []any{s.Op, s.SourceKind, s.Fingerprints.Other, s.Fingerprints.Paths}
		if !s.FromLocalContext && !s.FromGit {
			past = append(past, s.Fingerprints.Command)
		}
		if s.FromLocalContext {
			contexts = append(contexts, snapshot.Context{Name: "context", Steps: []int{i}, IgnorePatterns: []string{s.Material.String()}})
			s.Material = snapshot.Fingerprint{}
		}
		for _, in := range s.Inputs {
			before := &steps[in]
			past = append(past, before.Fingerprints.Ancestor)
			s.WithheldAncestor = s.WithheldAncestor || before.WithheldAncestor
			s.FromLocalContext = s.FromLocalContext || before.FromLocalContext
			s.FromGit = s.FromGit || before.FromGit
			s.FromHTTP = s.FromHTTP || before.FromHTTP
		}
		if s.Fingerprints.Ancestor.IsZero() {
			s.Fingerprints.Ancestor = id(past...)
		}
	}
	return &snapshot.Snapshot{
		Provenance: snapshot.ProvenanceRead,
		Platforms:  []snapshot.Platform{{Platform: "linux/amd64", Steps: steps, Contexts: contexts}},
		Vertices: []snapshot.Vertex{
			{Kind: snapshot.VertexStep}, {Kind: snapshot.VertexStep, Cached: used}, {Kind: snapshot.VertexStep, LostHit: true, Errored: true},
		},
		Cache: snapshot.Cache{Imports: slices.Repeat([]snapshot.CacheImport{{Type: snapshot.CacheGHA}}, imports)},
	}
}

func from(image string) snapshot.Step {
	return snapshot.Step{Op: snapshot.OpSource, SourceKind: snapshot.SourceImage, Text: "FROM " + image, Vertex: silent, Environment: -1}
}

func run(text string, vertex int, inputs ...int) snapshot.Step {
	return snapshot.Step{Op: snapshot.OpExec, Text: "RUN " + text, Vertex: vertex, Inputs: inputs, Environment: -1}
}

func file(text string, vertex int, inputs ...int) snapshot.Step {
	return snapshot.Step{Op: snapshot.OpFile, Text: text, Vertex: vertex, Inputs: inputs, Environment: -1}
}

// source is a step without Dockerfile text. material is its digest or commit, or
// for a local context what tells its .dockerignore patterns apart.
func source(kind snapshot.SourceKind, name string, material ...string) snapshot.Step {
	s := snapshot.Step{Op: snapshot.OpSource, SourceKind: kind, Vertex: silent, Environment: -1}
	s.Fingerprints.Command = id(name)
	if len(material) > 0 {
		s.Material = id(material)
	}
	return s
}

// git is a repository, which only its ancestor fingerprint names.
func git(repository, commit string) snapshot.Step {
	s := source(snapshot.SourceGit, commit, commit)
	s.Fingerprints.Ancestor = id(repository)
	return s
}

func with(s snapshot.Step, change func(*snapshot.Step)) snapshot.Step {
	change(&s)
	return s
}

func command(name string) func(*snapshot.Step) {
	return func(s *snapshot.Step) { s.Fingerprints.Command = id(name) }
}

func withheld(s *snapshot.Step) { s.Withheld = true }

func explained(t *testing.T, base, pr *snapshot.Snapshot) *report.Report {
	t.Helper()
	r := Report(base, pr, compare.Builds(base, pr))
	if p := problem(r, defaultLimits()); p != "" {
		t.Error(p)
	}
	return r
}

func wantMisses(t *testing.T, r *report.Report, want ...string) {
	t.Helper()
	if got := summaries(&r.Platforms[0]); !slices.Equal(got, want) {
		t.Errorf("misses =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestCauseOfUnchangedStep covers a miss that nothing in the records explains,
// with what else the records say.
func TestCauseOfUnchangedStep(t *testing.T) {
	errored := snapshot.Vertex{Kind: snapshot.VertexCacheImport, Errored: true}
	worked := snapshot.Vertex{Kind: snapshot.VertexCacheImport}
	filter := &snapshot.NoCache{Stages: []string{"builder"}}
	everything := &snapshot.NoCache{Stages: []string{}}
	local := source(snapshot.SourceLocal, "context")
	type records struct {
		imports  int
		otherHit bool
		vertices []snapshot.Vertex
		noCache  *snapshot.NoCache
	}
	noImport := records{}
	failed := records{imports: 1, vertices: []snapshot.Vertex{errored}}
	failedWithHit := records{imports: 1, otherHit: true, vertices: []snapshot.Vertex{errored}}
	notUsed := records{imports: 1, vertices: []snapshot.Vertex{worked}}
	used := records{imports: 1, otherHit: true}
	filtered := records{imports: 1, otherHit: true, noCache: filter}
	ignored := records{imports: 1, otherHit: true, noCache: everything}

	// Each case is a step that reads an image and one other step, or none.
	runs := []snapshot.Step{run("a", missed, 0)}
	copies := []snapshot.Step{local, file("COPY . .", missed, 0, 1)}
	workdir := []snapshot.Step{file("WORKDIR /a", missed, 0)}
	trigger := []snapshot.Step{file("FROM alpine", missed, 0)}
	adds := func(source snapshot.Step) []snapshot.Step {
		return []snapshot.Step{source, file("ADD x .", missed, 0, 1)}
	}
	http := func(material ...string) []snapshot.Step { return adds(source(snapshot.SourceHTTP, "url", material...)) }

	for _, tt := range []struct {
		name     string
		records  records
		steps    []snapshot.Step
		baseRead []snapshot.Step // the base build's steps, when they differ
		want     string
	}{
		{name: "no import", records: noImport, steps: runs, want: "no-cache-import"},
		{name: "no import, local content", records: noImport, steps: copies, want: "unknown source-content incomplete-cache"},
		{name: "no import, unknown remote file", records: noImport, steps: http(), want: "unknown remote-source incomplete-cache"},
		{name: "no import, withheld", records: noImport, steps: []snapshot.Step{with(run("a", missed, 0), withheld)}, want: "unknown withheld-input incomplete-cache"},
		{name: "no import, but another step hit", records: records{otherHit: true}, steps: runs, want: "incomplete-cache"},
		{name: "import with a hit", records: used, steps: runs, want: "incomplete-cache"},
		{name: "import with no hit", records: notUsed, steps: runs, want: "cache-not-used"},
		{name: "import with no result", records: records{imports: 1}, steps: runs, want: "cache-not-used"},
		{name: "import with no hit, local content", records: notUsed, steps: copies, want: "unknown source-content incomplete-cache"},
		{name: "failed import", records: failed, steps: runs, want: "cache-import-failed"},
		{name: "failed import, local content", records: failed, steps: copies, want: "unknown source-content incomplete-cache"},
		{name: "failed import while a step hit", records: failedWithHit, steps: runs, want: "cache-import-failed"},
		{name: "one import of two failed", records: records{imports: 2, vertices: []snapshot.Vertex{errored, worked}}, steps: runs, want: "cache-not-used"},
		{name: "one import of two reported, and failed", records: records{imports: 2, vertices: []snapshot.Vertex{errored}}, steps: runs, want: "cache-not-used"},
		{name: "one import of two failed while a step hit", records: records{imports: 2, otherHit: true, vertices: []snapshot.Vertex{errored, worked}}, steps: runs, want: "incomplete-cache"},

		{name: "the same remote file", records: used, steps: http("1"), want: "incomplete-cache"},
		{name: "remote file unknown in the base", records: used, steps: http("1"), baseRead: http(), want: "unknown remote-source incomplete-cache"},
		{name: "remote file unknown in the pull request", records: used, steps: http(), baseRead: http("1"), want: "unknown remote-source incomplete-cache"},
		{name: "another remote file", records: used, steps: http("2"), baseRead: http("1"), want: "input-changed remote-source@3"},
		{name: "another remote file, not through the cache", records: noImport, steps: http("2"), baseRead: http("1"), want: "input-changed remote-source@3"},
		{name: "the same commit", records: used, steps: adds(git("r", "1")), want: "incomplete-cache"},
		{name: "another commit", records: used, steps: adds(git("r", "2")), baseRead: adds(git("r", "1")), want: "unknown remote-source incomplete-cache"},
		{name: "withheld URL", records: used, steps: adds(with(source(snapshot.SourceHTTP, "url", "1"), withheld)), want: "unknown withheld-input incomplete-cache"},
		{
			name: "ignore patterns", records: used, steps: copies, baseRead: []snapshot.Step{source(snapshot.SourceLocal, "context", "other"), copies[1]},
			want: "unknown ignore-patterns source-content incomplete-cache",
		},

		{name: "no cache", records: ignored, steps: runs, want: "no-cache"},
		{name: "no cache, local content", records: ignored, steps: copies, want: "no-cache"},
		{
			name: "no cache, and a change", records: ignored, steps: []snapshot.Step{run("a", missed, 0)}, baseRead: []snapshot.Step{run("b", missed, 0)},
			want: "no-cache instruction@2",
		},
		{
			name: "no cache, and a WORKDIR with a change", records: ignored, steps: workdir, baseRead: []snapshot.Step{file("WORKDIR /b", missed, 0)},
			want: "input-changed instruction@2",
		},
		{name: "filter, redacted keyword", records: filtered, steps: []snapshot.Step{with(file("*** a", missed, 0), withheld)}, want: "unknown no-cache-filter withheld-input incomplete-cache"},
		{name: "filter, partly redacted keyword", records: filtered, steps: []snapshot.Step{with(file("C*** a .", missed, 0), withheld)}, want: "unknown no-cache-filter withheld-input incomplete-cache"},
		{name: "filter, redaction after a WORKDIR", records: filtered, steps: []snapshot.Step{with(file("WORKDIR ***", missed, 0), withheld)}, want: "unknown withheld-input incomplete-cache"},
		{name: "no cache, WORKDIR", records: ignored, steps: workdir, want: "incomplete-cache"},
		{name: "no cache and no import, WORKDIR", records: records{noCache: everything}, steps: workdir, want: "no-cache-import"},
		{name: "no cache, file step of an ONBUILD instruction", records: ignored, steps: trigger, want: "unknown no-cache incomplete-cache"},
		{name: "filter", records: filtered, steps: runs, want: "unknown no-cache-filter incomplete-cache"},
		{name: "filter with no import", records: records{noCache: filter}, steps: runs, want: "unknown no-cache-filter incomplete-cache"},
		{name: "filter, local content", records: filtered, steps: copies, want: "unknown no-cache-filter source-content incomplete-cache"},
		{name: "filter, WORKDIR", records: filtered, steps: workdir, want: "incomplete-cache"},
		{
			name: "filter, and a change", records: filtered, steps: runs, baseRead: []snapshot.Step{run("b", missed, 0)},
			want: "unknown instruction@2 no-cache-filter incomplete-cache",
		},
		{
			name: "filter, and a WORKDIR with a change", records: filtered, steps: workdir, baseRead: []snapshot.Step{file("WORKDIR /b", missed, 0)},
			want: "input-changed instruction@2",
		},
		{
			name: "no cache, and an ONBUILD instruction with a change", records: ignored, steps: []snapshot.Step{with(trigger[0], command("other"))}, baseRead: trigger,
			want: "unknown other-field@2 no-cache source-content incomplete-cache",
		},
		{name: "filter, file step of an ONBUILD instruction", records: filtered, steps: trigger, want: "unknown no-cache-filter incomplete-cache"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.baseRead == nil {
				tt.baseRead = tt.steps
			}
			steps := func(own []snapshot.Step) []snapshot.Step {
				other := run("other", silent, 0)
				if tt.records.otherHit {
					other.Vertex = hit
				}
				return append(append([]snapshot.Step{from("alpine")}, own...), other)
			}
			pr := build(tt.records.imports, steps(tt.steps)...)
			pr.Vertices = append(pr.Vertices, tt.records.vertices...)
			pr.Cache.NoCache = tt.records.noCache
			r := explained(t, build(0, steps(tt.baseRead)...), pr)
			wantMisses(t, r, fmt.Sprintf("%d %s", len(tt.steps)+1, tt.want))
		})
	}
}

// TestProof checks that a change is the cause only when it is certain to change
// the cache key: not when only the source of a file that a step reads differs.
func TestProof(t *testing.T) {
	image := func(name string) snapshot.Step { return source(snapshot.SourceImage, name) }
	local := source(snapshot.SourceLocal, "context")
	document := func(text string) snapshot.Step { return with(file("", silent), command(text)) }
	mount := func(vertex int) snapshot.Step { return run("--mount=from=x make", vertex, 0, 1) }
	add := func(text string) snapshot.Step { return with(file(text, missed, 0, 1), command("add")) }
	for _, tt := range []struct {
		name     string
		base, pr []snapshot.Step
		want     []string
	}{
		{
			"a repository for a build context",
			[]snapshot.Step{from("a"), local, file("COPY . .", missed, 0, 1)},
			[]snapshot.Step{from("a"), git("r", "1"), file("COPY . .", missed, 0, 1)},
			[]string{"3 unknown remote-source@3 remote-source incomplete-cache"},
		},
		{
			"a build context for a repository",
			[]snapshot.Step{from("a"), git("r", "1"), file("COPY . .", missed, 0, 1)},
			[]snapshot.Step{from("a"), local, file("COPY . .", missed, 0, 1)},
			[]string{"3 unknown remote-source@3 source-content incomplete-cache"},
		},
		{
			"a URL with the same file name",
			[]snapshot.Step{from("a"), source(snapshot.SourceHTTP, "u/1/x"), add("ADD u/1/x .")},
			[]snapshot.Step{from("a"), source(snapshot.SourceHTTP, "u/2/x"), add("ADD u/2/x .")},
			[]string{"3 unknown instruction@3 remote-source@3 remote-source incomplete-cache"},
		},
		{
			"a URL with another file",
			[]snapshot.Step{from("a"), source(snapshot.SourceHTTP, "u/1/x", "1"), add("ADD u/1/x .")},
			[]snapshot.Step{from("a"), source(snapshot.SourceHTTP, "u/2/x", "2"), add("ADD u/2/x .")},
			[]string{"3 input-changed instruction@3 remote-source@3"},
		},
		{
			"a URL with a file unknown in the base",
			[]snapshot.Step{from("a"), source(snapshot.SourceHTTP, "u/1/x"), add("ADD u/1/x .")},
			[]snapshot.Step{from("a"), source(snapshot.SourceHTTP, "u/2/x", "2"), add("ADD u/2/x .")},
			[]string{"3 unknown instruction@3 remote-source@3 remote-source incomplete-cache"},
		},
		{
			"a URL with a file unknown in the pull request",
			[]snapshot.Step{from("a"), source(snapshot.SourceHTTP, "u/1/x", "1"), add("ADD u/1/x .")},
			[]snapshot.Step{from("a"), source(snapshot.SourceHTTP, "u/2/x"), add("ADD u/2/x .")},
			[]string{"3 unknown instruction@3 remote-source@3 remote-source incomplete-cache"},
		},
		{
			"a repository for the build context of a step before",
			[]snapshot.Step{from("a"), local, file("COPY . .", missed, 0, 1), run("make", missed, 2)},
			[]snapshot.Step{from("a"), git("r", "1"), file("COPY . .", silent, 0, 1), run("make", missed, 2)},
			[]string{"4 unknown remote-source@3 remote-source incomplete-cache"},
		},
		{
			"an image that a step before copies from",
			[]snapshot.Step{from("a"), image("x1"), file("COPY --from=x a .", missed, 0, 1), run("make", missed, 2)},
			[]snapshot.Step{from("a"), image("x2"), file("COPY --from=x a .", silent, 0, 1), run("make", missed, 2)},
			[]string{"4 unknown base-image@3 source-content incomplete-cache"},
		},
		{
			"an image that a withheld RUN mounts",
			[]snapshot.Step{from("a"), image("x1"), with(mount(missed), withheld)},
			[]snapshot.Step{from("a"), image("x2"), with(with(mount(missed), withheld), command("other"))},
			[]string{"3 unknown base-image@3 source-content withheld-input incomplete-cache"},
		},
		{
			"a URL and the target",
			[]snapshot.Step{from("a"), source(snapshot.SourceHTTP, "u/1/x"), file("ADD u/1/x .", missed, 0, 1)},
			[]snapshot.Step{from("a"), source(snapshot.SourceHTTP, "u/2/x"), file("ADD u/2/x /b", missed, 0, 1)},
			[]string{"3 input-changed instruction@3 remote-source@3"},
		},
		{
			"another ref of a repository",
			[]snapshot.Step{from("a"), git("r", "1"), add("ADD r#1 .")},
			[]snapshot.Step{from("a"), git("r", "2"), add("ADD r#2 .")},
			[]string{"3 unknown instruction@3 remote-source incomplete-cache"},
		},
		{
			"an image that a COPY reads",
			[]snapshot.Step{from("a"), image("x1"), file("COPY --from=x a .", missed, 0, 1)},
			[]snapshot.Step{from("a"), image("x2"), file("COPY --from=x a .", missed, 0, 1)},
			[]string{"3 unknown base-image@3 source-content incomplete-cache"},
		},
		{
			"an image that a COPY into an empty image reads",
			[]snapshot.Step{image("x1"), file("COPY --from=x a .", missed, 0)},
			[]snapshot.Step{image("x2"), file("COPY --from=x a .", missed, 0)},
			[]string{"2 unknown base-image@2 source-content incomplete-cache"},
		},
		{
			"an image that a RUN mounts",
			[]snapshot.Step{from("a"), image("x1"), mount(missed)},
			[]snapshot.Step{from("a"), image("x2"), mount(missed)},
			[]string{"3 unknown base-image@3 source-content incomplete-cache"},
		},
		{
			"a stage that a COPY reads",
			[]snapshot.Step{from("a"), from("x1"), run("make", missed, 1), file("COPY --from=x a .", missed, 0, 2)},
			[]snapshot.Step{from("a"), from("x2"), run("make", silent, 1), file("COPY --from=x a .", missed, 0, 2)},
			[]string{"4 unknown base-image@2 source-content incomplete-cache"},
		},
		{
			"a stage that a COPY reads, and the image that it copies to",
			[]snapshot.Step{from("a1"), from("x1"), file("COPY --from=x a .", missed, 0, 1)},
			[]snapshot.Step{from("a2"), from("x2"), file("COPY --from=x a .", missed, 0, 1)},
			[]string{"3 input-changed base-image@1 base-image@2"},
		},
		{
			"proven changes first",
			[]snapshot.Step{from("x1"), from("a1"), file("COPY --from=x a .", missed, 1, 0)},
			[]snapshot.Step{from("x2"), from("a2"), file("COPY --from=x a .", missed, 1, 0)},
			[]string{"3 input-changed base-image@2 base-image@1"},
		},
		{
			"a here-document",
			[]snapshot.Step{from("a"), document("1"), with(file("COPY <<EOF /a", missed, 0, 1), command("copy"))},
			[]snapshot.Step{from("a"), document("2"), with(file("COPY <<EOF /a", missed, 0, 1), command("copy"))},
			[]string{"3 input-changed other-field@3"},
		},
		{
			"a merge of a layer that changed",
			[]snapshot.Step{from("a"), run("1", missed, 0), {Op: snapshot.OpMerge, Text: "COPY --link a .", Inputs: []int{0, 1}, Environment: -1}},
			[]snapshot.Step{from("a"), run("2", silent, 0), {Op: snapshot.OpMerge, Text: "COPY --link a .", Inputs: []int{0, 1}, Environment: -1}},
			[]string{"3 input-changed instruction@2"},
		},
		{
			"text that redaction may have changed",
			[]snapshot.Step{from("a"), run("curl abc", missed, 0)},
			[]snapshot.Step{from("a"), with(run("curl ***", missed, 0), withheld)},
			[]string{"2 unknown withheld-input incomplete-cache"},
		},
		{
			"a withheld line with new text",
			[]snapshot.Step{from("a"), with(run("make 1", missed, 0), withheld)},
			[]snapshot.Step{from("a"), with(run("make 2", missed, 0), withheld)},
			[]string{"2 unknown instruction@2 withheld-input incomplete-cache"},
		},
		{
			"a RUN that mounts a download with a withheld URL",
			[]snapshot.Step{from("a"), with(source(snapshot.SourceHTTP, "u1", "1"), withheld), run("--mount=from=u make", missed, 0, 1)},
			[]snapshot.Step{from("a1"), source(snapshot.SourceHTTP, "u2", "2"), run("--mount=from=u make", missed, 0, 1)},
			[]string{"3 input-changed base-image@1"},
		},
		{
			"a RUN that mounts another image and a download with a withheld URL",
			[]snapshot.Step{from("a"), image("x1"), with(source(snapshot.SourceHTTP, "u1", "1"), withheld), run("--mount=from=x make", missed, 0, 1, 2)},
			[]snapshot.Step{from("a"), image("x2"), source(snapshot.SourceHTTP, "u2", "2"), run("--mount=from=x make", missed, 0, 1, 2)},
			[]string{"4 unknown base-image@4 source-content remote-source withheld-input incomplete-cache"},
		},
		{
			"a RUN that mounts another image and a download with a withheld URL, and then an own change",
			[]snapshot.Step{from("a"), image("x1"), with(source(snapshot.SourceHTTP, "u1", "1"), withheld), run("--mount=from=x make", silent, 0, 1, 2), run("y", missed, 3)},
			[]snapshot.Step{from("a"), image("x2"), source(snapshot.SourceHTTP, "u2", "2"), run("--mount=from=x make", silent, 0, 1, 2), run("z", missed, 3)},
			[]string{"5 input-changed instruction@5 base-image@4"},
		},
		{
			"a repository with other attributes",
			[]snapshot.Step{from("a"), with(git("r", "1"), command("plain")), add("ADD r .")},
			[]snapshot.Step{from("a"), with(git("r", "1"), command("keep")), add("ADD --keep-git-dir=true r .")},
			[]string{"3 unknown instruction@3 remote-source incomplete-cache"},
		},
		{
			"a repository with other attributes under the same text",
			[]snapshot.Step{from("a"), with(git("r", "1"), command("plain")), add("ADD $R .")},
			[]snapshot.Step{from("a"), with(git("r", "1"), command("keep")), add("ADD $R .")},
			[]string{"3 unknown remote-source incomplete-cache"},
		},
		{
			"a removed line that can be a redacted one",
			[]snapshot.Step{from("a"), run("curl abc", missed, 0), run("b", missed, 1)},
			[]snapshot.Step{from("a"), run("b", missed, 0), with(run("curl ***", silent, 0), withheld)},
			[]string{"2 unknown withheld-input incomplete-cache"},
		},
		{
			"an added line that can be a redacted one",
			[]snapshot.Step{from("a"), run("b", missed, 0), with(run("curl ***", silent, 0), withheld)},
			[]snapshot.Step{from("a"), run("curl abc", silent, 0), run("b", missed, 1)},
			[]string{"3 unknown withheld-input incomplete-cache"},
		},
		{
			"a step before with no text",
			[]snapshot.Step{from("a"), {Op: snapshot.OpUnknown, Vertex: silent, Inputs: []int{0}, Environment: -1}, {Op: snapshot.OpUnknown, Vertex: silent, Inputs: []int{1}, Environment: -1}, run("b", missed, 2)},
			[]snapshot.Step{from("a"), with(snapshot.Step{Op: snapshot.OpUnknown, Vertex: silent, Inputs: []int{0}, Environment: -1}, command("other")), {Op: snapshot.OpUnknown, Vertex: silent, Inputs: []int{1}, Environment: -1}, run("b", missed, 2)},
			[]string{"4 unknown not-examined incomplete-cache"},
		},
		{
			"a withheld COPY",
			[]snapshot.Step{from("a"), local, with(file("COPY a .", missed, 0, 1), withheld)},
			[]snapshot.Step{from("a"), local, with(file("COPY b .", missed, 0, 1), withheld)},
			[]string{"3 unknown instruction@3 source-content withheld-input incomplete-cache"},
		},
		{
			"a download with a withheld URL",
			[]snapshot.Step{from("a"), with(source(snapshot.SourceHTTP, "u1", "1"), withheld), file("ADD $U .", missed, 0, 1)},
			[]snapshot.Step{from("a"), source(snapshot.SourceHTTP, "u2", "2"), file("ADD $U .", missed, 0, 1)},
			[]string{"3 unknown remote-source withheld-input incomplete-cache"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pr := build(1, append(tt.pr, run("other", hit, 0))...)
			wantMisses(t, explained(t, build(0, append(tt.base, run("other", hit, 0))...), pr), tt.want...)
		})
	}
}

// TestKnownKeys covers steps that changed, but that can have the cache key of
// another step of the base build.
func TestKnownKeys(t *testing.T) {
	image := func(name string) snapshot.Step { return source(snapshot.SourceImage, name) }
	url := func(name, digest string) snapshot.Step { return source(snapshot.SourceHTTP, name, digest) }
	add := func(text string, vertex int, inputs ...int) snapshot.Step {
		return with(file(text, vertex, inputs...), command("add"))
	}
	copies := func(text string, vertex int, inputs ...int) snapshot.Step {
		return with(file(text, vertex, inputs...), command("copy"))
	}
	path := func(s snapshot.Step, name string) snapshot.Step {
		s.Fingerprints.Paths = id(name)
		return s
	}
	mounts := func(s *snapshot.Step) { s.ContentKeyed = true }
	local := source(snapshot.SourceLocal, "context")
	for _, tt := range []struct {
		name     string
		base, pr []snapshot.Step
		want     []string
	}{
		{
			"a ref that another stage has",
			[]snapshot.Step{from("a"), git("r", "1"), add("ADD r#v1 /src", hit, 0, 1), run("make", missed, 2), git("r", "2"), add("ADD r#v2 /src", hit, 0, 4), run("test", hit, 5)},
			[]snapshot.Step{from("a"), git("r", "2"), add("ADD r#v2 /src", hit, 0, 1), run("make", missed, 2), run("test", hit, 2)},
			[]string{"4 unknown remote-source incomplete-cache"},
		},
		{
			"refs that two stages swap",
			[]snapshot.Step{from("a"), git("r", "1"), add("ADD r#v1 /src", hit, 0, 1), run("make", missed, 2), git("r", "2"), add("ADD r#v2 /src", hit, 0, 4), run("test", missed, 5)},
			[]snapshot.Step{from("a"), git("r", "2"), add("ADD r#v2 /src", hit, 0, 1), run("make", missed, 2), git("r", "1"), add("ADD r#v1 /src", hit, 0, 4), run("test", missed, 5)},
			[]string{"4 unknown remote-source incomplete-cache", "7 unknown remote-source incomplete-cache"},
		},
		{
			"the first of two refs removed",
			[]snapshot.Step{from("a"), git("r", "1"), add("ADD r#1 .", hit, 0, 1), git("r", "2"), add("ADD r#2 .", hit, 2, 3)},
			[]snapshot.Step{from("a"), git("r", "2"), add("ADD r#2 .", missed, 0, 1)},
			[]string{"3 unknown remote-source incomplete-cache"},
		},
		{
			"an added COPY from another image",
			[]snapshot.Step{from("a"), image("x1"), copies("COPY --from=x:1 f /f", hit, 0, 1), run("make", hit, 2)},
			[]snapshot.Step{from("a"), image("x1"), copies("COPY --from=x:1 f /f", hit, 0, 1), run("make", hit, 2), image("x2"), copies("COPY --from=x:2 f /f", missed, 0, 4)},
			[]string{"6 unknown added@6 source-content incomplete-cache"},
		},
		{
			"an added COPY of another path",
			[]snapshot.Step{from("a"), local, path(copies("COPY a/f .", hit, 0, 1), "a")},
			[]snapshot.Step{from("a"), local, path(copies("COPY a/f .", hit, 0, 1), "a"), path(copies("COPY b/f .", missed, 0, 1), "b")},
			[]string{"4 unknown added@4 source-content incomplete-cache"},
		},
		{
			"an added COPY to another place",
			[]snapshot.Step{from("a"), local, copies("COPY f .", hit, 0, 1)},
			[]snapshot.Step{from("a"), local, copies("COPY f .", hit, 0, 1), with(file("COPY f /b", missed, 0, 1), command("other"))},
			[]string{"4 input-changed added@4"},
		},
		{
			"a download that another stage has",
			[]snapshot.Step{from("a"), url("u1", "1"), add("ADD u1/f .", hit, 0, 1), url("u2", "2"), add("ADD u2/f .", hit, 0, 3)},
			[]snapshot.Step{from("a"), url("u1", "2"), add("ADD u1/f .", missed, 0, 1), url("u2", "2"), add("ADD u2/f .", hit, 0, 3)},
			[]string{"3 unknown remote-source@3 remote-source incomplete-cache"},
		},
		{
			"an added download that may be one of the base build's",
			[]snapshot.Step{from("a"), url("u1", "1"), add("ADD u1/f .", hit, 0, 1), source(snapshot.SourceHTTP, "u2"), add("ADD u2/f .", hit, 0, 3)},
			[]snapshot.Step{from("a"), url("u3", "3"), add("ADD u3/f .", missed, 0, 1)},
			[]string{"3 unknown instruction@3 remote-source@3 remote-source incomplete-cache"},
		},
		{
			"a RUN that moved behind a COPY from another image",
			[]snapshot.Step{
				from("a"), image("x1"), copies("COPY --from=x:1 f /f", hit, 0, 1), run("make", hit, 2),
				image("x2"), copies("COPY --from=x:2 f /f", hit, 0, 4), run("lint", hit, 5), run("z", hit, 6),
			},
			[]snapshot.Step{
				from("a"), image("x1"), copies("COPY --from=x:1 f /f", hit, 0, 1),
				image("x2"), copies("COPY --from=x:2 f /f", hit, 0, 3), run("lint", hit, 4), run("z", hit, 5), run("make", missed, 4),
			},
			[]string{"8 unknown moved@8 source-content incomplete-cache"},
		},
		{
			"a RUN on an empty image that mounts another one",
			[]snapshot.Step{from("x:1 AS tools"), with(run("--mount=from=tools /t", missed, 0), mounts)},
			[]snapshot.Step{from("x:2 AS tools"), with(run("--mount=from=tools /t", missed, 0), mounts)},
			[]string{"2 unknown base-image@1 source-content incomplete-cache"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			wantMisses(t, explained(t, build(0, tt.base...), build(1, append(tt.pr, run("other", hit, 0))...)), tt.want...)
		})
	}
}

// TestKnownBehindRedaction covers a RUN on another base image whose key redaction
// can hide in the base build, or not.
func TestKnownBehindRedaction(t *testing.T) {
	redacted := func(s snapshot.Step) snapshot.Step { return with(with(s, withheld), command("***")) }
	many := []snapshot.Step{from("b")}
	for i := range maxRedacted + 1 {
		many = append(many, redacted(run(fmt.Sprint("no *** ", i), missed, 0)))
	}
	// The base build has FROM b too, so what differs is that FROM a is gone.
	unknown := []string{"2 unknown removed@1 withheld-input incomplete-cache"}
	proven := []string{"2 input-changed removed@1"}
	for _, tt := range []struct {
		name  string
		other []snapshot.Step // stages of the base build after its FROM a and RUN make
		pr    snapshot.Step
		want  []string
	}{
		{"a line that fits", []snapshot.Step{from("b"), redacted(run("m***", missed, 2))}, run("make", missed, 0), unknown},
		{"a line that does not fit", []snapshot.Step{from("b"), redacted(run("x***", missed, 2))}, run("make", missed, 0), proven},
		{"a line that fits on another image", []snapshot.Step{from("c"), redacted(run("m***", missed, 2))}, run("make", missed, 0), []string{"2 input-changed base-image@1"}},
		{"a line on an unknown image", []snapshot.Step{with(from("c"), withheld), run("make", missed, 2)}, run("make", missed, 0), []string{"2 unknown base-image@1 removed@3 withheld-input incomplete-cache"}},
		{"a redacted line on an unknown image", []snapshot.Step{with(from("c"), withheld), redacted(run("m***", missed, 2))}, run("make", missed, 0), []string{"2 unknown base-image@1 withheld-input incomplete-cache"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			base := append([]snapshot.Step{from("a"), run("make", missed, 0)}, tt.other...)
			r := explained(t, build(0, base...), build(1, with(from("b"), command("FROM b")), tt.pr))
			wantMisses(t, r, tt.want...)
		})
	}
	t.Run("a redaction that covers the end of a continued line", func(t *testing.T) {
		steps := func(run snapshot.Step) []snapshot.Step { return []snapshot.Step{from("a"), run} }
		r := explained(t, build(0, steps(redacted(run("r\\***", missed, 0)))...), build(1, steps(run("r1", missed, 0))...))
		wantMisses(t, r, "2 unknown withheld-input incomplete-cache")
	})
	t.Run("more lines than are compared", func(t *testing.T) {
		k := knownSteps(&build(0, many...).Platforms[0], &build(1, from("b"), run("make", missed, 0)).Platforms[0])
		if !k.maybe[1] || !k.withheld[1] {
			t.Errorf("knownSteps() = %+v, want the RUN to be one that the base build may have", k)
		}
		k = knownSteps(&build(0, many[:maxRedacted+1]...).Platforms[0], &build(1, from("b"), run("make", missed, 0)).Platforms[0])
		if k.maybe[1] {
			t.Error("a RUN that fits none of the redacted lines may be one of them")
		}
	})
}

// TestKnownSteps covers steps that the records do not describe in full, each the
// last one of its build. The base build may have run all but the last.
func TestKnownSteps(t *testing.T) {
	merge := snapshot.Step{Op: snapshot.OpMerge, Text: "COPY --link a .", Inputs: []int{0}, Environment: -1}
	redacted := func(s *snapshot.Step) { s.Withheld, s.Fingerprints.Command = true, id("***") }
	unknown := with(from("a"), withheld)
	for _, tt := range []struct {
		name     string
		base, pr []snapshot.Step
		want     bool
	}{
		{"build contexts with other paths", []snapshot.Step{source(snapshot.SourceLocal, "a"), merge}, []snapshot.Step{source(snapshot.SourceLocal, "b"), merge}, true},
		{
			"an instruction of the base image",
			[]snapshot.Step{from("a"), with(file("WORKDIR /a", missed, 0), command("mkdir"))},
			[]snapshot.Step{from("a"), with(file("FROM a", missed, 0), command("mkdir"))},
			true,
		},
		{
			"a line after an instruction of the base image, for a line after a WORKDIR",
			[]snapshot.Step{from("a"), with(file("WORKDIR /a", missed, 0), command("mkdir")), run("make", missed, 1)},
			[]snapshot.Step{from("a"), with(file("FROM a", missed, 0), command("mkdir")), run("make", missed, 1)},
			true,
		},
		{
			"a line after a WORKDIR, for a line after an instruction of the base image",
			[]snapshot.Step{from("a"), with(file("FROM a", missed, 0), command("mkdir")), run("make", missed, 1)},
			[]snapshot.Step{from("a"), with(file("WORKDIR /a", missed, 0), command("mkdir")), run("make", missed, 1)},
			true,
		},
		{
			"a withheld line after a WORKDIR, for one after an instruction of the base image",
			[]snapshot.Step{from("a"), with(file("FROM a", missed, 0), command("mkdir")), with(run("make", missed, 1), redacted)},
			[]snapshot.Step{from("a"), with(file("WORKDIR /a", missed, 0), command("mkdir")), run("make", missed, 1)},
			true,
		},
		{"another number of steps before it", []snapshot.Step{unknown, run("x", missed, 0), run("make", missed, 1)}, []snapshot.Step{unknown, run("make", missed, 0)}, false},
		{"the exec form", []snapshot.Step{from("a"), run(`["make"]`, missed, 0)}, []snapshot.Step{from("a"), with(run("make", missed, 0), redacted)}, true},
		{"a command that only the base build withholds", []snapshot.Step{from("a"), with(run("make", missed, 0), redacted)}, []snapshot.Step{from("a"), run("make", missed, 0)}, true},
		{"a command that only the pull request withholds", []snapshot.Step{from("a"), run("make", missed, 0)}, []snapshot.Step{from("a"), with(run("make", missed, 0), redacted)}, true},
		{
			"a download with a withheld URL",
			[]snapshot.Step{from("a"), with(source(snapshot.SourceHTTP, "u", "1"), withheld), file("ADD $U .", missed, 0, 1)},
			[]snapshot.Step{from("a"), source(snapshot.SourceHTTP, "u", "2"), file("ADD $U .", missed, 0, 1)},
			true,
		},
		{"a redacted line", []snapshot.Step{from("a"), run("make", missed, 0)}, []snapshot.Step{from("a"), with(run("m***", missed, 0), redacted)}, true},
		{"a redacted line on an unknown image", []snapshot.Step{from("b"), run("make", missed, 0)}, []snapshot.Step{unknown, with(run("m***", missed, 0), redacted)}, true},
		{"a text that says nothing, with nothing withheld", []snapshot.Step{from("a"), run(`["make"]`, missed, 0)}, []snapshot.Step{from("a"), run("make", missed, 0)}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			k := knownSteps(&build(0, tt.base...).Platforms[0], &build(1, tt.pr...).Platforms[0])
			if got := k.maybe[len(tt.pr)-1]; got != tt.want {
				t.Errorf("the base build may have the step = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestKnownIsWithheld checks that a withheld step before either of two steps is
// given as the reason why they can be the same.
func TestKnownIsWithheld(t *testing.T) {
	hidden := []snapshot.Step{with(from("a"), withheld), run("make", missed, 0)}
	shown := []snapshot.Step{from("b"), run("make", missed, 0)}
	for _, builds := range [][2][]snapshot.Step{{hidden, shown}, {shown, hidden}} {
		k := knownSteps(&build(0, builds[0]...).Platforms[0], &build(1, builds[1]...).Platforms[0])
		if !k.maybe[1] || !k.withheld[1] {
			t.Errorf("knownSteps() = %+v, want the RUN to be one that something withheld hides", k)
		}
	}
}

// TestStepWithoutText checks that a file step without text counts as one that
// can copy its only input.
func TestStepWithoutText(t *testing.T) {
	s := file("", missed, 0)
	if keyed, content := splitInputs(&s); len(keyed) != 0 || len(content) != 1 {
		t.Errorf("splitInputs() = %v, %v, want one input by content", keyed, content)
	}
}

// TestImageOfAnotherStage covers a stage that changes to a base image that another
// stage of the base build has.
func TestImageOfAnotherStage(t *testing.T) {
	stage := func(image, name string) snapshot.Step { return with(from(image+name), command(image)) }
	base := []snapshot.Step{stage("node:20", " AS build"), run("npm ci", hit, 0), stage("node:22", ""), run("apt x", hit, 2), run("z", hit, 3)}
	pr := []snapshot.Step{stage("node:22", " AS build"), run("npm ci", missed, 0), run("apt x", hit, 0), run("z", hit, 2)}
	wantMisses(t, explained(t, build(1, base...), build(1, pr...)), "2 input-changed base-image@1")
}

// TestStageWithToken covers a stage where each RUN has a withheld variable. A line
// before the miss was removed, added or changed, which the number of steps
// before it or its command shows.
func TestStageWithToken(t *testing.T) {
	token := func(text string, vertex int, inputs ...int) snapshot.Step {
		return with(run(text, vertex, inputs...), func(s *snapshot.Step) { s.Withheld, s.Environment = true, 0 })
	}
	stage := func(first string, others ...snapshot.Step) []snapshot.Step {
		return append([]snapshot.Step{from("a"), token(first, hit, 0)}, others...)
	}
	const document = "<<EOF\nnpm ci\nEOF"
	for _, tt := range []struct {
		name     string
		base, pr []snapshot.Step
		want     []string
	}{
		{
			"a removed line",
			stage("npm ci", token("build", hit, 1), token("test", hit, 2)), stage("npm ci", token("test", missed, 1)),
			[]string{"3 input-changed removed@3"},
		},
		{
			"a removed line before a WORKDIR",
			stage("npm ci", token("build", hit, 1), file("WORKDIR /x", hit, 2)), stage("npm ci", file("WORKDIR /x", missed, 1)),
			[]string{"3 input-changed removed@3"},
		},
		{
			"a new line after a here-document",
			stage(document, token("build", hit, 1)), stage(document, token("lint", missed, 1), token("build", missed, 2)),
			[]string{"3 input-changed added@3", "4 earlier-miss of 3"},
		},
		{
			"a new line after the exec form",
			stage(`["npm","ci"]`, token("build", hit, 1)), stage(`["npm","ci"]`, token("lint", missed, 1), token("build", missed, 2)),
			[]string{"3 input-changed added@3", "4 earlier-miss of 3"},
		},
		{
			// The base image's instruction may copy its input, so nothing says how
			// many steps come before those that follow it.
			"a removed line after an instruction of the base image",
			stage("npm ci", file("FROM a", hit, 1), token("build", hit, 2), token("test", hit, 3)),
			stage("npm ci", file("FROM a", hit, 1), token("test", missed, 2)),
			[]string{"4 unknown removed@4 source-content withheld-input incomplete-cache"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			base, pr := build(1, tt.base...), build(1, tt.pr...)
			for _, s := range []*snapshot.Snapshot{base, pr} {
				s.Platforms[0].Environments = [][]snapshot.EnvVar{{{Name: "NPM_TOKEN", Withheld: true}, {Name: "PATH", Value: id("path")}}}
			}
			wantMisses(t, explained(t, base, pr), tt.want...)
		})
	}
}

func TestRunCommand(t *testing.T) {
	for _, tt := range []struct{ text, want string }{
		{"RUN make", "make"},
		{"run  make\tall", "make all"},
		{"RUN --mount=type=cache,target=/c --network=none make --all", "make --all"},
		{"RUN --mount=target=/c \\\n  make", "make"},
		{"RUN curl ***", "curl ***"},
		{"RUN --mount=*** make", ""},
		{"RUN --mount=type=secret,id=\"a b\" make", ""},
		{"RUN a \\\n# comment\n b", ""},
		{"RUN cat <<EOF", ""},
		{`RUN ["make"]`, ""},
		{"RUN --network=none", ""},
		{"RUN*** make", ""},
		{"RUN r\\***", ""},
		{"RUN r\\ ***", ""},
		{"RUN r`***", ""},
		{"RUN r***\\", "r***\\"},
		{"FROM a", ""},
	} {
		if got := runCommand(&snapshot.Step{Op: snapshot.OpExec, Text: tt.text}); got != tt.want {
			t.Errorf("runCommand(%q) = %q, want %q", tt.text, got, tt.want)
		}
	}
	if got := runCommand(&snapshot.Step{Op: snapshot.OpFile, Text: "RUN make"}); got != "" {
		t.Errorf("the command of a step that is not a RUN = %q, want none", got)
	}
}

// TestKnownEnvironments covers one RUN under two environments.
func TestKnownEnvironments(t *testing.T) {
	a := func(value string) snapshot.EnvVar { return snapshot.EnvVar{Name: "A", Value: id(value)} }
	token := func(name string) snapshot.EnvVar { return snapshot.EnvVar{Name: name, Withheld: true} }
	for _, tt := range []struct {
		name     string
		base, pr []snapshot.EnvVar
		withheld bool
		want     bool
	}{
		{"equal", []snapshot.EnvVar{a("1")}, []snapshot.EnvVar{a("1")}, false, true},
		{"another value", []snapshot.EnvVar{a("1")}, []snapshot.EnvVar{a("2")}, false, false},
		{"another value beside a withheld one", []snapshot.EnvVar{a("1"), token("T")}, []snapshot.EnvVar{a("2"), token("T")}, true, false},
		{"a withheld value", []snapshot.EnvVar{token("A")}, []snapshot.EnvVar{a("2")}, true, true},
		{"a withheld name", []snapshot.EnvVar{token("***")}, []snapshot.EnvVar{a("2")}, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			platform := func(env []snapshot.EnvVar) *snapshot.Platform {
				step := run("make", missed, 0)
				step.Environment, step.Withheld = 0, tt.withheld && env[len(env)-1].Withheld
				p := &build(0, from("a"), step).Platforms[0]
				p.Environments = [][]snapshot.EnvVar{env}
				return p
			}
			if got := knownSteps(platform(tt.base), platform(tt.pr)).maybe[1]; got != tt.want {
				t.Errorf("the base build may have the step = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestCollapsedStages covers stages api and web, which share their steps in one
// build only because their base image is the same there.
func TestCollapsedStages(t *testing.T) {
	copies := func(vertex, image int) snapshot.Step { return file("COPY a .", vertex, image, 0) }
	context := source(snapshot.SourceLocal, "context")
	x, y := with(from("x AS api"), command("x")), with(from("y AS api"), command("y"))
	web := with(from("x AS web"), command("x"))
	shared := []snapshot.Step{context, x, copies(missed, 1)}
	split := []snapshot.Step{context, y, copies(missed, 1), web, copies(missed, 3)}
	t.Run("split", func(t *testing.T) {
		r := explained(t, build(0, shared...), build(0, split...))
		wantMisses(t, r, "3 input-changed base-image@2 added@3", "5 unknown source-content incomplete-cache")
	})
	t.Run("shared", func(t *testing.T) {
		r := explained(t, build(0, split...), build(0, shared...))
		// The base build ran this very step, for the other stage.
		wantMisses(t, r, "3 unknown source-content incomplete-cache")
	})
	t.Run("shared, with the stage that kept its image first", func(t *testing.T) {
		base := []snapshot.Step{context, web, copies(missed, 1), y, copies(missed, 3), run("api", missed, 4)}
		pr := []snapshot.Step{context, web, copies(missed, 1), run("api", missed, 2)}
		r := explained(t, build(0, base...), build(0, pr...))
		wantMisses(t, r, "3 unknown source-content incomplete-cache", "4 earlier-miss of 3")
	})
	t.Run("split, behind something withheld", func(t *testing.T) {
		secret := func(vertex, image int) snapshot.Step { return with(copies(vertex, image), withheld) }
		r := explained(t, build(0, context, x, secret(missed, 1)), build(0, context, y, secret(missed, 1), web, secret(missed, 3)))
		wantMisses(t, r, "3 input-changed base-image@2", "5 unknown source-content withheld-input incomplete-cache")
	})
}

func TestLostHit(t *testing.T) {
	steps := func(text string) []snapshot.Step {
		return []snapshot.Step{from("a"), run(text, lostHit, 0), run("b", lostHit, 1)}
	}
	r := explained(t, build(0, steps("a")...), build(1, steps("a")...))
	wantMisses(t, r, "2 evicted", "3 earlier-miss of 2")
	// The step was found in the cache, so its change is not the cause.
	r = explained(t, build(0, steps("a")...), build(1, steps("c")...))
	wantMisses(t, r, "2 evicted instruction@2", "3 earlier-miss of 2")
}

func TestEarlierMiss(t *testing.T) {
	line := func(s snapshot.Step, n int) snapshot.Step {
		s.Lines = snapshot.Lines{Start: n, End: n}
		return s
	}
	t.Run("two earlier misses, through a hit and a step without text", func(t *testing.T) {
		pr := build(1, from("a"), run("a", missed, 0), run("b", missed, 0), run("c", hit, 2), file("", silent, 1), run("d", missed, 3, 4), run("e", missed, 3))
		wantMisses(t, explained(t, pr, pr), "2 incomplete-cache", "3 incomplete-cache", "6 earlier-miss of 2", "7 earlier-miss of 3")
	})
	t.Run("first in the Dockerfile, not in the steps", func(t *testing.T) {
		pr := build(1, line(from("a"), 1), line(run("late", missed, 0), 9), line(run("early", missed, 0), 3), line(run("last", missed, 1, 2), 10))
		wantMisses(t, explained(t, pr, pr), "3 cache-not-used", "9 cache-not-used", "10 earlier-miss of 3")
	})
	t.Run("keeps its own changes, and only those", func(t *testing.T) {
		r := explained(t, build(0, from("a"), run("a", missed, 0), run("b", missed, 1)), build(1, from("a"), run("c", missed, 0), run("d", missed, 1)))
		wantMisses(t, r, "2 input-changed instruction@2", "3 earlier-miss of 2 instruction@3")
	})
}

func TestChangesBeforeTheMiss(t *testing.T) {
	merge := snapshot.Step{Op: snapshot.OpMerge, Vertex: silent, Inputs: []int{1}, Environment: -1}
	local := source(snapshot.SourceLocal, "context")
	for _, tt := range []struct {
		name     string
		base, pr []snapshot.Step
		want     []string
	}{
		{
			"moved to after the miss",
			[]snapshot.Step{from("a"), run("a", missed, 0), run("b", missed, 1), run("c", missed, 2)},
			[]snapshot.Step{from("a"), run("b", missed, 0), run("c", missed, 1), run("a", missed, 2)},
			[]string{"2 input-changed moved@4", "3 earlier-miss of 2", "4 earlier-miss of 2 moved@4"},
		},
		{
			"withheld step that moved to after the miss",
			[]snapshot.Step{from("a"), with(run("a", missed, 0), withheld), run("b", missed, 1), run("c", missed, 2)},
			[]snapshot.Step{from("a"), run("b", missed, 0), run("c", missed, 1), with(run("a", missed, 2), withheld)},
			[]string{"2 unknown withheld-input incomplete-cache", "3 earlier-miss of 2", "4 earlier-miss of 2"},
		},
		{
			"step that moved behind something withheld",
			[]snapshot.Step{from("a"), run("x", missed, 0), run("b", missed, 1), run("c", missed, 2)},
			[]snapshot.Step{from("a"), run("b", missed, 0), run("c", missed, 1), with(run("s", silent, 2), withheld), run("x", silent, 3)},
			[]string{"2 unknown withheld-input incomplete-cache", "3 earlier-miss of 2"},
		},
		{
			"base image, removed steps and an own change",
			[]snapshot.Step{from("a"), run("x", missed, 0), run("y", missed, 1), run("b", missed, 2)},
			[]snapshot.Step{from("b"), with(run("b", missed, 0), command("other"))},
			[]string{"2 input-changed base-image@1 removed@2 removed@3 other-field@2"},
		},
		{
			"through steps without text and steps that BuildKit did not report",
			[]snapshot.Step{from("a"), run("x", missed, 0), merge, run("b", missed, 2)},
			[]snapshot.Step{from("b"), run("y", silent, 0), merge, run("b", missed, 2)},
			[]string{"4 input-changed base-image@1 instruction@2"},
		},
		{
			"not a change that a hit covers",
			[]snapshot.Step{from("a"), run("x", missed, 0), run("a", missed, 1), local, file("COPY b .", missed, 2, 3)},
			[]snapshot.Step{from("b"), run("a", hit, 0), local, file("COPY b .", missed, 1, 2)},
			[]string{"4 unknown source-content incomplete-cache"},
		},
		{
			"not what the other build has before the miss too",
			[]snapshot.Step{from("x AS api"), with(from("z AS web"), command("z")), run("b", missed, 1)},
			[]snapshot.Step{with(from("z AS api"), command("z")), run("c", missed, 0)},
			[]string{"2 input-changed instruction@2"},
		},
		{
			"a step that moved and still comes before the miss, once",
			[]snapshot.Step{from("a"), run("x", missed, 0), run("y", missed, 1), run("b", missed, 2)},
			[]snapshot.Step{from("a"), run("y", silent, 0), run("x", silent, 1), run("b", missed, 2)},
			[]string{"4 input-changed moved@2"},
		},
		{
			"not a line that the base build has, when the miss may have the wrong partner",
			[]snapshot.Step{from("a"), from("b"), run("x", missed, 0), with(run("y", missed, 1), withheld)},
			[]snapshot.Step{with(from(" b"), command("FROM b")), with(with(run(" y", missed, 0), withheld), command("another secret"))},
			[]string{"2 unknown withheld-input incomplete-cache"},
		},
		{
			"another file at the same URL",
			[]snapshot.Step{from("a"), source(snapshot.SourceHTTP, "url", "1"), file("ADD x .", missed, 0, 1), run("b", missed, 2)},
			[]snapshot.Step{from("a"), source(snapshot.SourceHTTP, "url", "2"), file("ADD x .", silent, 0, 1), run("b", missed, 2)},
			[]string{"4 input-changed remote-source@3"},
		},
		{
			"another file at the same URL that a hit covers",
			[]snapshot.Step{from("a"), source(snapshot.SourceHTTP, "url", "1"), file("ADD x .", missed, 0, 1), run("b", missed, 2)},
			[]snapshot.Step{from("a"), source(snapshot.SourceHTTP, "url", "2"), file("ADD x .", hit, 0, 1), run("b", missed, 2)},
			[]string{"4 unknown remote-source incomplete-cache"},
		},
		{
			"other ignore patterns",
			[]snapshot.Step{from("a"), source(snapshot.SourceLocal, "context", "1"), file("COPY . .", missed, 0, 1), run("b", missed, 2)},
			[]snapshot.Step{from("a"), source(snapshot.SourceLocal, "context", "2"), file("COPY . .", silent, 0, 1), run("b", missed, 2)},
			[]string{"4 unknown ignore-patterns source-content incomplete-cache"},
		},
		{
			"other ignore patterns that a hit covers",
			[]snapshot.Step{from("a"), source(snapshot.SourceLocal, "context", "1"), file("COPY . .", missed, 0, 1), run("b", missed, 2)},
			[]snapshot.Step{from("a"), source(snapshot.SourceLocal, "context", "2"), file("COPY . .", hit, 0, 1), run("b", missed, 2)},
			[]string{"4 unknown source-content incomplete-cache"},
		},
		{
			"past a source that the builder kept",
			[]snapshot.Step{from("a"), run("b", missed, 0)},
			[]snapshot.Step{with(from("b"), func(s *snapshot.Step) { s.Vertex = hit }), run("b", missed, 0)},
			[]string{"2 input-changed base-image@1"},
		},
		{
			"before an added step",
			[]snapshot.Step{from("a")},
			[]snapshot.Step{from("b"), run("b", missed, 0)},
			[]string{"2 input-changed base-image@1 added@2"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			wantMisses(t, explained(t, build(0, tt.base...), build(1, tt.pr...)), tt.want...)
		})
	}
	t.Run("a withheld build context", func(t *testing.T) {
		for _, tt := range []struct {
			vertex int
			want   string
		}{
			{silent, "4 unknown source-content withheld-input incomplete-cache"},
			{hit, "4 unknown source-content incomplete-cache"},
		} {
			steps := []snapshot.Step{from("a"), local, file("COPY . .", tt.vertex, 0, 1), run("b", missed, 2)}
			base, pr := build(0, steps...), build(1, steps...)
			pr.Platforms[0].Contexts[0].Withheld = true
			wantMisses(t, explained(t, base, pr), tt.want)
		}
	})
	t.Run("more steps than are looked at", func(t *testing.T) {
		steps := func(image string) []snapshot.Step {
			out := []snapshot.Step{from(image)}
			for i := range defaultLimits().inputs + 1 {
				out = append(out, run(fmt.Sprint(i), silent, i))
			}
			out[len(out)-1].Vertex = missed
			return out
		}
		want := " unknown not-examined incomplete-cache"
		r := explained(t, build(0, steps("a")...), build(1, steps("b")...))
		wantMisses(t, r, fmt.Sprint(defaultLimits().inputs+2)+want)
		last := run(fmt.Sprint(defaultLimits().inputs), missed, 0)
		r = explained(t, build(0, steps("a")...), build(1, from("b"), last))
		wantMisses(t, r, "2"+want)
	})
}

func TestWalkCountsInputs(t *testing.T) {
	steps := []snapshot.Step{from("a"), run("a", missed, slices.Repeat([]int{0}, defaultLimits().inputs)...), run("b", missed, 1)}
	lim := defaultLimits()
	lim.reportInputs = lim.inputs + 3
	w := newWalker(steps, &lim)
	if v, ok := w.walk(1, func(int) bool { return false }); !ok || len(v) != 1 {
		t.Errorf("walk() = %+v, %v, want one step", v, ok)
	}
	if _, ok := w.walk(2, func(int) bool { return false }); ok {
		t.Errorf("walk() examined more than %d inputs", defaultLimits().inputs)
	}
	lim.reportInputs = lim.inputs - 1
	if _, ok := w.walk(1, func(int) bool { return false }); ok {
		t.Error("walk() examined more inputs than were left for the report")
	}
}

func TestChangesAreCapped(t *testing.T) {
	steps := func(image string) []snapshot.Step {
		out := []snapshot.Step{}
		inputs := []int{}
		for i := range 2 * defaultLimits().changes {
			out = append(out, from(fmt.Sprint(image, i)))
			inputs = append(inputs, i)
		}
		return append(out, file("COPY a .", missed, inputs...))
	}
	r := explained(t, build(0, steps("a")...), build(1, steps("b")...))
	if got := len(r.Platforms[0].Misses[0].Changes); got != defaultLimits().changes {
		t.Errorf("the miss has %d changes, want %d", got, defaultLimits().changes)
	}
}

// vars returns a build of a RUN with n variables, whose values differ between
// two builds with another value, and then a step that it does not change.
func vars(n int, value string) *snapshot.Snapshot {
	step := run("a", missed, 0)
	step.Fingerprints.Ancestor = id(value)
	s := build(1, from("a"), step, with(run("b", missed, 1), func(s *snapshot.Step) { s.Fingerprints.Ancestor = id(value, 2) }))
	p := &s.Platforms[0]
	p.Environments = [][]snapshot.EnvVar{{}}
	p.Steps[1].Environment, p.Steps[2].Environment = 0, 0
	for i := range n {
		p.Environments[0] = append(p.Environments[0], snapshot.EnvVar{Name: fmt.Sprintf("V%03d", i), Value: id(value)})
	}
	return s
}

func TestOmittedChanges(t *testing.T) {
	const n = 25
	lim, listed := compare.DefaultLimits(), defaultLimits()
	base, pr := vars(n, "1"), vars(n, "2")
	for _, tt := range []struct {
		name                     string
		variables, changes, most int
		want                     [2]int
	}{
		{"past the limit on variables", 20, 100, 1000, [2]int{20, 20}},
		{"past the limit on changes", 100, 10, 1000, [2]int{10, 10}},
		{"past the limit of the report", 20, 100, 5, [2]int{5, 1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			lim.Variables, listed.changes, listed.reportChanges = tt.variables, tt.changes, tt.most
			r := reportWithin(base, pr, compare.BuildsWithin(base, pr, lim), listed)
			for i, m := range r.Platforms[0].Misses {
				if len(m.Changes) != tt.want[i] || len(m.Changes)+m.OmittedChanges != n {
					t.Errorf("miss %d lists %d changes and omits %d, want %d of %d", i, len(m.Changes), m.OmittedChanges, tt.want[i], n)
				}
			}
		})
	}
}

func TestNotExamined(t *testing.T) {
	base, pr := vars(1, "1"), vars(1, "2")
	lim := compare.DefaultLimits()
	lim.Compared = 1
	r := reportWithin(base, pr, compare.BuildsWithin(base, pr, lim), defaultLimits())
	wantMisses(t, r, "2 unknown not-examined incomplete-cache", "3 earlier-miss of 2 not-examined")

	// The variables of a step before the miss were not compared.
	pr.Platforms[0].Steps[1].Vertex = silent
	r = reportWithin(base, pr, compare.BuildsWithin(base, pr, lim), defaultLimits())
	wantMisses(t, r, "3 unknown not-examined incomplete-cache")

	// A change that is found is still certain.
	b := &pr.Platforms[0].Steps[2]
	b.Text, b.Fingerprints.Command = "RUN c", id("c")
	r = reportWithin(base, pr, compare.BuildsWithin(base, pr, lim), defaultLimits())
	wantMisses(t, r, "3 input-changed instruction@3 not-examined")
	own := b.Environment
	base.Platforms[0].Steps[2].Environment, b.Environment = -1, -1
	r = reportWithin(base, pr, compare.BuildsWithin(base, pr, lim), defaultLimits())
	wantMisses(t, r, "3 input-changed instruction@3 not-examined")
	base.Platforms[0].Steps[2].Environment, b.Environment = own, own
	a := &pr.Platforms[0].Steps[1]
	a.Vertex, a.Text, a.Fingerprints.Command = missed, "RUN d", id("d")
	r = reportWithin(base, pr, compare.BuildsWithin(base, pr, lim), defaultLimits())
	wantMisses(t, r, "2 input-changed instruction@2 not-examined", "3 earlier-miss of 2 instruction@3 not-examined")
	a.Vertex = silent

	pr.Cache.NoCache = &snapshot.NoCache{Stages: []string{}}
	r = reportWithin(base, pr, compare.BuildsWithin(base, pr, lim), defaultLimits())
	wantMisses(t, r, "3 no-cache instruction@2 instruction@3 not-examined")
}

// longText returns a base build and one of a pull request with n misses that all
// read one COPY, whose text has size bytes.
func longText(n, size int) (base, pr *snapshot.Snapshot) {
	of := func(version string) *snapshot.Snapshot {
		steps := []snapshot.Step{
			from("alpine"), source(snapshot.SourceLocal, "context"),
			file("COPY"+strings.Repeat("a", size), hit, 0, 1),
		}
		for i := range n {
			steps = append(steps, run(fmt.Sprint(version, i), missed, 2))
		}
		return build(0, steps...)
	}
	return of("old"), of("new")
}

// newLongText is longText for a step that the base build does not have, and that
// follows one that another build put in the cache.
func newLongText(n, size int) (base, pr *snapshot.Snapshot) {
	steps := []snapshot.Step{from("alpine"), run("elsewhere", hit, 0), run(strings.Repeat("a", size), silent, 1)}
	for i := range n {
		steps = append(steps, run(fmt.Sprint(i), missed, 2))
	}
	return build(0, from("alpine")), build(0, steps...)
}

// TestLongTextIsReadOnce checks that the time does not grow with the misses
// times the length of a text that they all depend on.
func TestLongTextIsReadOnce(t *testing.T) {
	for name, builds := range map[string]func(n, size int) (base, pr *snapshot.Snapshot){"in both": longText, "new": newLongText} {
		fastest := func(n int) time.Duration {
			base, pr := builds(n, 1<<20)
			c := compare.Builds(base, pr)
			best := time.Duration(math.MaxInt64)
			for range 5 {
				start := time.Now()
				Report(base, pr, c)
				best = min(best, time.Since(start))
			}
			return best
		}
		if few, many := fastest(2), fastest(1000); many > 8*few {
			t.Errorf("%s: Report() took %v with 2 misses and %v with 1000, want about the same", name, few, many)
		}
	}
}

func BenchmarkReport(b *testing.B) {
	for _, bb := range []struct {
		name    string
		n, size int
	}{{"1000 misses", 1000, 40}, {"200 misses on a long text", 200, 1 << 20}} {
		b.Run(bb.name, func(b *testing.B) {
			base, pr := longText(bb.n, bb.size)
			c := compare.Builds(base, pr)
			for b.Loop() {
				Report(base, pr, c)
			}
		})
	}
}

// TestDecoys checks that misses that read a step with more inputs than a walk
// examines do not use up the inputs of the report.
func TestDecoys(t *testing.T) {
	steps := func(image string) []snapshot.Step {
		out := []snapshot.Step{from(image), run("huge", silent, slices.Repeat([]int{0}, 50)...)}
		for i := range 20 {
			out = append(out, run(fmt.Sprint("decoy ", i), missed, 1))
		}
		return append(out, run("real", missed, 0))
	}
	base, pr := build(0, steps("a")...), build(1, steps("b")...)
	lim := defaultLimits()
	lim.inputs, lim.reportInputs = 10, 50
	got := summaries(&reportWithin(base, pr, compare.Builds(base, pr), lim).Platforms[0])
	if got[0] != "3 unknown source-content not-examined incomplete-cache" || got[20] != "23 input-changed base-image@1" {
		t.Errorf("misses = %q", got)
	}
}

// TestPaths covers a step that reads another path, which is not in BuildKit's
// cache key.
func TestPaths(t *testing.T) {
	at := func(s snapshot.Step, path string) snapshot.Step {
		s.Fingerprints.Command, s.Fingerprints.Paths = id("same"), id(path)
		return s
	}
	local, image := source(snapshot.SourceLocal, "context"), source(snapshot.SourceImage, "x")
	for _, tt := range []struct {
		name     string
		source   snapshot.Step
		base, pr snapshot.Step
		want     string
	}{
		{"build context", local, file("COPY a/f .", missed, 0, 1), file("COPY b/f .", missed, 0, 1), "instruction@3 source-content"},
		{"same text", local, file("COPY $D/f .", missed, 0, 1), file("COPY $D/f .", missed, 0, 1), "other-field@3 source-content"},
		{"image", image, file("COPY --from=x a/f .", missed, 0, 1), file("COPY --from=x b/f .", missed, 0, 1), "instruction@3 source-content"},
		{"stage", from("x"), file("COPY --from=x a/f .", missed, 0, 1), file("COPY --from=x b/f .", missed, 0, 1), "instruction@3 source-content"},
		{"repository", git("r", "1"), file("COPY a/f .", missed, 0, 1), file("COPY b/f .", missed, 0, 1), "instruction@3 remote-source"},
		{"mount", image, run("--mount=from=x,source=a m", missed, 0, 1), run("--mount=from=x,source=b m", missed, 0, 1), "instruction@3 source-content"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, imports := range []int{0, 1} {
				base := build(0, from("a"), tt.source, at(tt.base, "a"))
				r := explained(t, base, build(imports, from("a"), tt.source, at(tt.pr, "b")))
				wantMisses(t, r, "3 unknown "+tt.want+" incomplete-cache")
				after := build(imports, from("a"), tt.source, at(with(tt.pr, func(s *snapshot.Step) { s.Vertex = silent }), "b"), run("z", missed, 2))
				r = explained(t, build(0, from("a"), tt.source, at(tt.base, "a"), run("z", missed, 2)), after)
				wantMisses(t, r, "4 unknown "+tt.want+" incomplete-cache")
			}
		})
	}
}

// TestSecondPush covers stages that share their steps in the base build, and
// not in a pull request whose earlier push filled the cache.
func TestSecondPush(t *testing.T) {
	stages := func(api, web string) []snapshot.Step {
		return []snapshot.Step{
			with(from(api+" AS api"), command(api)), run("setup", hit, 0), run("make", missed, 1),
			with(from(web+" AS web"), command(web)), run("setup", hit, 3), run("make", missed, 4),
		}
	}
	base := build(0, stages("x", "x")[:3]...)
	r := explained(t, base, build(1, stages("y", "z")...))
	wantMisses(t, r, "3 unknown added@3 incomplete-cache", "6 unknown not-examined incomplete-cache")

	// A new line is added whatever filled the cache.
	other := stages("y", "z")
	other[5] = run("new", missed, 4)
	wantMisses(t, explained(t, base, build(1, other...)), "3 unknown not-examined incomplete-cache", "6 input-changed added@6")

	// And so is a repeated line after a step that the base build has.
	r = explained(t, build(0, from("a"), run("x", missed, 0)), build(1, from("a"), run("x", hit, 0), run("x", missed, 1)))
	wantMisses(t, r, "3 input-changed added@3")
}

func TestShorten(t *testing.T) {
	for _, tt := range []struct {
		text  string
		limit int
		want  string
	}{
		{"", 5, ""},
		{"abcde", 5, "abcde"},
		{"abcdef", 5, "ab…"},
		{"aéé", 5, "aéé"},
		{"aééé", 5, "a…"},
		{"abcdef", 3, "…"},
	} {
		if got := shorten(tt.text, tt.limit); got != tt.want {
			t.Errorf("shorten(%q, %d) = %q, want %q", tt.text, tt.limit, got, tt.want)
		}
	}
	long := strings.Repeat("é", defaultLimits().text)
	name := strings.Repeat("N", 2*defaultLimits().name)
	base := build(0, from("a"), run(long, missed, 0))
	pr := build(1, from("a"), run(long, missed, 0))
	for i, s := range []*snapshot.Snapshot{base, pr} {
		p := &s.Platforms[0]
		p.Environments = [][]snapshot.EnvVar{{{Name: name, Value: id(i)}}}
		p.Steps[1].Environment, p.Steps[1].Fingerprints.Ancestor = 0, id(i)
	}
	m := explained(t, base, pr).Platforms[0].Misses[0]
	for _, tt := range []struct {
		got   string
		limit int
	}{{m.Step.Text, defaultLimits().text}, {m.Changes[0].Step.Text, defaultLimits().text}, {m.Changes[0].Name, defaultLimits().name}} {
		if len(tt.got) < tt.limit-1 || len(tt.got) > tt.limit || !strings.HasSuffix(tt.got, ellipsis) || !utf8.ValidString(tt.got) {
			t.Errorf("text of %d bytes = %q, want %d with an ellipsis", len(tt.got), tt.got, tt.limit)
		}
	}
}

// TestReportSize encodes the largest report that the collector's limits allow.
func TestReportSize(t *testing.T) {
	const misses = 100_000
	text := strings.Repeat("<", 2*defaultLimits().text)
	changes := slices.Repeat([]report.Change{{Kind: report.ChangeEnvironment, Name: text, Step: report.Step{Text: text}}}, defaultLimits().changes)
	r := &report.Report{Platforms: []report.Platform{{}}}
	for range misses {
		r.Platforms[0].Misses = append(r.Platforms[0].Misses, report.Miss{Step: report.Step{Text: text}, Changes: slices.Clone(changes)})
	}
	lim := defaultLimits()
	limitSize(r, &lim)
	total := 0
	for i, m := range r.Platforms[0].Misses {
		if len(m.Changes) == 0 {
			t.Fatalf("miss %d has no change left", i)
		}
		total += len(m.Changes)
	}
	if total > defaultLimits().reportChanges+misses {
		t.Errorf("the report has %d changes", total)
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the report has %d changes in %d bytes", total, len(b))
	if len(b) > 100<<20 {
		t.Errorf("the report has %d bytes, want at most 100 MiB", len(b))
	}
}

func TestWhatCanMiss(t *testing.T) {
	add := git("r", "1")
	add.Text, add.Vertex = "ADD https://example.com/a.git /a", missed
	pr := build(1, from("a"), add, run("a", hit, 0), run("b", silent, 2), run("c", missed, 3), file("", missed, 4))
	r := explained(t, pr, pr)
	wantMisses(t, r, "5 incomplete-cache")
	if got := r.Platforms[0]; got.Hits != 1 || got.Platform != "linux/amd64" {
		t.Errorf("platform = %q with %d hits, want linux/amd64 with 1", got.Platform, got.Hits)
	}
}

func TestNotCompared(t *testing.T) {
	for _, status := range []report.Status{
		report.StatusBaseNoSteps, report.StatusPRNoSteps, report.StatusFingerprintVersions, report.StatusNoCommonPlatform,
	} {
		t.Run(string(status), func(t *testing.T) {
			base := &snapshot.Snapshot{Provenance: snapshot.ProvenanceMissing}
			pr := &snapshot.Snapshot{Provenance: snapshot.ProvenanceUnsupported}
			notCompared := []report.NotCompared{{Platform: "linux/arm64", Reason: report.ReasonOnlyInPR}}
			r := Report(base, pr, &compare.Result{Status: status, NotCompared: notCompared})
			if p := problem(r, defaultLimits()); p != "" {
				t.Error(p)
			}
			if r.SchemaVersion != report.SchemaVersion || r.Status != status || r.BaseProvenance != base.Provenance || r.PRProvenance != pr.Provenance {
				t.Errorf("report = %+v", r)
			}
			if !slices.Equal(r.NotCompared, notCompared) || len(r.Platforms) != 0 || r.Cache.State != report.CacheNoImport {
				t.Errorf("report = %+v", r)
			}
			if p := problem(Report(base, pr, &compare.Result{Status: status}), defaultLimits()); p != "" {
				t.Error(p)
			}
		})
	}
}

func TestReadCache(t *testing.T) {
	start := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	vertex := func(kind snapshot.VertexKind, from, to int) snapshot.Vertex {
		return snapshot.Vertex{Kind: kind, Started: start.Add(time.Duration(from) * time.Millisecond), Completed: start.Add(time.Duration(to) * time.Millisecond)}
	}
	half := vertex(snapshot.VertexCacheImport, 900, 0)
	half.Completed = time.Time{}
	unstarted := vertex(snapshot.VertexCacheImport, 0, 900)
	unstarted.Started = time.Time{}
	c, _ := readCache(&snapshot.Snapshot{
		Cache: snapshot.Cache{
			Imports: []snapshot.CacheImport{{Type: snapshot.CacheLocal}, {Type: snapshot.CacheRegistry}},
			NoCache: &snapshot.NoCache{Stages: []string{"a", "b"}},
		},
		Vertices: []snapshot.Vertex{
			vertex(snapshot.VertexCacheImport, 50, 60),
			vertex(snapshot.VertexCacheImport, 0, 30),
			vertex(snapshot.VertexCacheImport, 5, 10),
			vertex(snapshot.VertexCacheImport, 20, 40),
			vertex(snapshot.VertexCacheImport, 40, 45),
			vertex(snapshot.VertexCacheImport, 90, 80),
			half, unstarted,
			{Kind: snapshot.VertexCacheImport},
			vertex(snapshot.VertexCacheExport, 100, 107),
			{Kind: snapshot.VertexCacheExport, Started: start, Completed: start.Add(1600 * time.Microsecond)},
			{Kind: snapshot.VertexCacheExport, Started: start.Add(time.Second), Completed: start.Add(time.Second + 1600*time.Microsecond)},
			vertex(snapshot.VertexStep, 0, 1000),
			{Kind: snapshot.VertexInternal, Cached: true},
		},
	})
	if c.ImportMillis != 55 || c.ExportMillis != 10 {
		t.Errorf("import, export = %d, %d ms, want 55, 10", c.ImportMillis, c.ExportMillis)
	}
	if !slices.Equal(c.Imports, []report.CacheImport{{Type: snapshot.CacheLocal}, {Type: snapshot.CacheRegistry}}) || !slices.Equal(c.NoCacheStages, []string{"a", "b"}) || c.NoCache {
		t.Errorf("cache = %+v", c)
	}
	if c.State != report.CacheNotUsed || c.FailedImports != 0 {
		t.Errorf("state = %q with %d failed imports, want %q with 0", c.State, c.FailedImports, report.CacheNotUsed)
	}
}

// TestCoveredLongTimes checks times that add up to more than a time.Duration
// holds, as a record can have any.
func TestCoveredLongTimes(t *testing.T) {
	year := func(y int) time.Time { return time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC) }
	got := covered([]interval{{year(2), year(4002)}, {year(5002), year(9002)}})
	// The Gregorian calendar has 146,097 days every 400 years.
	if want := int64(20 * 146_097 * 24 * 60 * 60 * 1000); got != want {
		t.Errorf("covered() = %d, want %d", got, want)
	}
}

func TestMillis(t *testing.T) {
	start := time.Unix(100, 0)
	for _, tt := range []struct {
		name     string
		from, to time.Time
		want     int64
	}{
		{"both", start, start.Add(1500 * time.Microsecond), 1},
		{"no start", time.Time{}, start, 0},
		{"no end", start, time.Time{}, 0},
		{"reversed", start, start.Add(-time.Second), 0},
		{"equal", start, start, 0},
	} {
		if got := millis(tt.from, tt.to); got != tt.want {
			t.Errorf("%s: millis() = %d, want %d", tt.name, got, tt.want)
		}
	}
}

// TestCachedSource checks that a source that the builder kept is not a use of
// the cache.
func TestCachedSource(t *testing.T) {
	image := from("a")
	image.Vertex = hit
	pr := build(1, image, run("a", missed, 0))
	r := explained(t, pr, pr)
	wantMisses(t, r, "2 cache-not-used")
	if r.Cache.State != report.CacheNotUsed || r.Platforms[0].Hits != 0 {
		t.Errorf("cache state = %q with %d hits, want %q with 0", r.Cache.State, r.Platforms[0].Hits, report.CacheNotUsed)
	}
}

// TestCachedVertexOfNoStep checks a vertex that no step points to, as BuildKit
// reports for the image of a "# syntax=" line that the builder kept. Without
// platforms, nothing says which vertices are steps.
func TestCachedVertexOfNoStep(t *testing.T) {
	pr := build(1, from("a"), run("a", missed, 0))
	pr.Vertices = append(pr.Vertices, snapshot.Vertex{Kind: snapshot.VertexStep, Cached: true})
	r := explained(t, pr, pr)
	wantMisses(t, r, "2 cache-not-used")
	if r.Cache.State != report.CacheNotUsed {
		t.Errorf("cache state = %q, want %q", r.Cache.State, report.CacheNotUsed)
	}
	pr.Platforms = nil
	if c, _ := readCache(pr); c.State != report.CacheUsed {
		t.Errorf("cache state without platforms = %q, want %q", c.State, report.CacheUsed)
	}
}

// TestStageNamesAreShort checks that a stage name, which a report repeats for
// every platform, is cut.
func TestStageNamesAreShort(t *testing.T) {
	pr := build(1, from("a"), run("a", missed, 0))
	long := strings.Repeat("s", 1<<20)
	pr.Cache.NoCache = &snapshot.NoCache{Stages: []string{"web", long}}
	got := explained(t, pr, pr).Cache.NoCacheStages
	want := []string{"web", strings.Repeat("s", defaultLimits().name-len(ellipsis)) + ellipsis}
	if !slices.Equal(got, want) {
		t.Errorf("stages of %d and %d bytes, want %q", len(got[0]), len(got[1]), want)
	}
	if pr.Cache.NoCache.Stages[1] != long {
		t.Error("Report() changed the snapshot")
	}
}
