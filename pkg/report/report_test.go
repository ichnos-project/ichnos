package report

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"testing"

	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// TestReportJSON and TestEnumValues fail when the JSON form changes, which needs
// a new SchemaVersion once a release has written reports, and an update to
// docs/report.md.
func TestReportJSON(t *testing.T) {
	from := Step{Text: "FROM alpine", Lines: snapshot.Lines{Start: 1, End: 1}}
	run := Step{Text: "RUN make", Lines: snapshot.Lines{Start: 2, End: 3}}
	r := Report{
		SchemaVersion: SchemaVersion,
		Status:        StatusCompared, BaseProvenance: snapshot.ProvenanceRead, PRProvenance: snapshot.ProvenanceMissing,
		GitDiff: GitDiffCompared,
		Cache: Cache{
			State: CacheUsed, Imports: []CacheImport{{Type: snapshot.CacheGHA}}, FailedImports: 1,
			NoCache: true, NoCacheStages: []string{"builder"}, ImportMillis: 5, ExportMillis: 6,
		},
		Platforms: []Platform{{
			Platform: "linux/amd64",
			Hits:     2,
			Misses: []Miss{
				{
					Step: run, Cause: CauseInputChanged, Follows: -1, Millis: 7, OmittedChanges: 3, Possible: []Possible{},
					Changes: []Change{{Kind: ChangeBaseImage, Step: from}, {Kind: ChangeEnvironment, Name: "MODE", Step: run}},
				},
				{Step: run, Cause: CauseUnknown, Follows: -1, Changes: []Change{}, Possible: []Possible{PossibleSourceContent}},
			},
		}},
		NotCompared: []NotCompared{{Platform: "linux/arm64", Reason: ReasonOnlyInBase}},
	}
	const (
		fromJSON = `{"text":"FROM alpine","lines":{"start":1,"end":1}}`
		runJSON  = `{"text":"RUN make","lines":{"start":2,"end":3}}`
		want     = `{"schemaVersion":1,"status":"compared","baseProvenance":"read","prProvenance":"missing","gitDiff":"compared",` +
			`"cache":{"state":"used","imports":[{"type":"gha"}],"failedImports":1,"noCache":true,"noCacheStages":["builder"],"importMillis":5,"exportMillis":6},` +
			`"platforms":[{"platform":"linux/amd64","hits":2,"misses":[` +
			`{"step":` + runJSON + `,"cause":"input-changed","follows":-1,"changes":[{"kind":"base-image","step":` + fromJSON + `},{"kind":"environment","name":"MODE","step":` + runJSON + `}],"omittedChanges":3,"possible":[],"millis":7},` +
			`{"step":` + runJSON + `,"cause":"unknown","follows":-1,"changes":[],"omittedChanges":0,"possible":["source-content"],"millis":0}]}],` +
			`"notCompared":[{"platform":"linux/arm64","reason":"only-in-base"}]}`
	)
	got, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("Marshal(report) =\n%s\nwant\n%s", got, want)
	}
}

func TestEnumValues(t *testing.T) {
	want := map[string][]string{
		"Status":     {"compared", "base-no-steps", "pr-no-steps", "fingerprint-versions-differ", "no-common-platform"},
		"Reason":     {"only-in-base", "only-in-pr", "name-withheld"},
		"CacheState": {"used", "no-import", "all-imports-failed", "not-used"},
		"GitDiff": {
			"compared", "not-requested", "base-no-commit", "pr-no-commit", "base-dirty", "pr-dirty", "base-not-found", "pr-not-found", "too-large",
		},
		"Cause": {
			"input-changed", "earlier-miss", "no-cache", "evicted", "no-cache-import", "cache-import-failed",
			"cache-not-used", "incomplete-cache", "unknown",
		},
		"ChangeKind": {"instruction", "added", "removed", "moved", "base-image", "environment", "remote-source", "file", "other-field"},
		"Possible": {
			"source-content", "generated-file", "ignore-patterns", "remote-source", "no-cache", "no-cache-filter", "withheld-input", "not-examined", "incomplete-cache",
		},
	}
	got := enumValues(t, "report.go")
	if len(got) != len(want) {
		t.Errorf("report.go has %d enums, want %d", len(got), len(want))
	}
	for name, values := range want {
		if !slices.Equal(got[name], values) {
			t.Errorf("values of %s = %q, want %q", name, got[name], values)
		}
	}
}

// enumValues reads the string constants of each named type from a Go file, so
// that a new constant cannot be left out of the test.
func enumValues(t *testing.T, path string) map[string][]string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	values := map[string][]string{}
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok || spec.Type == nil {
			return true
		}
		name, ok := spec.Type.(*ast.Ident)
		if !ok {
			return true
		}
		for _, v := range spec.Values {
			lit, ok := v.(*ast.BasicLit)
			if !ok {
				t.Fatalf("a constant of type %s is not a literal", name.Name)
			}
			value, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}
			values[name.Name] = append(values[name.Name], value)
		}
		return true
	})
	return values
}
