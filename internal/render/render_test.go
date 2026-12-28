package render

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ichnos-project/ichnos/pkg/report"
	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// goldenEnv names the environment variable that rewrites the golden files
// instead of comparing with them. The linters allow no flag outside
// internal/cli.
const goldenEnv = "ICHNOS_UPDATE_GOLDEN"

func line(n int, text string) report.Step {
	return report.Step{Text: text, Lines: snapshot.Lines{Start: n, End: n}}
}

func miss(s report.Step, cause report.Cause, millis int64) report.Miss {
	return report.Miss{Step: s, Cause: cause, Follows: -1, Changes: []report.Change{}, Possible: []report.Possible{}, Millis: millis}
}

func changed(m report.Miss, changes ...report.Change) report.Miss {
	m.Changes = changes
	return m
}

func possible(m report.Miss, causes ...report.Possible) report.Miss {
	m.Possible = causes
	return m
}

func omitted(m report.Miss, n int) report.Miss {
	m.OmittedChanges = n
	return m
}

func follows(m report.Miss, i int) report.Miss {
	m.Follows = i
	return m
}

func platformOf(name string, hits int, misses ...report.Miss) report.Platform {
	return report.Platform{Platform: name, Hits: hits, Misses: append([]report.Miss{}, misses...)}
}

func compared(platforms ...report.Platform) *report.Report {
	return &report.Report{
		SchemaVersion: report.SchemaVersion, Status: report.StatusCompared,
		BaseProvenance: snapshot.ProvenanceRead, PRProvenance: snapshot.ProvenanceRead, GitDiff: report.GitDiffNotRequested,
		Cache:     report.Cache{State: report.CacheUsed, Imports: imports(snapshot.CacheGHA), NoCacheStages: []string{}},
		Platforms: platforms, NotCompared: []report.NotCompared{},
	}
}

func imports(types ...snapshot.CacheType) []report.CacheImport {
	var out []report.CacheImport
	for _, t := range types {
		out = append(out, report.CacheImport{Type: t})
	}
	return out
}

func notCompared(status report.Status, base, pr snapshot.ProvenanceState) *report.Report {
	r := compared()
	r.Status, r.BaseProvenance, r.PRProvenance, r.Platforms = status, base, pr, []report.Platform{}
	return r
}

func withCache(r *report.Report, c report.Cache) *report.Report {
	r.Cache = c
	return r
}

// goldenReports has one report for each cause, change, possible cause and
// status, and for what is shown around them.
func goldenReports() map[string]*report.Report {
	const amd64 = "linux/amd64"
	from, deps := line(1, "FROM golang:1.27"), line(3, "COPY go.mod go.sum ./")
	src, build := line(5, "COPY . ."), line(6, "RUN go build ./...")

	one := func(m report.Miss) *report.Report { return compared(platformOf(amd64, 3, m)) }
	change := func(kind report.ChangeKind, name string, s report.Step) *report.Report {
		return one(changed(miss(build, report.CauseInputChanged, 41_300), report.Change{Kind: kind, Name: name, Step: s}))
	}
	noImport := report.Cache{State: report.CacheNoImport, Imports: []report.CacheImport{}, NoCacheStages: []string{}}
	allFailed := report.Cache{
		State: report.CacheAllFailed, Imports: imports(snapshot.CacheGHA, snapshot.CacheRegistry),
		FailedImports: 2, NoCacheStages: []string{}, ImportMillis: 850,
	}
	filtered := report.Cache{State: report.CacheUsed, Imports: []report.CacheImport{}, NoCacheStages: []string{"builder", "test"}}

	reports := map[string]*report.Report{
		"no-misses":                compared(platformOf(amd64, 9)),
		"no-hits-or-misses":        compared(platformOf(amd64, 0)),
		"status-unknown-value":     notCompared("later-status", snapshot.ProvenanceRead, snapshot.ProvenanceRead),
		"status-base-no-steps":     notCompared(report.StatusBaseNoSteps, snapshot.ProvenanceMissing, snapshot.ProvenanceRead),
		"status-pr-no-steps":       notCompared(report.StatusPRNoSteps, snapshot.ProvenanceRead, snapshot.ProvenanceUnsupported),
		"status-both-no-steps":     notCompared(report.StatusBaseNoSteps, snapshot.ProvenanceNoSteps, snapshot.ProvenanceMissing),
		"status-no-steps-no-state": notCompared(report.StatusPRNoSteps, snapshot.ProvenanceRead, snapshot.ProvenanceRead),
		"status-fingerprints":      notCompared(report.StatusFingerprintVersions, snapshot.ProvenanceRead, snapshot.ProvenanceRead),
		"compared-no-platforms":    compared(),

		"cause-no-cache":  withCache(one(miss(deps, report.CauseNoCache, 900)), report.Cache{State: report.CacheNoImport, Imports: []report.CacheImport{}, NoCache: true, NoCacheStages: []string{}}),
		"cause-evicted":   one(miss(build, report.CauseEvicted, 41_300)),
		"cause-no-import": withCache(compared(platformOf(amd64, 0, miss(deps, report.CauseNoCacheImport, 900))), noImport),
		"cause-import-failed": withCache(compared(platformOf(amd64, 0, miss(deps, report.CauseCacheImportFailed, 900))),
			allFailed),
		"cause-cache-not-used":   compared(platformOf(amd64, 0, miss(deps, report.CauseCacheNotUsed, 900))),
		"cause-incomplete-cache": one(miss(build, report.CauseIncompleteCache, 41_300)),
		"cause-incomplete-cache-no-import": withCache(one(miss(build, report.CauseIncompleteCache, 41_300)),
			report.Cache{State: report.CacheUsed, Imports: []report.CacheImport{}, NoCacheStages: []string{}}),
		"cause-earlier-miss-without-one": compared(platformOf(amd64, 3,
			follows(miss(build, report.CauseEarlierMiss, 0), 7))),
		"cause-unknown-value": one(miss(build, "later-cause", 0)),

		"change-instruction":    change(report.ChangeInstruction, "", build),
		"change-added":          change(report.ChangeAdded, "", build),
		"change-removed":        change(report.ChangeRemoved, "", line(4, "RUN go vet ./...")),
		"change-moved":          change(report.ChangeMoved, "", build),
		"change-base-image":     change(report.ChangeBaseImage, "", from),
		"change-environment":    change(report.ChangeEnvironment, "BUILD_ID", build),
		"change-remote-source":  change(report.ChangeRemoteSource, "", line(4, "ADD https://example.com/tool.tgz /opt/")),
		"change-file":           change(report.ChangeFile, "src/main.go", src),
		"change-other-field":    change(report.ChangeOther, "", build),
		"change-unknown-value":  change("later-change", "", build),
		"change-none":           one(miss(build, report.CauseInputChanged, 0)),
		"changes-more-than-one": one(changed(miss(build, report.CauseInputChanged, 0), manyChanges(build, 7)...)),

		"unknown-generated-file": one(possible(miss(src, report.CauseUnknown, 120), report.PossibleGeneratedFile, report.PossibleIncompleteCache)),
		"unknown-source-content": one(possible(miss(src, report.CauseUnknown, 120), report.PossibleSourceContent, report.PossibleIncompleteCache)),
		"unknown-incomplete-cache-no-import": withCache(one(possible(miss(src, report.CauseUnknown, 120), report.PossibleIncompleteCache)),
			report.Cache{State: report.CacheUsed, Imports: []report.CacheImport{}, NoCacheStages: []string{}}),
		"unknown-incomplete-cache-import-failed": withCache(compared(platformOf(amd64, 0, possible(miss(src, report.CauseUnknown, 120), report.PossibleIncompleteCache))), allFailed),
		"unknown-incomplete-cache-import-failed-with-hits": withCache(one(possible(miss(src, report.CauseUnknown, 120), report.PossibleIncompleteCache)),
			report.Cache{State: report.CacheUsed, Imports: imports(snapshot.CacheGHA), FailedImports: 1, NoCacheStages: []string{}}),
		"cause-incomplete-cache-no-cache": withCache(one(miss(line(2, "WORKDIR /a"), report.CauseIncompleteCache, 10)),
			report.Cache{State: report.CacheUsed, Imports: imports(snapshot.CacheGHA), NoCache: true, NoCacheStages: []string{}}),
		"unknown-no-cache": withCache(compared(platformOf(amd64, 0, possible(miss(from, report.CauseUnknown, 120), report.PossibleNoCache, report.PossibleIncompleteCache))),
			report.Cache{State: report.CacheNotUsed, Imports: imports(snapshot.CacheGHA), NoCache: true, NoCacheStages: []string{}}),
		"unknown-incomplete-cache-not-used": withCache(compared(platformOf(amd64, 0, possible(miss(src, report.CauseUnknown, 120), report.PossibleIncompleteCache))),
			report.Cache{State: report.CacheNotUsed, Imports: imports(snapshot.CacheGHA), NoCacheStages: []string{}}),
		"unknown-ignore-patterns": one(possible(miss(src, report.CauseUnknown, 120), report.PossibleIgnorePatterns)),
		"unknown-remote-source":   one(possible(miss(src, report.CauseUnknown, 120), report.PossibleRemoteSource)),
		"unknown-no-cache-filter": withCache(one(possible(miss(src, report.CauseUnknown, 120), report.PossibleNoCacheFilter)), filtered),
		"unknown-filter-no-names": one(possible(miss(src, report.CauseUnknown, 120), report.PossibleNoCacheFilter)),
		"unknown-withheld-input":  one(possible(miss(src, report.CauseUnknown, 120), report.PossibleWithheldInput)),
		"unknown-with-changes": one(changed(possible(miss(src, report.CauseUnknown, 120), report.PossibleRemoteSource, report.PossibleIncompleteCache),
			report.Change{Kind: report.ChangeOther, Step: src})),
		"unknown-with-many-changes": one(changed(possible(miss(src, report.CauseUnknown, 120), report.PossibleSourceContent), manyChanges(src, 7)...)),
		"unknown-only-changes":      one(changed(miss(src, report.CauseUnknown, 120), report.Change{Kind: report.ChangeInstruction, Step: src})),
		"unknown-changes-later-miss": compared(platformOf(amd64, 3, miss(deps, report.CauseEvicted, 0),
			changed(possible(miss(src, report.CauseUnknown, 120), report.PossibleSourceContent), report.Change{Kind: report.ChangeOther, Step: src}))),
		"text-already-shortened": one(changed(miss(line(6, "RUN "+strings.Repeat("a", 300)+"\u2026"), report.CauseInputChanged, 0),
			report.Change{Kind: report.ChangeEnvironment, Name: strings.Repeat("N", 40) + "\u2026", Step: line(4, "ENV N="+strings.Repeat("b", maxSpanBytes-6)+"\u2026")})),
		"unknown-not-examined": one(omitted(changed(possible(miss(src, report.CauseUnknown, 120), report.PossibleNotExamined),
			report.Change{Kind: report.ChangeOther, Step: src}), 12)),
		"changes-omitted":           one(omitted(changed(miss(build, report.CauseInputChanged, 0), manyChanges(build, 7)...), 3)),
		"changes-omitted-after-one": one(omitted(changed(miss(build, report.CauseInputChanged, 0), manyChanges(build, 1)...), 3)),
		"changes-not-examined":      one(possible(changed(miss(build, report.CauseInputChanged, 0), manyChanges(build, 1)...), report.PossibleNotExamined)),
		"unknown-none-left":         one(miss(src, report.CauseUnknown, 120)),
		"unknown-unknown-value":     one(possible(miss(src, report.CauseUnknown, 120), "later-possible")),
	}

	noCommon := notCompared(report.StatusNoCommonPlatform, snapshot.ProvenanceRead, snapshot.ProvenanceRead)
	noCommon.NotCompared = []report.NotCompared{{Platform: amd64, Reason: report.ReasonOnlyInPR}, {Platform: "linux/arm64", Reason: report.ReasonOnlyInBase}}
	reports["status-no-common-platform"] = noCommon

	withheld := notCompared(report.StatusNoCommonPlatform, snapshot.ProvenanceRead, snapshot.ProvenanceRead)
	withheld.NotCompared = []report.NotCompared{{Platform: "linux/***", Reason: report.ReasonNameWithheld}, {Platform: amd64, Reason: report.ReasonNameWithheld}}
	reports["status-no-common-platform-withheld"] = withheld

	everyReason := compared(platformOf(amd64, 9))
	everyReason.NotCompared = []report.NotCompared{
		{Platform: "linux/***", Reason: report.ReasonNameWithheld},
		{Platform: "linux/386", Reason: report.ReasonOnlyInBase},
		{Platform: "linux/arm64", Reason: report.ReasonOnlyInPR},
		{Platform: "linux/ppc64le", Reason: "later-reason"},
		{Platform: "linux/s390x", Reason: report.ReasonOnlyInBase},
	}
	reports["platforms-not-compared"] = everyReason

	for _, d := range []report.GitDiff{
		report.GitDiffCompared, report.GitDiffBaseNoCommit, report.GitDiffPRNoCommit, report.GitDiffBaseDirty, report.GitDiffPRDirty,
		report.GitDiffBaseNotFound, report.GitDiffPRNotFound, report.GitDiffTooLarge, "later-value",
	} {
		r := one(possible(miss(src, report.CauseUnknown, 120), report.PossibleSourceContent, report.PossibleIncompleteCache))
		r.GitDiff = d
		reports["git-diff-"+string(d)] = r
	}

	full := compared(
		platformOf(amd64, 2,
			possible(miss(src, report.CauseUnknown, 120), report.PossibleSourceContent, report.PossibleIncompleteCache),
			follows(changed(miss(build, report.CauseEarlierMiss, 80_000), report.Change{Kind: report.ChangeEnvironment, Name: "MODE", Step: build}), 0),
			follows(miss(line(7, "RUN go test ./..."), report.CauseEarlierMiss, 3_700_000), 0),
			changed(miss(report.Step{Text: "RUN apk add curl && rm -rf /tmp", Lines: snapshot.Lines{Start: 10, End: 12}}, report.CauseInputChanged, 5_000),
				report.Change{Kind: report.ChangeBaseImage, Step: line(9, "FROM alpine")}),
			follows(miss(line(13, "RUN true"), report.CauseEarlierMiss, 0), 3),
		),
		platformOf("linux/arm64", 7),
	)
	full.NotCompared = []report.NotCompared{{Platform: "linux/s390x", Reason: report.ReasonOnlyInBase}}
	full.Cache.Imports = imports(snapshot.CacheGHA, snapshot.CacheRegistry)
	full.Cache.FailedImports, full.Cache.ImportMillis, full.Cache.ExportMillis = 1, 2_340, 61_000
	reports["several-platforms-and-misses"] = full
	return reports
}

func manyChanges(s report.Step, n int) []report.Change {
	var changes []report.Change
	for i := range n {
		changes = append(changes, report.Change{Kind: report.ChangeEnvironment, Name: string(rune('A' + i)), Step: s})
	}
	return changes
}

// TestGolden compares the Markdown of each report with a file of its own, and
// the JSON of all of them with one file, each under the name of its report.
func TestGolden(t *testing.T) {
	reports := goldenReports()
	var js bytes.Buffer
	for _, name := range slices.Sorted(maps.Keys(reports)) {
		t.Run(name, func(t *testing.T) {
			var md bytes.Buffer
			if err := Markdown(t.Context(), &md, reports[name]); err != nil {
				t.Fatalf("Markdown() error = %v", err)
			}
			checkGolden(t, name+".md", md.Bytes())
		})
		fmt.Fprintf(&js, "== %s ==\n", name)
		if err := JSON(t.Context(), &js, reports[name]); err != nil {
			t.Fatalf("JSON() of %s error = %v", name, err)
		}
	}
	checkGolden(t, "json.txt", js.Bytes())
}

func checkGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", "golden", name)
	if os.Getenv(goldenEnv) == "1" {
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := fs.ReadFile(os.DirFS(filepath.Dir(path)), name)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("output differs from %s at %s. If the change is on purpose, run %s=1 go test ./internal/render and review the diff", path, firstDifference(got, want), goldenEnv)
	}
}

func firstDifference(got, want []byte) string {
	g, w := strings.Split(string(got), "\n"), strings.Split(string(want), "\n")
	i := 0
	for i < min(len(g), len(w)) && g[i] == w[i] {
		i++
	}
	return fmt.Sprintf("line %d: got %q, want %q", i+1, g[i:min(i+1, len(g))], w[i:min(i+1, len(w))])
}

func TestSameBytesEveryTime(t *testing.T) {
	first, again := goldenReports(), goldenReports()
	for name := range first {
		for format, write := range writers() {
			var a, b bytes.Buffer
			if err := errors.Join(write(t.Context(), &a, first[name]), write(t.Context(), &b, again[name])); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(a.Bytes(), b.Bytes()) {
				t.Errorf("%s of %s gave two outputs:\n%s\n%s", format, name, a.Bytes(), b.Bytes())
			}
		}
	}
}

func writers() map[string]func(context.Context, io.Writer, *report.Report) error {
	return map[string]func(context.Context, io.Writer, *report.Report) error{"JSON": JSON, "Markdown": Markdown}
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestWriteError(t *testing.T) {
	want := errors.New("disk full")
	for format, write := range writers() {
		if err := write(t.Context(), failingWriter{want}, compared()); !errors.Is(err, want) {
			t.Errorf("%s() error = %v, want %v", format, err, want)
		}
	}
}

func TestCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for format, write := range writers() {
		var b bytes.Buffer
		if err := write(ctx, &b, compared()); !errors.Is(err, context.Canceled) || b.Len() > 0 {
			t.Errorf("%s() wrote %d bytes with error %v, want none and %v", format, b.Len(), err, context.Canceled)
		}
	}
}

func TestJSONNilLists(t *testing.T) {
	var b bytes.Buffer
	r := &report.Report{Platforms: []report.Platform{{Misses: []report.Miss{{}}}, {}}}
	if err := JSON(t.Context(), &b, r); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b.Bytes(), []byte("null")) {
		t.Errorf("JSON() wrote null for a nil list:\n%s", b.Bytes())
	}
}

func TestJSONKeepsText(t *testing.T) {
	for text, want := range map[string]string{
		"RUN a && b > \"c\"\n`d` @e":                "RUN a && b > \"c\"\n`d` @e",
		"bad \xff byte":                             "bad \ufffd byte",
		"##[command]x ###[y] #[z] \\##[w] ##vso[v]": "##[command]x ###[y] #[z] \\##[w] ##vso[v]",
		hiddenText():                                hiddenText(),
	} {
		var b bytes.Buffer
		if err := JSON(t.Context(), &b, compared(platformOf("p", 0, miss(line(1, text), report.CauseNoCache, 0)))); err != nil {
			t.Fatalf("JSON() with text %q: error = %v", text, err)
		}
		if c, found := findHidden(strings.ReplaceAll(b.String(), "\n", "")); found {
			t.Errorf("JSON() with text %q wrote %U unescaped", text, c)
		}
		if strings.Contains(b.String(), "##") {
			t.Errorf("JSON() with text %q wrote a workflow command", text)
		}
		var back report.Report
		if err := json.Unmarshal(b.Bytes(), &back); err != nil {
			t.Fatal(err)
		}
		if got := back.Platforms[0].Misses[0].Step.Text; got != want {
			t.Errorf("JSON() kept text %q, want %q", got, want)
		}
	}
}

func FuzzJSON(f *testing.F) {
	for _, s := range []string{"RUN make", "##[error]x", `\u005b\##[`, "a\u202eb\x7f\u0085", "\U000e0041", "\xff", "\u115fa\u2800b\U000e0100"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		r := compared(platformOf(text, 1, changed(miss(line(1, text), report.CauseInputChanged, 1), report.Change{Kind: report.ChangeEnvironment, Name: text})))
		var b bytes.Buffer
		if err := JSON(t.Context(), &b, r); err != nil {
			t.Fatalf("JSON() error = %v", err)
		}
		if c, found := findHidden(strings.ReplaceAll(b.String(), "\n", "")); found || strings.Contains(b.String(), "##") {
			t.Errorf("JSON() with text %q wrote %U or a workflow command unescaped", text, c)
		}
		var back report.Report
		if err := json.Unmarshal(b.Bytes(), &back); err != nil {
			t.Fatal(err)
		}
		if got, want := back.Platforms[0].Misses[0].Step.Text, string([]rune(text)); got != want {
			t.Errorf("JSON() kept text %q, want %q", got, want)
		}
	})
}
