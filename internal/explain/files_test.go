package explain

import (
	"strings"
	"testing"

	"github.com/ichnos-project/ichnos/internal/compare"
	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// reads gives a step a source path in the first build context.
func reads(path string) func(*snapshot.Step) {
	return func(s *snapshot.Step) {
		s.Sources = []snapshot.Source{{Path: path}}
		s.Fingerprints.Paths = id(path)
	}
}

func TestChangedFiles(t *testing.T) {
	local := source(snapshot.SourceLocal, "context")
	copyOf := func(text, path string, vertex int, inputs ...int) snapshot.Step {
		return with(file(text, vertex, inputs...), reads(path))
	}
	missedCopy := []snapshot.Step{from("a"), local, copyOf("COPY a .", "a", missed, 0, 1)}
	afterHit := []snapshot.Step{from("a"), local, copyOf("COPY b .", "b", hit, 0, 1), copyOf("COPY a .", "a", missed, 2, 1)}
	silentCopy := []snapshot.Step{from("a"), local, copyOf("COPY a .", "a", silent, 0, 1), run("x", missed, 2)}
	twins := []snapshot.Step{
		from("a"), local,
		with(copyOf("COPY x/a .", "x/a", missed, 0, 1), command("copy a")),
		with(copyOf("COPY y/a .", "y/a", missed, 0, 1), command("copy a")),
	}
	moved := []snapshot.Step{from("a"), local, copyOf("COPY */a .", "*/a", missed, 0, 1)}
	filter := &snapshot.NoCache{Stages: []string{"b"}}

	for _, tt := range []struct {
		name    string
		base    []snapshot.Step
		pr      []snapshot.Step // when it differs from base
		noCache *snapshot.NoCache
		changed string
		want    []string
	}{
		{name: "copied file", base: missedCopy, changed: "a", want: []string{"3 input-changed file:a@3"}},
		{name: "another file", base: missedCopy, changed: "b", want: []string{"3 unknown generated-file incomplete-cache"}},
		{name: "copied file and attributes", base: missedCopy, changed: "a .gitattributes", want: []string{"3 unknown file:a@3 source-content incomplete-cache"}},
		{name: "edited match", base: moved, changed: "x/a", want: []string{"3 input-changed file:x/a@3"}},
		{name: "copied file and a filter", base: missedCopy, noCache: filter, changed: "a", want: []string{"3 unknown file:a@3 no-cache-filter source-content incomplete-cache"}},
		{name: "--no-cache", base: missedCopy, noCache: &snapshot.NoCache{Stages: []string{}}, changed: "a", want: []string{"3 no-cache file:a@3"}},
		{
			name: "lost from the cache", base: missedCopy, pr: []snapshot.Step{from("a"), local, copyOf("COPY a .", "a", lostHit, 0, 1)},
			changed: "a", want: []string{"3 evicted file:a@3"},
		},
		{
			name: "after another miss", base: []snapshot.Step{from("a"), local, run("x", missed, 0), copyOf("COPY a .", "a", missed, 2, 1)},
			changed: "a", want: []string{"3 cache-not-used", "4 earlier-miss of 3 file:a@4"},
		},
		{name: "another step can have the key", base: twins, changed: "x/a", want: []string{
			"3 unknown file:x/a@3 source-content incomplete-cache", "4 unknown generated-file incomplete-cache",
		}},
		{name: "in a step that reported nothing", base: silentCopy, changed: "a", want: []string{"4 unknown source-content incomplete-cache"}},
		{name: "not in a step that reported nothing", base: silentCopy, changed: "b", want: []string{"4 unknown generated-file incomplete-cache"}},
		{name: "behind a hit", base: afterHit, changed: "b", want: []string{"4 unknown source-content incomplete-cache"}},
		{name: "not behind a hit", base: afterHit, changed: "c", want: []string{"4 unknown generated-file incomplete-cache"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.pr == nil {
				tt.pr = tt.base
			}
			base, pr := build(1, tt.base...), build(1, tt.pr...)
			pr.Cache.NoCache = tt.noCache
			for _, s := range []*snapshot.Snapshot{base, pr} {
				s.Platforms[0].Contexts[0].Dir = "."
				s.Platforms[0].Contexts[0].IgnorePatterns = nil
			}
			var files []compare.File
			for name := range strings.FieldsSeq(tt.changed) {
				files = append(files, compare.File{Path: name})
			}
			c := compare.Builds(base, pr)
			compare.AddFiles(base, pr, c, files, func(s string) string { return s })
			r := Report(base, pr, c)
			if p := problem(r, defaultLimits()); p != "" {
				t.Error(p)
			}
			wantMisses(t, r, tt.want...)
			if r.GitDiff != c.GitDiff {
				t.Errorf("GitDiff = %q, want %q", r.GitDiff, c.GitDiff)
			}
		})
	}
}
