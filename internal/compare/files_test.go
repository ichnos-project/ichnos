package compare

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ichnos-project/ichnos/pkg/report"
	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// copyBuild is a build with one COPY of sources from a context in dir.
func copyBuild(dir string, ignore []string, sources ...string) *snapshot.Snapshot {
	s := snapshot.Step{Op: snapshot.OpFile, Text: "COPY", Vertex: -1, Environment: -1, Inputs: []int{0}, FromLocalContext: true}
	for _, path := range sources {
		s.Sources = append(s.Sources, snapshot.Source{Path: path})
	}
	context := snapshot.Step{Op: snapshot.OpSource, SourceKind: snapshot.SourceLocal, Vertex: -1, Environment: -1}
	p := platformOf("a", context, s)
	p.Contexts = []snapshot.Context{{Name: "context", Steps: []int{0}, Dir: dir, IgnorePatterns: ignore}}
	return snapshotOf(p)
}

func same(name string) string { return name }

// addedTo returns the only step with text after AddFiles, with the names of the
// files that it says changed.
func addedTo(t *testing.T, base, pr *snapshot.Snapshot, files []File, lim FileLimits) (Step, []string) {
	t.Helper()
	r := Builds(base, pr)
	AddFilesWithin(base, pr, r, files, same, lim)
	if len(r.Platforms) != 1 || len(r.Platforms[0].Steps) != 1 {
		t.Fatalf("Builds() = %+v, want one step", r)
	}
	s := r.Platforms[0].Steps[0]
	names := []string{}
	for _, c := range s.Changes {
		if c.Kind == report.ChangeFile {
			names = append(names, c.Name)
		}
	}
	return s, names
}

func edited(paths ...string) []File {
	var out []File
	for _, p := range paths {
		out = append(out, File{Path: p, Kind: FileModified})
	}
	return out
}

func TestAddFiles(t *testing.T) {
	link, module := edited("app/link"), edited("app/lib")
	link[0].Symlink, module[0].Submodule = true, true
	longest := strings.Repeat("x", maxPatternBytes)
	linkToDir := []File{{Path: "app", Kind: FileRemoved, Symlink: true}, {Path: "app/x", Kind: FileAdded}}
	kind := func(path string, k FileKind) []File { return []File{{Path: path, Kind: k}} }
	const (
		unknown = "unknown"
		none    = "same"
	)
	for _, tt := range []struct {
		name            string
		dir             string
		sources         []string
		ignore, ignored []string // the .dockerignore patterns of the base build and of the other
		files           []File
		want            string
	}{
		{name: "copied file", dir: ".", sources: []string{"app.txt"}, files: edited("app.txt", "z"), want: "app.txt"},
		{name: "file next to it", dir: ".", sources: []string{"app.txt"}, files: edited("app.txt.bak", "app", "a/app.txt"), want: none},
		{name: "no changed file", dir: ".", sources: []string{"."}, want: none},
		{name: "whole context", dir: ".", sources: []string{"."}, files: edited("a", "b/c"), want: "a b/c"},
		{name: "directory", dir: ".", sources: []string{"app"}, files: edited("app/a", "app/b/c", "app-2/x", "app.txt"), want: "app/a app/b/c"},
		{name: "subdirectory", dir: "svc/api", sources: []string{"app.txt"}, files: edited("app.txt", "svc/api/app.txt", "svc/api2/app.txt"), want: "svc/api/app.txt"},
		{name: "several sources", dir: ".", sources: []string{"b", "a", "a"}, files: edited("a", "b", "c"), want: "a b"},
		{name: "overlapping sources", dir: ".", sources: []string{".", "a"}, files: edited("a", "b"), want: "a b"},

		{name: "wildcard", dir: ".", sources: []string{"app-*.txt"}, files: edited("app-1.txt", "app-1.md", "x/app-2.txt"), want: "app-1.txt"},
		{name: "wildcard for a directory", dir: ".", sources: []string{"s*"}, files: edited("src/a/b", "a/src"), want: "src/a/b"},
		{name: "wildcard in the middle", dir: ".", sources: []string{"*/go.mod"}, files: edited("a/go.mod", "a/b/go.mod", "go.mod"), want: "a/go.mod"},
		{name: "wildcard class", dir: ".", sources: []string{"[ab].txt"}, files: edited("a.txt", "c.txt"), want: "a.txt"},
		{name: "wildcard class that takes a slash", dir: ".", sources: []string{"a[^x]b"}, files: edited("a/b/c", "a/c", "axb"), want: "a/b/c"},
		{name: "malformed wildcard", dir: ".", sources: []string{"[a"}, files: edited("a"), want: unknown},

		{name: "ignored", dir: ".", sources: []string{"."}, ignore: []string{"*.md"}, ignored: []string{"*.md"}, files: edited("a.md", "b"), want: "b"},
		{name: "ignored below", dir: ".", sources: []string{"."}, ignore: []string{"docs"}, ignored: []string{"docs"}, files: edited("docs/a/b", "x/docs/a"), want: "x/docs/a"},
		{
			name: "ignored except", dir: ".", sources: []string{"."}, ignore: []string{"docs/**", "!docs/keep"}, ignored: []string{"docs/**", "!docs/keep"},
			files: edited("docs/a", "docs/keep"), want: "docs/keep",
		},
		{name: "ignored in a subdirectory", dir: "svc", sources: []string{"."}, ignore: []string{"a"}, ignored: []string{"a"}, files: edited("a", "svc/a"), want: none},
		{name: "invalid pattern", dir: ".", sources: []string{"."}, ignore: []string{"["}, ignored: []string{"["}, files: edited("a"), want: unknown},
		{name: "longest pattern", dir: ".", sources: []string{"."}, ignore: []string{longest}, ignored: []string{longest}, files: edited("a"), want: "a"},
		{name: "pattern that is too long", dir: ".", sources: []string{"."}, ignored: []string{longest + "x"}, files: edited("a"), want: unknown},
		{name: "ignored in one build", dir: ".", sources: []string{"."}, ignored: []string{"a"}, files: edited("a"), want: "a"},
		{name: "added and ignored in the base build", dir: ".", sources: []string{"."}, ignore: []string{"a"}, files: kind("a", FileAdded), want: "a"},
		{name: "added and ignored", dir: ".", sources: []string{"."}, ignored: []string{"a"}, files: kind("a", FileAdded), want: none},
		{name: "removed and ignored", dir: ".", sources: []string{"."}, ignore: []string{"a"}, files: kind("a", FileRemoved), want: none},
		{name: "removed", dir: ".", sources: []string{"."}, ignored: []string{"a"}, files: kind("a", FileRemoved), want: "a"},

		{name: "link in a directory", dir: ".", sources: []string{"app"}, files: link, want: "app/link"},
		{name: "link itself", dir: ".", sources: []string{"app/link"}, files: link, want: unknown},
		{name: "link that a wildcard names", dir: ".", sources: []string{"app/l*"}, files: link, want: unknown},
		{name: "link above a source", dir: ".", sources: []string{"app/link/x"}, files: link, want: unknown},
		{name: "link above a wildcard", dir: ".", sources: []string{"app/link/*"}, files: link, want: unknown},
		{name: "link that is ignored", dir: ".", sources: []string{"app/link/x"}, ignore: []string{"app/link"}, ignored: []string{"app/link"}, files: link, want: unknown},
		{name: "link elsewhere", dir: ".", sources: []string{"app/link2"}, files: link, want: none},
		{name: "link to the context", dir: "app/link", sources: []string{"."}, files: link, want: unknown},
		{name: "link that becomes a directory", dir: ".", sources: []string{"app"}, files: linkToDir, want: unknown},
		{name: "link that becomes a directory above a source", dir: ".", sources: []string{"app/x"}, files: linkToDir, want: unknown},
		{name: "link that becomes a directory above a wildcard", dir: ".", sources: []string{"app/*"}, files: linkToDir, want: unknown},
		{name: "link that becomes a directory and a wildcard names", dir: ".", sources: []string{"a*"}, files: linkToDir, want: unknown},
		{name: "link below a wildcard", dir: ".", sources: []string{"a*"}, files: link, want: "app/link"},
		{name: "attributes of files", dir: "app", sources: []string{"x"}, files: edited(".gitattributes"), want: unknown},
		{name: "submodule in a directory", dir: ".", sources: []string{"app"}, files: module, want: unknown},
		{name: "file in a submodule", dir: ".", sources: []string{"app/lib/x"}, files: module, want: unknown},
		{name: "submodule elsewhere", dir: ".", sources: []string{"app/lib2"}, files: module, want: none},
		{name: "submodule with a wildcard", dir: ".", sources: []string{"*.txt"}, files: module, want: unknown},
		{name: "context in a submodule", dir: "app/lib/x", sources: []string{"a"}, files: module, want: unknown},
		{name: "submodule and a changed file", dir: ".", sources: []string{"."}, files: append(edited("a"), module...), want: "a"},

		{name: "unknown directory", sources: []string{"a"}, files: edited("a"), want: unknown},
		{name: "no sources", dir: ".", files: edited("a"), want: unknown},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, names := addedTo(t, copyBuild(tt.dir, tt.ignore, tt.sources...), copyBuild(tt.dir, tt.ignored, tt.sources...), tt.files, DefaultFileLimits())
			want := strings.Fields(tt.want)
			if tt.want == unknown || tt.want == none {
				want = nil
			}
			if !slices.Equal(names, want) || s.FilesSame != (tt.want == none) || s.Omitted != 0 {
				t.Errorf("AddFiles() = files %q, same %t, omitted %d, want %s", names, s.FilesSame, s.Omitted, tt.want)
			}
		})
	}
}

// TestAddFilesDiffer checks when the files are certain to give a step another
// cache key. BuildKit leaves out the path of the only match of a wildcard, so a
// file that only moved can give the same one.
func TestAddFilesDiffer(t *testing.T) {
	moved := []File{{Path: "a/go.mod", Kind: FileRemoved}, {Path: "b/go.mod", Kind: FileAdded}}
	for _, tt := range []struct {
		name            string
		sources         []string
		ignore, ignored []string
		files           []File
		want            bool
	}{
		{name: "copied file", sources: []string{"a"}, files: edited("a"), want: true},
		{name: "no file", sources: []string{"a"}, files: edited("b")},
		{name: "moved in a directory", sources: []string{"."}, files: moved, want: true},
		{name: "moved match", sources: []string{"*/go.mod"}, files: moved},
		{name: "moved match and another source", sources: []string{"*/go.mod", "c"}, files: append(edited("c"), moved...), want: true},
		{name: "moved match and an edited one", sources: []string{"*/go.mod"}, files: append(slices.Clone(moved), edited("c/go.mod")...), want: true},
		{name: "added match", sources: []string{"*/go.mod"}, files: moved[1:], want: true},
		{name: "removed match", sources: []string{"*/go.mod"}, files: moved[:1], want: true},
		{name: "moved match that is named like the wildcard", sources: []string{"*/*"}, files: []File{{Path: "a/*", Kind: FileRemoved}, {Path: "b/*", Kind: FileAdded}}},
		{name: "renamed match", sources: []string{"*/go.*"}, files: moved, want: true},
		{name: "added match and another ignored", sources: []string{"*/go.mod"}, ignored: []string{"a"}, files: moved[1:]},
		{
			name: "edited match that was ignored", sources: []string{"*/go.mod"}, ignore: []string{"b"}, ignored: []string{"a"},
			files: edited("a/go.mod", "b/go.mod"),
		},
		{name: "attributes too", sources: []string{"a"}, files: append(edited("a"), edited("x/.gitattributes")...)},
	} {
		s, _ := addedTo(t, copyBuild(".", tt.ignore, tt.sources...), copyBuild(".", tt.ignored, tt.sources...), tt.files, DefaultFileLimits())
		if s.FilesDiffer != tt.want {
			t.Errorf("%s: AddFiles() set FilesDiffer = %t, want %t", tt.name, s.FilesDiffer, tt.want)
		}
	}
}

// TestAddFilesUnsure checks that a step whose paths are not certain, or not the
// same in both builds, gets no evidence.
func TestAddFilesUnsure(t *testing.T) {
	for name, change := range map[string]func(p *snapshot.Platform){
		"withheld step":      func(p *snapshot.Platform) { p.Steps[1].Withheld = true },
		"incomplete sources": func(p *snapshot.Platform) { p.Steps[1].SourcesPartial = true },
		"another source":     func(p *snapshot.Platform) { p.Steps[1].Sources[0].Path = "b" },
		"more sources": func(p *snapshot.Platform) {
			p.Steps[1].Sources = append(p.Steps[1].Sources, snapshot.Source{Path: "b"})
		},
		"other paths":         func(p *snapshot.Platform) { p.Steps[1].Fingerprints.Paths = snapshot.Fingerprint{1} },
		"withheld context":    func(p *snapshot.Platform) { p.Contexts[0].Withheld = true },
		"another directory":   func(p *snapshot.Platform) { p.Contexts[0].Dir = "x" },
		"no directory":        func(p *snapshot.Platform) { p.Contexts[0].Dir = "" },
		"another context":     func(p *snapshot.Platform) { p.Contexts[0].Name = "assets" },
		"only in one build":   func(p *snapshot.Platform) { p.Steps[1].Text, p.Steps[1].Op = "RUN x", snapshot.OpExec },
		"context not in list": func(p *snapshot.Platform) { p.Steps[1].Sources[0].Context = 7 },
	} {
		for _, side := range []string{"base", "pr"} {
			base, pr := copyBuild(".", nil, "a"), copyBuild(".", nil, "a")
			changed := base
			if side == "pr" {
				changed = pr
			}
			change(&changed.Platforms[0])
			r := Builds(base, pr)
			AddFiles(base, pr, r, edited("a"), same)
			for _, s := range r.Platforms[0].Steps {
				if s.FilesSame || slices.ContainsFunc(s.Changes, func(c report.Change) bool { return c.Kind == report.ChangeFile }) {
					t.Errorf("%s in %s: AddFiles() gave %+v, want no evidence", name, side, s)
				}
			}
		}
	}
}

// TestAddFilesMount checks that a mounted path has no wildcards.
func TestAddFilesMount(t *testing.T) {
	builds := [2]*snapshot.Snapshot{}
	for i := range builds {
		builds[i] = copyBuild(".", nil, "a*")
		s := &builds[i].Platforms[0].Steps[1]
		s.Op, s.Text = snapshot.OpExec, "RUN x"
	}
	if s, names := addedTo(t, builds[0], builds[1], edited("a*/b", "ab"), DefaultFileLimits()); !slices.Equal(names, []string{"a*/b"}) || s.FilesSame {
		t.Errorf("AddFiles() for a mount = %q, same %t, want only a*/b", names, s.FilesSame)
	}
}

func TestAddFilesLimits(t *testing.T) {
	base, pr := copyBuild(".", []string{"x"}, "."), copyBuild(".", []string{"x"}, ".")
	files := edited("a", "b", "c")
	if s, names := addedTo(t, base, pr, files, FileLimits{Listed: 2, Checks: 1000}); !slices.Equal(names, []string{"a", "b"}) || s.Omitted != 1 {
		t.Errorf("AddFiles() = %q and %d omitted, want a, b and 1", names, s.Omitted)
	}
	if s, names := addedTo(t, base, pr, files, FileLimits{Listed: 2, Checks: 5}); len(names) != 0 || s.FilesSame || s.Omitted != 0 || !s.NotExamined {
		t.Errorf("AddFiles() over its limit = %q, %+v, want no evidence and NotExamined", names, s)
	}
	// Preparing patterns counts, also when there is hardly a path to match.
	base, pr = copyBuild(".", []string{strings.Repeat("?*", 500)}, "a"), copyBuild(".", nil, "a")
	if s, _ := addedTo(t, base, pr, edited("a"), FileLimits{Listed: 2, Checks: 1000}); s.FilesDiffer || !s.NotExamined {
		t.Errorf("AddFiles() with a long pattern = %+v, want no evidence and NotExamined", s)
	}
	// Deep paths and long patterns must reach the limit before they take long.
	deep := strings.Repeat("a/", 10<<20) + "a"
	for name, pr := range map[string]*snapshot.Snapshot{
		"ignore patterns": copyBuild(".", []string{"x"}, "."),
		"wildcards":       copyBuild(".", nil, strings.Repeat("*/", 1<<20)+"*"),
	} {
		if s, names := addedTo(t, pr, pr, edited(deep), DefaultFileLimits()); len(names) != 0 || s.FilesSame || !s.NotExamined {
			t.Errorf("AddFiles() for a deep path with %s: same %t, not examined %t, want no evidence", name, s.FilesSame, s.NotExamined)
		}
	}
}

func TestAddFilesRedacts(t *testing.T) {
	base, pr := copyBuild(".", nil, "secret"), copyBuild(".", nil, "secret")
	r := Builds(base, pr)
	AddFiles(base, pr, r, edited("secret"), func(string) string { return "***" })
	if c := r.Platforms[0].Steps[0].Changes; len(c) != 1 || c[0].Name != "***" {
		t.Errorf("AddFiles() = %+v, want one change with the redacted name", c)
	}
	if r.GitDiff != report.GitDiffCompared {
		t.Errorf("AddFiles() set GitDiff = %q, want %q", r.GitDiff, report.GitDiffCompared)
	}
}

func FuzzAddFiles(f *testing.F) {
	f.Add("*.md\n!keep.md", "docs/**", "a*", "docs/a.md\nkeep.md\na/b")
	f.Add("**", "[", ".", "a")
	f.Add("a\\", "\x00", "[a", "a/")
	f.Fuzz(func(t *testing.T, ignore, ignored, source, names string) {
		base, pr := copyBuild(".", strings.Split(ignore, "\n"), source), copyBuild(".", strings.Split(ignored, "\n"), source)
		files := edited(strings.Split(names, "\n")...)
		s, got := addedTo(t, base, pr, files, FileLimits{Listed: 3, Checks: 10_000})
		if (s.FilesSame || !s.FilesDiffer && strings.Count(source, "*") == 0 && !strings.Contains(names, ".gitattributes") && !strings.ContainsAny(source, "[?")) && len(got) > 0 || len(got) > 3 || s.Omitted > 0 && len(got) != 3 {
			t.Errorf("AddFiles() = %q, same %t, omitted %d", got, s.FilesSame, s.Omitted)
		}
		for _, name := range got {
			if !strings.Contains(names, name) {
				t.Errorf("AddFiles() names %q, which is not in %q", name, names)
			}
		}
	})
}

// BenchmarkAddFilesWorst uses up all the checks with input made to be slow.
func BenchmarkAddFilesWorst(b *testing.B) {
	var deep, long, short []string
	for i := range 30_000 {
		deep = append(deep, fmt.Sprintf("%s%05d", strings.Repeat("a/", 100), i))
		long = append(long, fmt.Sprintf("%s%05d", strings.Repeat("a", 4000), i))
	}
	for i := range 100_000 {
		short = append(short, fmt.Sprintf("aaaaaaaaaaaaaaaaaaaaaaaa%06d", i))
	}
	// Each context of the pull request has other patterns, so each is a new pair.
	manyBase, manyPR := copyBuild(".", slices.Repeat([]string{strings.Repeat("?*", 2000)}, 100), "z"), copyBuild(".", nil, "z")
	b0, p0 := &manyBase.Platforms[0], &manyPR.Platforms[0]
	context, step := p0.Contexts[0], p0.Steps[1]
	for i := range 100 {
		c, s := context, step
		c.IgnorePatterns = []string{fmt.Sprint(i)}
		p0.Contexts = append(p0.Contexts, c)
		s.Text = fmt.Sprintf("COPY z %d", i)
		b0.Steps = append(b0.Steps, s)
		s.Sources = []snapshot.Source{{Path: "z", Context: i + 1}}
		p0.Steps = append(p0.Steps, s)
	}
	b.Run("many contexts", func(b *testing.B) {
		for b.Loop() {
			r := Builds(manyBase, manyPR)
			AddFiles(manyBase, manyPR, r, edited("z"), same)
			if steps := r.Platforms[0].Steps; !steps[len(steps)-1].NotExamined {
				b.Error("the checks were not used up")
			}
		}
	})
	for _, bm := range []struct {
		name  string
		build *snapshot.Snapshot
		paths []string
	}{
		{"deep wildcard", copyBuild(".", nil, strings.Repeat("*/", 100)+"*x"), deep},
		{"long wildcard", copyBuild(".", nil, strings.Repeat("a*", 2000)+"x"), long},
		{"long pattern", copyBuild(".", []string{strings.Repeat("a*", 2000) + "x"}, "."), long},
		{"many patterns", copyBuild(".", slices.Repeat([]string{"**/a*a*a*a*a*a*a*a*a*x"}, 300), "."), short},
	} {
		b.Run(bm.name, func(b *testing.B) {
			files := edited(bm.paths...)
			for b.Loop() {
				r := Builds(bm.build, bm.build)
				AddFiles(bm.build, bm.build, r, files, same)
				if !r.Platforms[0].Steps[0].NotExamined {
					b.Error("the checks were not used up")
				}
			}
		})
	}
}

// BenchmarkAddFiles is a large pull request in a repository with many patterns.
func BenchmarkAddFiles(b *testing.B) {
	var ignore []string
	for i := range 100 {
		ignore = append(ignore, fmt.Sprintf("**/ignored-%d/*.log", i))
	}
	base, pr := copyBuild(".", ignore, "."), copyBuild(".", ignore, ".")
	var paths []string
	for i := range 5000 {
		paths = append(paths, fmt.Sprintf("services/s%d/internal/file%d.go", i%50, i))
	}
	files := edited(paths...)
	for b.Loop() {
		r := Builds(base, pr)
		AddFiles(base, pr, r, files, same)
	}
}
