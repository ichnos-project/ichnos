package gitdiff

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ichnos-project/ichnos/internal/compare"
)

const missing = "1111111111111111111111111111111111111111"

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

// repo is a Git repository in a temporary directory.
type repo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T) repo {
	t.Helper()
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "test", "GIT_AUTHOR_EMAIL": "test@example.invalid",
		"GIT_COMMITTER_NAME": "test", "GIT_COMMITTER_EMAIL": "test@example.invalid",
	} {
		t.Setenv(k, v)
	}
	r := repo{t, t.TempDir()}
	r.git("init", "-q")
	return r
}

func (r repo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.CommandContext(r.t.Context(), "git")
	cmd.Args = append(cmd.Args, args...)
	cmd.Dir = r.dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %q error = %v:\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r repo) write(path, text string) {
	r.t.Helper()
	path = filepath.Join(r.dir, path)
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o750), os.WriteFile(path, []byte(text), 0o600)); err != nil {
		r.t.Fatal(err)
	}
}

func (r repo) commit() string {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-q", "--allow-empty", "-m", "test")
	return r.git("rev-parse", "HEAD")
}

func TestBetween(t *testing.T) {
	r := newRepo(t)
	entry := func(mode, object, path string) {
		t.Helper()
		r.git("update-index", "--add", "--cacheinfo", mode+","+object+","+path)
	}
	r.write("one", "one")
	r.write("two", "two")
	one, two := r.git("hash-object", "-w", "one"), r.git("hash-object", "-w", "two")
	snapshot := func(name string) string {
		t.Helper()
		commit := r.git("commit-tree", "-m", name, r.git("write-tree"))
		r.git("read-tree", "--empty")
		return commit
	}

	entry("100644", one, "app/same")
	entry("100644", one, "app/edited")
	entry("100644", one, "app/gone file")
	entry("100644", one, "app/tool")
	entry("100644", one, "app/to-link")
	entry("120000", one, "link")
	entry("160000", missing, "vendor/lib")
	base := snapshot("base")
	entry("100644", one, "app/same")
	entry("100644", two, "app/edited")
	entry("100755", one, "app/tool")
	entry("120000", one, "app/to-link")
	entry("100644", one, "app/new\nline")
	entry("120000", two, "link")
	entry("160000", strings.Repeat("2", 40), "vendor/lib")
	pr := snapshot("pr")

	want := []compare.File{
		{Path: "app/edited", Kind: compare.FileModified},
		{Path: "app/gone file", Kind: compare.FileRemoved},
		{Path: "app/new\nline", Kind: compare.FileAdded},
		{Path: "app/to-link", Kind: compare.FileModified, Symlink: true},
		{Path: "app/tool", Kind: compare.FileModified},
		{Path: "link", Kind: compare.FileModified, Symlink: true},
		{Path: "vendor/lib", Kind: compare.FileModified, Submodule: true},
	}
	r.write("sub/file", "")
	for _, dir := range []string{".", "sub"} {
		got, err := Between(t.Context(), filepath.Join(r.dir, dir), base, pr)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("Between() in %s = %+v, %v, want %+v", dir, got, err, want)
		}
	}
	if got, err := Between(t.Context(), r.dir, pr, pr); err != nil || len(got) != 0 {
		t.Errorf("Between() of one commit = %+v, %v, want no file", got, err)
	}
}

// TestBetweenIgnoresSettings checks that neither the repository's settings nor
// the environment make Git run a program, leave a file out or read another
// repository.
func TestBetweenIgnoresSettings(t *testing.T) {
	r := newRepo(t)
	r.write("a.txt", "one")
	base := r.commit()
	r.write("a.txt", "two")
	r.write(".gitattributes", "*.txt diff=evil filter=evil\n")
	pr := r.commit()
	ran := filepath.Join(t.TempDir(), "ran")
	for _, name := range []string{"core.fsmonitor", "diff.external", "diff.evil.command", "diff.evil.textconv", "core.pager", "pager.diff-tree"} {
		r.git("config", name, "touch '"+ran+"'; cat")
	}
	r.git("config", "diff.relative", "true")
	r.git("config", "diff.orderFile", filepath.Join(r.dir, "none"))
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "other"))
	t.Setenv("GIT_EXTERNAL_DIFF", "touch '"+ran+"'")

	got, err := Between(t.Context(), r.dir, base, pr)
	want := []compare.File{{Path: ".gitattributes", Kind: compare.FileAdded}, {Path: "a.txt", Kind: compare.FileModified}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("Between() = %+v, %v, want %+v", got, err, want)
	}
	if _, err := os.Stat(ran); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Git ran a program from its settings, or Stat error = %v", err)
	}
}

// TestBetweenFetchesNothing checks that a missing object starts no fetch, which
// can run a program that the repository's settings name.
func TestBetweenFetchesNothing(t *testing.T) {
	r := newRepo(t)
	pr := r.commit()
	ran := filepath.Join(t.TempDir(), "ran")
	for name, value := range map[string]string{
		"core.repositoryFormatVersion": "1", "extensions.partialClone": "origin", "remote.origin.promisor": "true",
		"remote.origin.url": r.dir, "remote.origin.uploadpack": "touch '" + ran + "'; git-upload-pack",
	} {
		r.git("config", name, value)
	}
	fetch := func(env ...string) bool {
		t.Helper()
		if err := os.RemoveAll(ran); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), "git", "cat-file", "--batch-check")
		cmd.Dir, cmd.Stdin, cmd.Env = r.dir, strings.NewReader(missing+"\n"), append(os.Environ(), env...)
		_ = cmd.Run()
		_, err := os.Stat(ran)
		return err == nil
	}
	if !fetch() {
		t.Fatal("Git runs no program without protection, so this test shows nothing")
	}
	for _, name := range []string{"GIT_NO_LAZY_FETCH", "GIT_ALLOW_PROTOCOL"} {
		i := slices.IndexFunc(environment(nil), func(v string) bool { return strings.HasPrefix(v, name+"=") })
		if i < 0 || fetch(environment(nil)[i]) {
			t.Errorf("%s does not keep Git from running a program", name)
		}
	}
	if err := os.RemoveAll(ran); err != nil {
		t.Fatal(err)
	}
	if _, err := Between(t.Context(), r.dir, missing, pr); !errors.Is(err, ErrBaseNotFound) {
		t.Errorf("Between() error = %v, want %v", err, ErrBaseNotFound)
	}
	if _, err := os.Stat(ran); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Between() ran a program from the settings, or Stat error = %v", err)
	}
}

// TestBetweenReplacedObjects checks that a replacement in the repository cannot
// hide a changed file.
func TestBetweenReplacedObjects(t *testing.T) {
	r := newRepo(t)
	r.write("a", "one")
	base := r.commit()
	r.write("a", "two")
	pr := r.commit()
	r.git("replace", r.git("rev-parse", pr+"^{tree}"), r.git("rev-parse", base+"^{tree}"))
	if got, err := Between(t.Context(), r.dir, base, pr); err != nil || len(got) != 1 {
		t.Errorf("Between() = %+v, %v, want the changed file", got, err)
	}
}

// TestBetweenTimeLimit compares commits with more directories than Git can visit,
// and no file.
func TestBetweenTimeLimit(t *testing.T) {
	r := newRepo(t)
	tree := func(entries string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", "mktree")
		cmd.Dir, cmd.Stdin = r.dir, strings.NewReader(entries)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	empty := tree("")
	deep := empty
	for range 10 {
		var entries strings.Builder
		for name := range 10 {
			fmt.Fprintf(&entries, "040000 tree %s\t%d\n", deep, name)
		}
		deep = tree(entries.String())
	}
	base, pr := r.git("commit-tree", "-m", "base", empty), r.git("commit-tree", "-m", "pr", deep)
	lim := defaultLimits()
	lim.time = 500 * time.Millisecond
	if got, err := between(t.Context(), r.dir, base, pr, lim); !errors.Is(err, ErrTooLarge) || got != nil {
		t.Errorf("between() = %+v, %v, want error %v", got, err, ErrTooLarge)
	}
}

func TestBetweenErrors(t *testing.T) {
	r := newRepo(t)
	r.write("a", "one")
	base := r.commit()
	r.write("a", "two")
	pr := r.commit()
	shallow := t.TempDir()
	r.git("clone", "-q", "--depth", "1", "file://"+r.dir, shallow)
	plain := t.TempDir()
	file := filepath.Join(plain, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name          string
		dir, base, pr string
		want          error
	}{
		{"base not in the repository", r.dir, missing, pr, ErrBaseNotFound},
		{"pull request not in the repository", r.dir, base, missing, ErrPRNotFound},
		{"neither in the repository", r.dir, missing, missing, ErrBaseNotFound},
		{"base not in a shallow clone", shallow, base, pr, ErrBaseNotFound},
		{"SHA-256 commit in a SHA-1 repository", r.dir, strings.Repeat("a", 64), pr, ErrBaseNotFound},
		{"blob instead of a commit", r.dir, r.git("rev-parse", "HEAD:a"), pr, ErrBaseNotFound},
		{"branch name", r.dir, "HEAD", pr, ErrNotCommitID},
		{"option", r.dir, base, "--output=x", ErrNotCommitID},
		{"line break", r.dir, base, pr + "\n" + pr, ErrNotCommitID},
		{"no commit", r.dir, "", pr, ErrNotCommitID},
		{"not a repository", plain, base, pr, ErrRepository},
		{"not a directory", file, base, pr, ErrRepository},
		{"no such directory", filepath.Join(plain, "none"), base, pr, ErrRepository},
	} {
		if got, err := Between(t.Context(), tt.dir, tt.base, tt.pr); !errors.Is(err, tt.want) || got != nil {
			t.Errorf("%s: Between() = %+v, %v, want error %v", tt.name, got, err, tt.want)
		}
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := Between(canceled, r.dir, base, pr); !errors.Is(err, context.Canceled) || got != nil {
		t.Errorf("Between() with a canceled context = %+v, %v, want error %v", got, err, context.Canceled)
	}
	stopped, stop := context.WithCancel(t.Context())
	err := run(stopped, exec.CommandContext(stopped, "git", "cat-file", "--batch-check"), r.dir, base+"\n", func(*bufio.Reader) error {
		stop()
		return errOutput
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("run() canceled while it reads = %v, want error %v", err, context.Canceled)
	}
	// On Windows, a process that was killed looks like one that failed.
	for _, want := range []error{ErrTooLarge, ErrBaseNotFound, ErrPRNotFound} {
		err := run(t.Context(), exec.CommandContext(t.Context(), "git", "--no-such-option"), r.dir, "", func(*bufio.Reader) error { return want })
		if !errors.Is(err, want) || errors.Is(err, ErrRepository) {
			t.Errorf("run() with a failed git after %v = %v", want, err)
		}
	}
	t.Setenv("PATH", plain)
	if got, err := Between(t.Context(), r.dir, base, pr); !errors.Is(err, exec.ErrNotFound) || got != nil {
		t.Errorf("Between() without Git = %+v, %v, want error %v", got, err, exec.ErrNotFound)
	}
}

const (
	header   = "a b\n"
	modified = ":100644 100644 1 2 M\x00"
)

func parse(text string, lim limits) ([]compare.File, error) {
	return readDiff(bufio.NewReader(strings.NewReader(text)), lim)
}

func TestReadDiffMalformed(t *testing.T) {
	for _, text := range []string{
		"", "a b", header + "x", header + modified, header + modified + "path", header + modified + "\x00",
		header + "100644 100644 1 2 M\x00path\x00", header + ":100644 100644 1 M\x00path\x00",
		header + ":100644 100644 1 2 R100\x00a\x00b\x00", header + ":100644 100644 1 2 U\x00path\x00",
		header + modified + "a\x00" + header,
	} {
		if got, err := parse(text, defaultLimits()); !errors.Is(err, errOutput) || got != nil {
			t.Errorf("readDiff(%q) = %+v, %v, want error %v", text, got, err, errOutput)
		}
	}
}

func TestReadDiffLimits(t *testing.T) {
	text := header + modified + "a\x00" + modified + "bb\x00"
	if got, err := parse(text, limits{files: 2, pathBytes: 2, bytes: int64(len(text))}); err != nil || len(got) != 2 {
		t.Errorf("readDiff() at the limits = %+v, %v, want 2 files", got, err)
	}
	for _, lim := range []limits{
		{files: 1, pathBytes: 2, bytes: int64(len(text))},
		{files: 2, pathBytes: 2, bytes: int64(len(text)) - 1},
		{files: 2, pathBytes: 1, bytes: int64(len(text))},
	} {
		if got, err := parse(text, lim); !errors.Is(err, ErrTooLarge) || got != nil {
			t.Errorf("readDiff() with %+v = %+v, %v, want error %v", lim, got, err, ErrTooLarge)
		}
	}
}

func FuzzReadDiff(f *testing.F) {
	f.Add(header + modified + "app/a b\x00" + ":120000 160000 1 2 T\x00link\x00")
	f.Add(header + ":000000 100644 0 1 A\x00\xff\n\x00")
	f.Add(header)
	f.Fuzz(func(t *testing.T, text string) {
		lim := limits{files: 3, pathBytes: 100, bytes: 200}
		got, err := parse(text, lim)
		if err != nil {
			if got != nil {
				t.Errorf("readDiff(%q) = %+v with error %v", text, got, err)
			}
			return
		}
		if len(got) > lim.files || int64(len(text)) > lim.bytes {
			t.Errorf("readDiff(%q) = %d files, over the limits", text, len(got))
		}
		for _, file := range got {
			if file.Path == "" || strings.ContainsRune(file.Path, 0) || !strings.Contains(text, file.Path) {
				t.Errorf("readDiff(%q) gave the path %q", text, file.Path)
			}
		}
	})
}
