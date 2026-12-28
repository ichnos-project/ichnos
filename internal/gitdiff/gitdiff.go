// Package gitdiff lists the files that differ between two commits, by asking
// the git command. It reads only the object store of a local repository: it
// checks nothing out, fetches nothing and runs no program that the repository's
// settings name.
package gitdiff

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ichnos-project/ichnos/internal/compare"
)

var (
	// ErrBaseNotFound means that the repository does not hold the commit of the
	// base build, as a shallow clone may not. It comes first when it holds neither.
	ErrBaseNotFound = errors.New("the base build's commit is not in the repository")
	// ErrPRNotFound means the same for the commit of the pull request's build.
	ErrPRNotFound = errors.New("the commit of the pull request's build is not in the repository")
	// ErrNotCommitID means that a commit is not a full SHA-1 or SHA-256 ID.
	ErrNotCommitID = errors.New("not a full commit ID")
	// ErrRepository means that git could not read the repository.
	ErrRepository = errors.New("git cannot read the repository")
	// ErrTooLarge means that too many files differ, that a path is too long, or that
	// git takes too long to compare the commits.
	ErrTooLarge = errors.New("the commits differ too much")

	errOutput = errors.New("git gave unexpected output")
)

// limits bound what is kept of git's output, and how long git can run. A small
// commit can hold more directories than git can visit in hours.
type limits struct {
	files, pathBytes int
	bytes            int64
	time             time.Duration
}

func defaultLimits() limits {
	return limits{files: 100_000, pathBytes: 4096, bytes: 64 << 20, time: time.Minute}
}

var commitID = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// Between returns the files that differ between two commits of the repository
// that dir is in, sorted by path. Paths are from the root of the repository,
// also when dir is below it. A renamed file is one removed and one added.
func Between(ctx context.Context, dir, base, pr string) ([]compare.File, error) {
	return between(ctx, dir, base, pr, defaultLimits())
}

func between(ctx context.Context, dir, base, pr string, lim limits) ([]compare.File, error) {
	for _, id := range [...]string{base, pr} {
		if !commitID.MatchString(id) {
			return nil, fmt.Errorf("%q: %w", id, ErrNotCommitID)
		}
	}
	ctx, cancel := context.WithTimeoutCause(ctx, lim.time, ErrTooLarge)
	defer cancel()
	// The commits come from build records, so git gets them on its input and never
	// as arguments.
	var trees []string
	err := run(ctx, exec.CommandContext(ctx, "git", "cat-file", "--batch-check"), dir, base+"^{tree}\n"+pr+"^{tree}\n",
		func(r *bufio.Reader) (err error) {
			trees, err = readTrees(r)
			return err
		})
	if err != nil {
		return nil, err
	}
	var files []compare.File
	err = run(ctx, exec.CommandContext(ctx, "git", "-c", "core.fsmonitor=false", "diff-tree", "--stdin", "-r", "-z", "--raw", "--no-renames",
		"--no-ext-diff", "--no-textconv", "--no-relative", "--ignore-submodules=none"), dir, trees[0]+" "+trees[1]+"\n",
		func(r *bufio.Reader) (err error) {
			files, err = readDiff(r, lim)
			return err
		})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(files, func(a, b compare.File) int { return strings.Compare(a.Path, b.Path) })
	return files, nil
}

// maxMessageBytes caps what is kept of git's error output.
const maxMessageBytes = 1000

// run runs git in dir, and gives its output to read. When git fails, its error
// comes before one of read about its output.
func run(ctx context.Context, cmd *exec.Cmd, dir, input string, read func(*bufio.Reader) error) error {
	if cmd.Err != nil {
		return fmt.Errorf("running git: %w", cmd.Err)
	}
	message := &head{}
	cmd.Dir, cmd.Env = dir, environment(os.Environ())
	cmd.Stdin, cmd.Stderr, cmd.WaitDelay = strings.NewReader(input), message, time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("running git: %w", err)
	}
	if err = cmd.Start(); err != nil {
		return fmt.Errorf("%w: %w", ErrRepository, err)
	}
	readErr := read(bufio.NewReader(out))
	if readErr != nil {
		// Git may still be writing, and Wait would then wait for it.
		_ = cmd.Process.Kill()
	}
	err = cmd.Wait()
	var exit *exec.ExitError
	switch {
	case (readErr != nil || err != nil) && ctx.Err() != nil:
		return fmt.Errorf("running git: %w", context.Cause(ctx))
	// Read is then done, and git failed only because it was stopped.
	case errors.Is(readErr, ErrTooLarge), errors.Is(readErr, ErrBaseNotFound), errors.Is(readErr, ErrPRNotFound):
		return readErr
	case cmd.ProcessState != nil && errors.As(err, &exit) && exit.Exited():
		return fmt.Errorf("%w: %q", ErrRepository, strings.TrimSpace(string(message.kept)))
	case readErr != nil:
		return readErr
	case err != nil:
		return fmt.Errorf("running git: %w", err)
	}
	return nil
}

// head keeps the first bytes that are written to it.
type head struct{ kept []byte }

func (h *head) Write(p []byte) (int, error) {
	h.kept = append(h.kept, p[:min(len(p), maxMessageBytes-len(h.kept))]...)
	return len(p), nil
}

// environment returns env without the variables that name another repository,
// as Git sets them for a hook, and with those that keep Git from fetching a
// missing object, replacing one, or writing to the repository. To fetch, Git can
// run a program that the repository's settings name. Versions before 2.45 may not
// know GIT_NO_LAZY_FETCH, so no protocol is allowed either.
func environment(env []string) []string {
	env = slices.DeleteFunc(slices.Clone(env), func(v string) bool {
		name, _, _ := strings.Cut(v, "=")
		switch name {
		case "GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
			"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_PREFIX", "GIT_REPLACE_REF_BASE":
			return true
		}
		return false
	})
	return append(env, "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=", "GIT_NO_REPLACE_OBJECTS=1", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
}

// readTrees reads the tree of the base build's commit, and then that of the pull
// request's, from git cat-file --batch-check.
func readTrees(r *bufio.Reader) ([]string, error) {
	var trees []string
	for _, notFound := range [...]error{ErrBaseNotFound, ErrPRNotFound} {
		line, err := r.ReadSlice('\n')
		if err != nil {
			return nil, fmt.Errorf("%w: a line is missing", errOutput)
		}
		fields := strings.Fields(string(line))
		if len(fields) != 3 || fields[1] != "tree" || !commitID.MatchString(fields[0]) {
			return nil, notFound
		}
		trees = append(trees, fields[0])
	}
	return trees, nil
}

// The file modes that Git gives an entry that is not a regular file.
const (
	modeSymlink   = "120000"
	modeSubmodule = "160000"
)

// readDiff reads the output of git diff-tree --stdin --raw -z: a line with the
// two trees, and for each file ":<mode> <mode> <object> <object> <status>" and
// its path, which each end in a NUL.
func readDiff(in *bufio.Reader, lim limits) ([]compare.File, error) {
	limited := &io.LimitedReader{R: in, N: lim.bytes + 1}
	r := bufio.NewReader(limited)
	next := func(end byte) (string, error) {
		text, err := r.ReadString(end)
		switch {
		case limited.N <= 0:
			return "", ErrTooLarge
		case err != nil && !errors.Is(err, io.EOF):
			return "", fmt.Errorf("reading the output of git: %w", err)
		case err != nil:
			return text, io.EOF
		}
		return text[:len(text)-1], nil
	}
	cut := func(err error) error {
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("%w: it ends early", errOutput)
		}
		return err
	}
	if _, err := next('\n'); err != nil {
		return nil, cut(err)
	}
	var files []compare.File
	for {
		entry, err := next(0)
		if errors.Is(err, io.EOF) && entry == "" {
			return files, nil
		}
		if err != nil {
			return nil, cut(err)
		}
		if len(files) == lim.files {
			return nil, ErrTooLarge
		}
		file, err := parseEntry(entry)
		if err != nil {
			return nil, err
		}
		if file.Path, err = next(0); err != nil {
			return nil, cut(err)
		}
		if file.Path == "" {
			return nil, fmt.Errorf("%w: a path is empty", errOutput)
		}
		if len(file.Path) > lim.pathBytes {
			return nil, ErrTooLarge
		}
		files = append(files, file)
	}
}

func parseEntry(entry string) (compare.File, error) {
	fields := strings.Split(entry, " ")
	if len(fields) != 5 || !strings.HasPrefix(entry, ":") {
		return compare.File{}, fmt.Errorf("%w: an entry is malformed", errOutput)
	}
	from, to := fields[0][1:], fields[1]
	file := compare.File{
		Symlink:   from == modeSymlink || to == modeSymlink,
		Submodule: from == modeSubmodule || to == modeSubmodule,
	}
	switch fields[4] {
	case "A":
		file.Kind = compare.FileAdded
	case "D":
		file.Kind = compare.FileRemoved
	case "M", "T":
		file.Kind = compare.FileModified
	default:
		return compare.File{}, fmt.Errorf("%w: a status is unknown", errOutput)
	}
	return file, nil
}
