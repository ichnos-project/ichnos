package compare

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/moby/patternmatcher"

	"github.com/ichnos-project/ichnos/pkg/report"
	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

// File is a file that differs between the commits of two builds.
type File struct {
	// Path is from the root of the repository. It is not redacted.
	Path string
	Kind FileKind
	// Symlink and Submodule are true when it is one in either commit.
	Symlink, Submodule bool
}

// FileKind is how a file differs.
type FileKind int

// The ways that a file can differ. FileModified covers a change of its mode or
// type.
const (
	FileModified FileKind = iota
	FileAdded
	FileRemoved
)

// FileLimits bound the work of AddFiles.
type FileLimits struct {
	// Listed caps the files that one step lists.
	Listed int
	// Checks caps how often a path is checked against a pattern. A long path or
	// pattern counts as several. Each step can read another path, and each context
	// can have other patterns.
	Checks int
}

// DefaultFileLimits returns the limits that AddFiles uses.
func DefaultFileLimits() FileLimits { return FileLimits{Listed: 20, Checks: 20_000_000} }

// AddFiles adds to each step of r the files that the step reads from a local
// build context, as changes, and sets its FilesSame when there is none, and its
// FilesDiffer when they are certain to change what it reads. files are all that
// differ between the commits of the two builds, sorted by path. A step whose
// paths are not certain, or not the same in both builds, gets none of these.
// redact removes credentials from the name of a file.
func AddFiles(base, pr *snapshot.Snapshot, r *Result, files []File, redact func(string) string) {
	AddFilesWithin(base, pr, r, files, redact, DefaultFileLimits())
}

// AddFilesWithin is AddFiles with other limits.
func AddFilesWithin(base, pr *snapshot.Snapshot, r *Result, files []File, redact func(string) string, lim FileLimits) {
	r.GitDiff = report.GitDiffCompared
	names := map[int]string{}
	left := lim.Checks
	// Git can write a file in another form after a change of its attributes, such
	// as with other line endings, and the same one from a file that changed.
	attributes := slices.ContainsFunc(files, func(f File) bool { return path.Base(f.Path) == ".gitattributes" })
	for i := range r.Platforms {
		p := &r.Platforms[i]
		d := fileDiff{
			base: &base.Platforms[p.Base], pr: &pr.Platforms[p.PR], all: files,
			sent: map[[2]int]*sentFiles{}, left: &left,
		}
		for j := range p.Steps {
			s := &p.Steps[j]
			found, differ, sure := d.readBy(s)
			s.FilesSame = sure && len(found) == 0 && !attributes
			s.FilesDiffer = differ && !attributes
			s.NotExamined = s.NotExamined || !sure && left < 0 && len(d.pr.Steps[max(s.PR, 0)].Sources) > 0
			for _, f := range found[:min(len(found), lim.Listed)] {
				if _, ok := names[f]; !ok {
					names[f] = redact(files[f].Path)
				}
				s.Changes = append(s.Changes, report.Change{Kind: report.ChangeFile, Name: names[f], Step: reportStep(&d.pr.Steps[s.PR])})
			}
			s.Omitted += max(len(found)-lim.Listed, 0)
		}
	}
}

// fileDiff finds the changed files that the steps of one platform read.
type fileDiff struct {
	base, pr *snapshot.Platform
	all      []File
	// sent holds the result of context for each pair of build contexts.
	sent map[[2]int]*sentFiles
	left *int
}

// sentFiles are the changed files that a build context sends to BuildKit.
type sentFiles struct {
	files []sentFile
	// submodules and links are the paths of the changed submodules and symbolic
	// links in the context, with those that .dockerignore leaves out.
	submodules, links []string
	// sameIgnore is true when both builds have the same .dockerignore patterns.
	sameIgnore bool
}

type sentFile struct {
	// path is from the root of the context.
	path string
	// index is that of the file in fileDiff.all.
	index int
	// before and after say whether the base build and the other one sent it.
	before, after bool
}

// readBy returns the indexes of the changed files that a step reads. It reports
// whether they are certain to change what it reads, and whether there can be no
// others.
func (d *fileDiff) readBy(s *Step) (found []int, differ, sure bool) {
	if s.Base < 0 || s.PR < 0 || s.PartnerUnsure {
		return nil, false, false
	}
	b, p := &d.base.Steps[s.Base], &d.pr.Steps[s.PR]
	if b.Withheld || p.Withheld || b.SourcesPartial || p.SourcesPartial ||
		len(p.Sources) == 0 || len(b.Sources) != len(p.Sources) || b.Fingerprints.Paths != p.Fingerprints.Paths {
		return nil, false, false
	}
	sure = true
	for i, src := range p.Sources {
		from := b.Sources[i]
		sent := d.context(from.Context, src.Context)
		if sent == nil || from.Path != src.Path {
			return nil, false, false
		}
		// BuildKit takes wildcards in the source of a COPY, and not in that of a mount.
		wildcard := p.Op == snapshot.OpFile && strings.ContainsAny(src.Path, wildcards)
		in, ok := d.under(sent, src.Path, wildcard)
		for _, f := range in {
			found = append(found, f.index)
		}
		differ = differ || len(in) > 0 && (!wildcard || !mayOnlyMove(src.Path, in, sent.sameIgnore))
		sure = sure && ok
	}
	slices.Sort(found)
	return slices.Compact(found), differ, sure
}

const wildcards = "*?["

// mayOnlyMove reports whether the changed files that a wildcard covers can be
// one match that moved. BuildKit leaves its path out of the cache key when it is
// the only match and has the last element of the source (Checksum in
// cache/contenthash/checksum.go at v0.34.0).
func mayOnlyMove(source string, files []sentFile, sameIgnore bool) bool {
	last := path.Base(source)
	if strings.ContainsAny(last, wildcards) && !slices.ContainsFunc(files, func(f sentFile) bool {
		return slices.Contains(strings.Split(f.path, "/"), last)
	}) {
		return false
	}
	added, removed := !sameIgnore, !sameIgnore
	for _, f := range files {
		if f.before && f.after {
			return false
		}
		added, removed = added || f.after, removed || f.before
	}
	return added && removed
}

// spend takes n from the checks that are left, and reports whether there were
// enough.
func (d *fileDiff) spend(n int) bool {
	if *d.left >= 0 {
		*d.left = max(*d.left-n, -1)
	}
	return *d.left >= 0
}

// cost is how many checks it is to match a path of n bytes against patterns of
// size bytes. The time that a regular expression takes grows with both.
func cost(size, n int) int { return size * n / 128 }

// context returns the changed files in a build context, after its .dockerignore
// patterns, or nil when it is not certain which they are.
func (d *fileDiff) context(base, pr int) *sentFiles {
	key := [2]int{base, pr}
	if sent, ok := d.sent[key]; ok {
		return sent
	}
	d.sent[key] = nil
	if base >= len(d.base.Contexts) || pr >= len(d.pr.Contexts) {
		return nil
	}
	b, p := &d.base.Contexts[base], &d.pr.Contexts[pr]
	if b.Withheld || p.Withheld || b.Dir == "" || b.Dir != p.Dir || b.Name != p.Name || !d.spend(len(d.all)) {
		return nil
	}
	before, err := d.newIgnore(b.IgnorePatterns)
	if err != nil {
		return nil
	}
	sent := &sentFiles{sameIgnore: slices.Equal(b.IgnorePatterns, p.IgnorePatterns)}
	after := before
	if !sent.sameIgnore {
		if after, err = d.newIgnore(p.IgnorePatterns); err != nil {
			return nil
		}
	}
	for i, f := range d.all {
		if (f.Submodule || f.Symlink) && within(b.Dir, f.Path) {
			return nil
		}
		if !within(f.Path, b.Dir) || f.Path == b.Dir {
			continue
		}
		file := sentFile{path: f.Path, index: i}
		if b.Dir != "." {
			file.path = file.path[len(b.Dir)+1:]
		}
		if f.Submodule {
			sent.submodules = append(sent.submodules, file.path)
			continue
		}
		if f.Symlink {
			sent.links = append(sent.links, file.path)
		}
		if f.Kind != FileAdded {
			if file.before, err = before.sends(file.path); err != nil {
				return nil
			}
		}
		if f.Kind == FileModified && sent.sameIgnore {
			file.after = file.before
		} else if f.Kind != FileRemoved {
			if file.after, err = after.sends(file.path); err != nil {
				return nil
			}
		}
		if file.before || file.after {
			sent.files = append(sent.files, file)
		}
	}
	d.sent[key] = sent
	return sent
}

// under returns the changed files that a source path of a step covers, and
// reports whether there can be no others. What a submodule holds is not known.
// BuildKit follows a link in the source path, so when one changed there, what the
// step read before and after it is not known either.
func (d *fileDiff) under(sent *sentFiles, source string, wildcard bool) (found []sentFile, sure bool) {
	if !d.spend(len(sent.files) + len(sent.submodules) + len(sent.links)) {
		return nil, false
	}
	literal, depth := source, 0
	if wildcard {
		literal = path.Dir(source[:strings.IndexAny(source, wildcards)] + "x")
		// A class such as [^a] can take a slash.
		depth = 1 + strings.Count(source, "/") + strings.Count(source, "[")
	}
	if slices.ContainsFunc(sent.links, func(l string) bool {
		return within(literal, l) || wildcard && within(l, literal) && strings.Count(l, "/") < depth
	}) {
		return nil, false
	}
	sure = !slices.ContainsFunc(sent.submodules, func(m string) bool {
		return wildcard || within(m, source) || within(source, m)
	})
	for _, f := range sent.files {
		covered := within(f.path, source)
		if wildcard {
			var err error
			if covered, err = d.matches(source, f.path, depth); err != nil {
				return nil, false
			}
		}
		if covered {
			found = append(found, f)
		}
	}
	return found, sure
}

// matches reports whether a source path with wildcards covers a file: BuildKit
// copies each path that it matches, with everything below it (includedPaths in
// cache/contenthash/checksum.go at v0.34.0). No path of more than depth elements
// can match.
func (d *fileDiff) matches(pattern, name string, depth int) (bool, error) {
	for end := 0; depth > 0 && end < len(name); depth-- {
		if i := strings.IndexByte(name[end+1:], '/'); i >= 0 {
			end += 1 + i
		} else {
			end = len(name)
		}
		if !d.spend(1 + cost(len(pattern), end)) {
			return false, errChecks
		}
		if ok, err := path.Match(pattern, name[:end]); ok || err != nil {
			return ok, wrap(err)
		}
	}
	return false, nil
}

// within reports whether name is dir or below it, where "." is the root.
func within(name, dir string) bool {
	return dir == "." || name == dir || len(name) > len(dir) && name[len(dir)] == '/' && name[:len(dir)] == dir
}

// ignore applies .dockerignore patterns as BuildKit does when it reads a build
// context: from the root down, where a file takes the matches of its directory
// (filterFS.Walk in github.com/tonistiigi/fsutil at the version that BuildKit
// v0.34.0 uses).
type ignore struct {
	diff    *fileDiff
	matcher *patternmatcher.PatternMatcher
	// patterns is how many there are, and size how many bytes they have together.
	patterns, size int
	dirs           map[string]patternmatcher.MatchInfo
}

// maxPatternBytes caps a pattern at the longest path. The time to compile one
// grows with the square of its length.
const maxPatternBytes = 4096

func (d *fileDiff) newIgnore(patterns []string) (*ignore, error) {
	size := 0
	for _, p := range patterns {
		if len(p) > maxPatternBytes {
			return nil, errPattern
		}
		size += len(p)
	}
	// This pays for the regular expressions too, which the first match compiles.
	if !d.spend(len(patterns) + 3*size) {
		return nil, errChecks
	}
	m, err := patternmatcher.New(patterns)
	if err != nil {
		return nil, wrap(err)
	}
	return &ignore{diff: d, matcher: m, patterns: len(patterns), size: size, dirs: map[string]patternmatcher.MatchInfo{}}, nil
}

func (g *ignore) sends(name string) (bool, error) {
	ignored, _, err := g.match(name)
	return !ignored, err
}

func (g *ignore) match(name string) (bool, patternmatcher.MatchInfo, error) {
	var parent patternmatcher.MatchInfo
	// This comes before the recursion, which a long path would make too deep.
	if !g.diff.spend(1 + g.patterns + cost(1+g.size, len(name))) {
		return false, parent, errChecks
	}
	if dir, _, ok := strings.CutLast(name, "/"); ok {
		var known bool
		if parent, known = g.dirs[dir]; !known {
			var err error
			if _, parent, err = g.match(dir); err != nil {
				return false, parent, err
			}
			g.dirs[dir] = parent
		}
	}
	ignored, info, err := g.matcher.MatchesUsingParentResults(name, parent)
	return ignored, info, wrap(err)
}

var (
	errChecks  = errors.New("too many paths and patterns")
	errPattern = errors.New("a pattern is too long")
)

func wrap(err error) error {
	if err != nil {
		return fmt.Errorf("matching a path: %w", err)
	}
	return nil
}
