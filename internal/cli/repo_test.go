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
	for format, w := range map[string]*bytes.Buffer{"markdown": &md, "json": &out} {
		if stderr, err := execute(t, w, "compare", "--repo", repo, "-f", format, base, pr); err != nil || stderr != "" {
			t.Fatalf("compare --repo -f %s error = %v, stderr %q", format, err, stderr)
		}
	}
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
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
