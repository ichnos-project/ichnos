package explain

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ichnos-project/ichnos/internal/collect"
	"github.com/ichnos-project/ichnos/internal/compare"
	"github.com/ichnos-project/ichnos/pkg/report"
	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

func labSnapshot(t *testing.T, path string) *snapshot.Snapshot {
	t.Helper()
	rec, err := collect.NewBundleCollector().Collect(t.Context(), collect.Source{Path: path})
	if err != nil {
		t.Fatalf("Collect(%s) error = %v", path, err)
	}
	s, err := collect.Snapshot(t.Context(), rec)
	if err != nil {
		t.Fatalf("Snapshot(%s) error = %v", path, err)
	}
	return s
}

// summary is a miss as "line cause", then each change as "kind[:name]@line" and
// each possible cause, or the line that an earlier miss follows.
func summary(p *report.Platform, m *report.Miss) string {
	out := fmt.Sprintf("%d %s", m.Step.Lines.Start, m.Cause)
	if m.Follows >= 0 {
		out += fmt.Sprintf(" of %d", p.Misses[m.Follows].Step.Lines.Start)
	}
	for _, c := range m.Changes {
		out += " " + string(c.Kind)
		if c.Name != "" {
			out += ":" + c.Name
		}
		out += fmt.Sprintf("@%d", c.Step.Lines.Start)
	}
	for _, c := range m.Possible {
		out += " " + string(c)
	}
	return out
}

func summaries(p *report.Platform) []string {
	out := []string{}
	for i := range p.Misses {
		out = append(out, summary(p, &p.Misses[i]))
	}
	return out
}

// labMisses are the misses of each scenario's pull request build that lab/README.md
// describes, after its platform's name when it has two.
func labMisses() map[string][]string {
	const content = " unknown source-content incomplete-cache"
	return map[string][]string{
		"control":             {},
		"changed-instruction": {"4 input-changed instruction@4", "5 earlier-miss of 4", "6 earlier-miss of 4"},
		"changed-base-image": {
			"2 input-changed base-image@1", "3 earlier-miss of 2", "4 earlier-miss of 2", "5 earlier-miss of 2", "6 earlier-miss of 2",
		},
		"continued-line":        {"4 input-changed instruction@4", "7 earlier-miss of 4"},
		"many-steps":            {"11 input-changed instruction@11", "12 earlier-miss of 11"},
		"copy-link":             {"4 input-changed instruction@4", "5 earlier-miss of 4", "6 earlier-miss of 4"},
		"added-step":            {"3 input-changed added@3", "4 earlier-miss of 3", "5 earlier-miss of 3", "6 earlier-miss of 3", "7 earlier-miss of 3"},
		"identical-lines":       {"4 input-changed added@4", "5 earlier-miss of 4", "6 earlier-miss of 4", "7 earlier-miss of 4", "8 earlier-miss of 4"},
		"changed-next-to-added": {"4 input-changed instruction@4", "5 earlier-miss of 4 added@5", "6 earlier-miss of 4", "7 earlier-miss of 4"},
		"two-cache-imports":     {"7 input-changed added@7"},
		"removed-step":          {"3 input-changed removed@3", "4 earlier-miss of 3", "5 earlier-miss of 3", "6 earlier-miss of 3"},
		"reordered-steps":       {"4 input-changed moved@4", "5 earlier-miss of 4", "6 earlier-miss of 4"},
		"added-env":             {"5 input-changed environment:MODE@5", "6 earlier-miss of 5", "7 earlier-miss of 5 environment:MODE@7"},
		"added-user":            {"5 input-changed other-field@5", "6 earlier-miss of 5", "7 earlier-miss of 5 other-field@7"},
		"changed-build-arg":     {"5 input-changed environment:MODE@5", "6 earlier-miss of 5", "7 earlier-miss of 5 environment:MODE@7"},
		"rotating-build-arg":    {"5 input-changed environment:BUILD_ID@5", "6 earlier-miss of 5", "7 earlier-miss of 5 environment:BUILD_ID@7"},
		"remote-add":            {"3 input-changed remote-source@3", "4 earlier-miss of 3", "5 earlier-miss of 3", "6 earlier-miss of 3"},
		"no-cache-import":       {"2 no-cache-import", "3 earlier-miss of 2", "4 earlier-miss of 2", "5 earlier-miss of 2", "6 earlier-miss of 2"},
		"failed-cache-import": {
			"2 cache-import-failed", "3 earlier-miss of 2", "4 earlier-miss of 2", "5 earlier-miss of 2", "6 earlier-miss of 2",
		},
		"min-mode-needed":          {"2 incomplete-cache", "3 earlier-miss of 2", "4 earlier-miss of 2", "7 earlier-miss of 2 instruction@7"},
		"no-cache-filter":          {"3 unknown no-cache-filter source-content incomplete-cache", "4 earlier-miss of 3"},
		"changed-dockerignore":     {"7 unknown ignore-patterns source-content incomplete-cache"},
		"git-context-dockerignore": {"7 unknown remote-source incomplete-cache"},
		"two-platforms":            {"linux/amd64", "linux/arm64", "6" + content, "7 earlier-miss of 6"},
		"changed-copy-file":        {"5" + content, "6 earlier-miss of 5"},
		"added-copy":               {"5" + content, "6 earlier-miss of 5", "7 earlier-miss of 5 added@7"},
		"registry-cache":           {"5" + content, "6 earlier-miss of 5"},
		"one-failed-cache-import":  {"5" + content, "6 earlier-miss of 5"},
		"overwritten-cache":        {"5" + content, "6 earlier-miss of 5"},
		"subdirectory-context":     {"5" + content, "6 earlier-miss of 5"},
		"named-context":            {"5" + content, "6 earlier-miss of 5"},
		"wildcard-copy":            {"5" + content, "6 earlier-miss of 5"},
		"multi-stage":              {"3" + content, "4 earlier-miss of 3", "5 earlier-miss of 3", "10 earlier-miss of 3"},
		"bind-mount":               {"4" + content, "5 earlier-miss of 4"},
		"cache-mount-from":         {"4" + content, "5 earlier-miss of 4"},
		"rerun-stage":              {"2 incomplete-cache", "3 earlier-miss of 2", "4 earlier-miss of 2", "7 earlier-miss of 2 added@7"},
		"scratch-image":            {},
	}
}

func TestReportLab(t *testing.T) {
	dirs, err := filepath.Glob(filepath.Join("..", "..", "testdata", "buildkit-*", "*"))
	if err != nil {
		t.Fatal(err)
	}
	want := labMisses()
	checked := map[string]bool{}
	for _, dir := range dirs {
		scenario := filepath.Base(dir)
		checked[scenario] = true
		t.Run(filepath.Base(filepath.Dir(dir))+"/"+scenario, func(t *testing.T) {
			base := labSnapshot(t, filepath.Join(dir, "base.dockerbuild"))
			pr := labSnapshot(t, filepath.Join(dir, "pr.dockerbuild"))
			r := Report(base, pr, compare.Builds(base, pr))
			if p := problem(r, defaultLimits()); p != "" {
				t.Error(p)
			}
			if r.Status != report.StatusCompared || len(r.NotCompared) > 0 {
				t.Errorf("status = %q, not compared = %v", r.Status, r.NotCompared)
			}
			got := []string{}
			hits := 0
			for i := range r.Platforms {
				if len(r.Platforms) > 1 {
					got = append(got, r.Platforms[i].Platform)
				}
				got = append(got, summaries(&r.Platforms[i])...)
				hits += r.Platforms[i].Hits
				for _, m := range r.Platforms[i].Misses {
					if m.Millis <= 0 {
						t.Errorf("line %d took %d ms, want more than 0", m.Step.Lines.Start, m.Millis)
					}
				}
			}
			misses, ok := want[scenario]
			if !ok {
				t.Fatalf("no expected misses for this scenario, got %q", got)
			}
			if !slices.Equal(got, misses) {
				t.Errorf("misses =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(misses, "\n"))
			}
			state := report.CacheUsed
			switch scenario {
			case "no-cache-import":
				state = report.CacheNoImport
			case "failed-cache-import":
				state = report.CacheAllFailed
			case "changed-base-image":
				state = report.CacheNotUsed
			}
			if r.Cache.State != state || (hits > 0) != (state == report.CacheUsed) {
				t.Errorf("cache state = %q with %d hits, want %q", r.Cache.State, hits, state)
			}
			if imported := scenario != "no-cache-import"; imported != (r.Cache.ImportMillis > 0) {
				t.Errorf("import time = %d ms", r.Cache.ImportMillis)
			}
		})
	}
	for scenario := range want {
		if !checked[scenario] {
			t.Errorf("scenario %q has no records", scenario)
		}
	}
}
