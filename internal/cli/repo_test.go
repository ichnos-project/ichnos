package cli

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ichnos-project/ichnos/internal/collect"
	"github.com/ichnos-project/ichnos/pkg/report"
	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// TestMain drops the variables that Git sets for a hook, because the Git commands
// of these tests would then change the repository that the hook runs in.
func TestMain(m *testing.M) {
	for _, v := range os.Environ() {
		if name, _, _ := strings.Cut(v, "="); strings.HasPrefix(name, "GIT_") {
			if err := os.Unsetenv(name); err != nil {
				os.Exit(1)
			}
		}
	}
	os.Exit(m.Run())
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git")
	cmd.Args, cmd.Dir = append(cmd.Args, args...), dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=ichnos-fake", "GIT_AUTHOR_EMAIL=ichnos-fake@example.invalid", "GIT_AUTHOR_DATE=2026-01-01T00:00:00Z",
		"GIT_COMMITTER_NAME=ichnos-fake", "GIT_COMMITTER_EMAIL=ichnos-fake@example.invalid", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %q error = %v:\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// twoCommits makes a repository in which the file name differs between two
// commits, and returns its directory and the commits.
func twoCommits(t *testing.T, name string) (dir, base, pr string) {
	t.Helper()
	dir = t.TempDir()
	git(t, dir, "init", "-q")
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	commit := func(text string) string {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "add", ".")
		git(t, dir, "commit", "-q", "-m", "test")
		return git(t, dir, "rev-parse", "HEAD")
	}
	return dir, commit("one\n"), commit("two\n")
}

func compareWithRepo(t *testing.T, scenario, repo string) (r report.Report, markdown string) {
	t.Helper()
	base, pr := labPair(scenario)
	var md, out bytes.Buffer
	stderrs := map[string]string{}
	for format, w := range map[string]*bytes.Buffer{"markdown": &md, "json": &out} {
		var err error
		if stderrs[format], err = execute(t, w, "compare", "--repo", repo, "-f", format, base, pr); err != nil {
			t.Fatalf("compare --repo -f %s error = %v", format, err)
		}
	}
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	missing := r.GitDiff == report.GitDiffBaseNotFound || r.GitDiff == report.GitDiffPRNotFound
	for format, stderr := range stderrs {
		if (stderr != "") != missing {
			t.Errorf("compare --repo -f %s with gitDiff %q wrote %q to stderr", format, r.GitDiff, stderr)
		}
	}
	return r, md.String()
}

// TestCompareRepo names the changed file of recorded builds. A commit in a record
// was signed, so the test cannot make it again, and gives the snapshots its own.
func TestCompareRepo(t *testing.T) {
	for _, tt := range []struct {
		scenario, changed string
		cause             report.Cause
	}{
		{"subdirectory-context", "services/api/app.txt", report.CauseInputChanged},
		{"named-context", "assets/shared.txt", report.CauseInputChanged},
		{"subdirectory-context", "app.txt", report.CauseUnknown},
		{"subdirectory-context", "services/api/extra.txt", report.CauseUnknown},
	} {
		dir, baseCommit, prCommit := twoCommits(t, tt.changed)
		basePath, prPath := labPair(tt.scenario)
		base, baseErr := readBuild(t.Context(), basePath)
		pr, prErr := readBuild(t.Context(), prPath)
		if err := errors.Join(baseErr, prErr); err != nil {
			t.Fatal(err)
		}
		base.snapshot.Commit, pr.snapshot.Commit = baseCommit, prCommit
		r, err := compareBuilds(t.Context(), base, pr, repoDir(dir))
		if err != nil {
			t.Fatal(err)
		}
		m := r.Platforms[0].Misses[0]
		if r.GitDiff != report.GitDiffCompared || m.Cause != tt.cause {
			t.Errorf("%s with %s changed: gitDiff %q, miss %+v, want cause %q", tt.scenario, tt.changed, r.GitDiff, m, tt.cause)
		}
		named := slices.ContainsFunc(m.Changes, func(c report.Change) bool { return c.Kind == report.ChangeFile && c.Name == tt.changed })
		if named != (tt.cause == report.CauseInputChanged) {
			t.Errorf("%s with %s changed: changes %+v", tt.scenario, tt.changed, m.Changes)
		}
	}
}

// TestCompareRepoHidesACredential checks that a file name does not show a
// credential that only one of the two records holds.
func TestCompareRepoHidesACredential(t *testing.T) {
	read := func(path string) build {
		t.Helper()
		b, err := readBuild(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	basePath, prPath := labPair("subdirectory-context")
	withArg, _ := labPair("changed-build-arg")
	const planted = "ichnos-fake-one"
	holds := read(writeRecord(t, plant(t, withArg, "MODE", "PASS"))).record

	dir, baseCommit, prCommit := twoCommits(t, "services/api/"+planted+".txt")
	for _, side := range []string{"neither", "base", "pr"} {
		base, pr := read(basePath), read(prPath)
		base.snapshot.Commit, pr.snapshot.Commit = baseCommit, prCommit
		for _, s := range []*snapshot.Snapshot{base.snapshot, pr.snapshot} {
			for i := range s.Platforms[0].Steps {
				if step := &s.Platforms[0].Steps[i]; step.Text == "COPY app.txt ." {
					step.Sources[0].Path = "."
				}
			}
		}
		switch side {
		case "base":
			base.record = holds
		case "pr":
			pr.record = holds
		}
		r, err := compareBuilds(t.Context(), base, pr, repoDir(dir))
		if err != nil {
			t.Fatal(err)
		}
		changes := r.Platforms[0].Misses[0].Changes
		if len(changes) != 1 || strings.Contains(changes[0].Name, planted) != (side == "neither") {
			t.Errorf("with the credential in the record of %s: changes %+v", side, changes)
		}
	}
}

func TestCompareRepoWithoutDiff(t *testing.T) {
	empty := t.TempDir()
	git(t, empty, "init", "-q")
	for _, tt := range []struct {
		scenario, repo string
		want           report.GitDiff
	}{
		{"changed-copy-file", empty, report.GitDiffBaseNoCommit},
		{"subdirectory-context", empty, report.GitDiffBaseNotFound},
	} {
		r, markdown := compareWithRepo(t, tt.scenario, tt.repo)
		if r.GitDiff != tt.want || r.Platforms[0].Misses[0].Cause != report.CauseUnknown {
			t.Errorf("%s: compare --repo gave gitDiff %q and %+v, want %q and an unknown cause", tt.scenario, r.GitDiff, r.Platforms[0].Misses[0], tt.want)
		}
		if !strings.Contains(markdown, "Changed files") {
			t.Errorf("%s: the Markdown report does not say why it names no file:\n%s", tt.scenario, markdown)
		}
	}
}

// TestCompareRepoFetchCommand compares builds whose commits the repository does
// not have, and follows the command that Ichnos gives.
func TestCompareRepoFetchCommand(t *testing.T) {
	origin, baseCommit, prCommit := twoCommits(t, "services/api/app.txt")
	git(t, origin, "config", "uploadpack.allowAnySHA1InWant", "true")
	basePath, prPath := labPair("subdirectory-context")
	commitOf := func(path string) string {
		t.Helper()
		b, err := readBuild(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		return b.snapshot.Commit
	}
	basePath = writeRecord(t, plant(t, basePath, commitOf(basePath), baseCommit))
	prPath = writeRecord(t, plant(t, prPath, commitOf(prPath), prCommit))

	for _, tt := range []struct {
		name    string
		has     []string
		fetches []string
	}{
		{"neither commit", nil, []string{baseCommit, prCommit}},
		{"only the base build's commit", []string{baseCommit}, []string{prCommit}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clone := t.TempDir()
			git(t, clone, "init", "-q")
			git(t, clone, "remote", "add", "origin", origin)
			if tt.has != nil {
				git(t, clone, append([]string{"fetch", "-q", "--depth=1", "origin"}, tt.has...)...)
			}
			for _, format := range []string{"markdown", "json"} {
				var out bytes.Buffer
				stderr, err := execute(t, &out, "compare", "-f", format, "--repo", clone, basePath, prPath)
				want := "\n  git fetch origin " + strings.Join(tt.fetches, " ") + "\n"
				if err != nil || !strings.HasSuffix(stderr, want) {
					t.Fatalf("compare --repo error = %v, stderr %q, want the command %q", err, stderr, want)
				}
				if strings.Contains(out.String(), "git fetch") {
					t.Errorf("the %s report holds the command:\n%s", format, &out)
				}
			}
			git(t, clone, append([]string{"fetch", "-q", "origin"}, tt.fetches...)...)
			var out bytes.Buffer
			stderr, err := execute(t, &out, "compare", "--repo", clone, basePath, prPath)
			if err != nil || stderr != "" || !strings.Contains(out.String(), "`services/api/app.txt`") {
				t.Errorf("after the fetch, compare --repo error = %v, stderr %q, and the report\n%s", err, stderr, &out)
			}
		})
	}
}

func TestFetchCommand(t *testing.T) {
	for _, tt := range []struct {
		status   report.Status
		diff     report.GitDiff
		base, pr string
		want     string
	}{
		{report.StatusCompared, report.GitDiffPRNotFound, "a", "b", "git fetch origin b"},
		{report.StatusCompared, report.GitDiffBaseNotFound, "a", "b", "git fetch origin a b"},
		{report.StatusCompared, report.GitDiffBaseNotFound, "a", "a", "git fetch origin a"},
		{report.StatusCompared, report.GitDiffCompared, "a", "b", ""},
		{report.StatusCompared, report.GitDiffBaseDirty, "a", "b", ""},
		{report.StatusNoCommonPlatform, report.GitDiffBaseNotFound, "a", "b", ""},
		{report.StatusNoCommonPlatform, report.GitDiffPRNotFound, "a", "b", ""},
	} {
		r := &report.Report{Status: tt.status, GitDiff: tt.diff}
		if got := fetchCommand(&snapshot.Snapshot{Commit: tt.base}, &snapshot.Snapshot{Commit: tt.pr}, r); got != tt.want {
			t.Errorf("fetchCommand(%q, %q) with %q and %q = %q, want %q", tt.base, tt.pr, tt.status, tt.diff, got, tt.want)
		}
	}
}

// TestCompareRepoHostileCommit checks that only a commit of a record can reach the
// command that a user is told to run.
func TestCompareRepoHostileCommit(t *testing.T) {
	base, pr := labPair("subdirectory-context")
	b, err := readBuild(t.Context(), pr)
	if err != nil {
		t.Fatal(err)
	}
	empty := t.TempDir()
	git(t, empty, "init", "-q")
	for _, planted := range []string{
		"--upload-pack=ichnos-fake", b.snapshot.Commit + ";ichnos-fake", b.snapshot.Commit + "\\nichnos-fake", "\\u001b[2Jichnos-fake",
	} {
		hostile := writeRecord(t, plant(t, pr, `"vcs:revision": "`+b.snapshot.Commit, `"vcs:revision": "`+planted))
		var out bytes.Buffer
		stderr, err := execute(t, &out, "compare", "-f", "json", "--repo", empty, base, hostile)
		if err != nil || stderr != "" || !strings.Contains(out.String(), string(report.GitDiffPRNoCommit)) {
			t.Errorf("a commit of %q: error = %v, stderr %q, want none and gitDiff %q", planted, err, stderr, report.GitDiffPRNoCommit)
		}
	}
}

func TestCompareRepoErrors(t *testing.T) {
	base, pr := labPair("subdirectory-context")
	for _, tt := range []struct {
		name, repo string
		code       ExitCode
	}{
		{"not a repository", t.TempDir(), ExitNoInput},
		{"no such directory", filepath.Join(t.TempDir(), "none"), ExitNoInput},
		{"empty", "", ExitUsage},
	} {
		var out bytes.Buffer
		_, err := execute(t, &out, "compare", "--repo", tt.repo, base, pr)
		var exit *ExitError
		if exitCode(err) != tt.code || !errors.As(err, &exit) || exit.Hint == "" || out.Len() != 0 {
			t.Errorf("%s: compare --repo error = %v, code %d, stdout %q, want code %d, a hint and no output", tt.name, err, exitCode(err), &out, tt.code)
		}
	}
}

// TestCompareRepoTooManyCredentials checks two records that are each within the
// limit on known credentials, and together over it.
func TestCompareRepoTooManyCredentials(t *testing.T) {
	path, _ := labPair("changed-build-arg")
	dir, baseCommit, prCommit := twoCommits(t, "app.txt")
	read := func(fill, commit string) build {
		t.Helper()
		planted := `"build-arg:TOKEN": "` + strings.Repeat(fill, 600_000) + `"`
		b, err := readBuild(t.Context(), writeRecord(t, plant(t, path, `"build-arg:MODE": "ichnos-fake-one"`, planted)))
		if err != nil {
			t.Fatal(err)
		}
		b.snapshot.Commit = commit
		return b
	}
	base, pr := read("a", baseCommit), read("b", prCommit)
	if _, err := compareBuilds(t.Context(), base, pr, ""); err != nil {
		t.Errorf("compareBuilds() without a repository error = %v", err)
	}
	_, err := compareBuilds(t.Context(), base, pr, repoDir(dir))
	var exit *ExitError
	if _, tooLarge := errors.AsType[*collect.LimitError](err); !tooLarge || !errors.As(err, &exit) || exit.Code != ExitNoInput || exit.Hint == "" {
		t.Errorf("compareBuilds() error = %v, code %d, want a LimitError with code %d and a hint", err, exitCode(err), ExitNoInput)
	}
	if err := redactorError(errors.ErrUnsupported); exitCode(err) != ExitInternal {
		t.Errorf("redactorError() of another error has code %d, want %d", exitCode(err), ExitInternal)
	}
}

func TestGitDiffState(t *testing.T) {
	const a, b = "c421f1985a0d1a90635f30ce4c1e4fb40e4dd682", "df6a8a8b5dd04bddbe9d76e067ef891cdc293ac8"
	for _, tt := range []struct {
		base, pr           string
		baseDirty, prDirty bool
		want               report.GitDiff
	}{
		{a, b, false, false, ""},
		{"", b, false, false, report.GitDiffBaseNoCommit},
		{a, "", false, false, report.GitDiffPRNoCommit},
		{"", "", false, false, report.GitDiffBaseNoCommit},
		{a, b, true, false, report.GitDiffBaseDirty},
		{a, b, false, true, report.GitDiffPRDirty},
		{a, b, true, true, report.GitDiffBaseDirty},
	} {
		base, pr := snapshotAt(tt.base, tt.baseDirty), snapshotAt(tt.pr, tt.prDirty)
		if got := noDiff(base, pr); got != tt.want {
			t.Errorf("noDiff(%q dirty %t, %q dirty %t) = %q, want %q", tt.base, tt.baseDirty, tt.pr, tt.prDirty, got, tt.want)
		}
	}
}

func snapshotAt(commit string, dirty bool) *snapshot.Snapshot {
	return &snapshot.Snapshot{Commit: commit, Dirty: dirty}
}
