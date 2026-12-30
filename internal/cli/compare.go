package cli

import (
	"context"
	"errors"
	"fmt"
	"os/exec"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/ichnos-project/ichnos/internal/collect"
	"github.com/ichnos-project/ichnos/internal/compare"
	"github.com/ichnos-project/ichnos/internal/explain"
	"github.com/ichnos-project/ichnos/internal/gitdiff"
	"github.com/ichnos-project/ichnos/internal/render"
	"github.com/ichnos-project/ichnos/pkg/report"
	"github.com/ichnos-project/ichnos/pkg/snapshot"
)

type format string

const (
	formatMarkdown format = "markdown"
	formatJSON     format = "json"
)

var _ pflag.Value = (*format)(nil)

var errUnknownFormat = errors.New("must be markdown or json")

func (f *format) Set(s string) error {
	switch v := format(s); v {
	case formatMarkdown, formatJSON:
		*f = v
		return nil
	}
	return errUnknownFormat
}

func (f *format) String() string { return string(*f) }

func (*format) Type() string { return "format" }

type compareOptions struct {
	base, pr string
	format   format
	repo     repoDir
}

// repoDir is a directory in a Git repository, or empty when none was given.
type repoDir string

var _ pflag.Value = (*repoDir)(nil)

var errEmptyDir = errors.New("must be a directory")

func (d *repoDir) Set(s string) error {
	if s == "" {
		return errEmptyDir
	}
	*d = repoDir(s)
	return nil
}

func (d *repoDir) String() string { return string(*d) }

func (*repoDir) Type() string { return "directory" }

func newCompareCommand(streams Streams) *cobra.Command {
	opts := compareOptions{format: formatMarkdown}
	cmd := &cobra.Command{
		Use:   "compare BASE PR",
		Short: "Explain the cache misses of one build by comparing it with another",
		Long: `Compare two build records, and explain why steps of the second build missed
the cache. The Markdown report explains the first miss of each platform and the
others that do not follow from it. The JSON report lists every miss.

BASE is the record of a build of the base branch, and PR the record of a build
of the pull request. Both are .dockerbuild files, as "docker buildx history
export" writes them and docker/build-push-action uploads them.

With --repo, Ichnos also asks Git which files differ between the commits of the
two builds, and names those that a step copies or mounts. The repository must
hold both commits, so a shallow clone may not do. Ichnos fetches nothing and
changes nothing there. When a commit is missing, it writes the command that
fetches it to stderr.

The exit code is 0 when the builds were compared, whatever missed the cache, 2
for a wrong argument or flag, 3 when a record or the repository cannot be read
or the builds cannot be compared, and 4 for any other failure. When both records
were read but cannot be compared, the report is still written and says why.

In a script, put -- before the file names, so that a name such as --help is read
as a file.`,
		Example: `  ichnos compare main.dockerbuild pr.dockerbuild
  ichnos compare --repo . main.dockerbuild pr.dockerbuild
  ichnos compare --format json -- "$BASE" "$PR"`,
		Args: usageArgs(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.base, opts.pr = args[0], args[1]
			return runCompare(cmd.Context(), opts, streams)
		},
	}
	cmd.Flags().VarP(&opts.format, "format", "f", "output format: markdown or json")
	cmd.Flags().Var(&opts.repo, "repo", "a clone of the built Git repository, to name changed files")
	return cmd
}

func runCompare(ctx context.Context, opts compareOptions, streams Streams) error {
	base, err := readBuild(ctx, opts.base)
	if err != nil {
		return err
	}
	pr, err := readBuild(ctx, opts.pr)
	if err != nil {
		return err
	}
	r, err := compareBuilds(ctx, base, pr, opts.repo)
	if err != nil {
		return err
	}
	write := render.Markdown
	if opts.format == formatJSON {
		write = render.JSON
	}
	if err := write(ctx, streams.Out, r); err != nil {
		return &ExitError{Code: ExitInternal, Err: err}
	}
	if command := fetchCommand(base.snapshot, pr.snapshot, r); command != "" {
		_, err := fmt.Fprintf(streams.Err, "To name the changed files, run this in the repository of --repo, and compare again:\n  %s\n", command)
		if err != nil {
			return &ExitError{Code: ExitInternal, Err: fmt.Errorf("writing to stderr: %w", err)}
		}
	}
	return reportError(r)
}

var errNotCompared = errors.New("the builds cannot be compared")

func reportError(r *report.Report) error {
	if r.Status == report.StatusCompared {
		return nil
	}
	return &ExitError{Code: ExitNoInput, Err: fmt.Errorf("%w: %s", errNotCompared, r.Status), Hint: "The report says why."}
}

func compareBuilds(ctx context.Context, base, pr build, repo repoDir) (*report.Report, error) {
	result := compare.Builds(base.snapshot, pr.snapshot)
	if repo != "" {
		if err := addFiles(ctx, string(repo), base, pr, result); err != nil {
			return nil, err
		}
	}
	return explain.Report(base.snapshot, pr.snapshot, result), nil
}

// addFiles adds the files that changed between the two commits to result, or why
// it cannot.
func addFiles(ctx context.Context, repo string, base, pr build, result *compare.Result) error {
	if result.GitDiff = noDiff(base.snapshot, pr.snapshot); result.GitDiff != "" {
		return nil
	}
	files, err := gitdiff.Between(ctx, repo, base.snapshot.Commit, pr.snapshot.Commit)
	switch {
	case errors.Is(err, gitdiff.ErrBaseNotFound):
		result.GitDiff = report.GitDiffBaseNotFound
		return nil
	case errors.Is(err, gitdiff.ErrPRNotFound):
		result.GitDiff = report.GitDiffPRNotFound
		return nil
	case errors.Is(err, gitdiff.ErrTooLarge):
		result.GitDiff = report.GitDiffTooLarge
		return nil
	case err != nil:
		return repoError(ctx, repo, err)
	}
	redactor, err := collect.NewRedactor(base.record, pr.record)
	if err != nil {
		return redactorError(err)
	}
	compare.AddFiles(base.snapshot, pr.snapshot, result, files, redactor.Text)
	return nil
}

func redactorError(err error) error {
	err = fmt.Errorf("collecting the credentials of both builds: %w", err)
	if _, tooLarge := errors.AsType[*collect.LimitError](err); tooLarge {
		return &ExitError{Code: ExitNoInput, Err: err, Hint: "Leave out --repo to compare the builds without naming changed files."}
	}
	return &ExitError{Code: ExitInternal, Err: err}
}

// fetchCommand returns the command that fetches the commits that the repository
// does not have, or "" when that would name no file. When the base build's is
// missing, the other was not looked for, so the command fetches both.
func fetchCommand(base, pr *snapshot.Snapshot, r *report.Report) string {
	switch {
	case r.Status != report.StatusCompared:
	case r.GitDiff == report.GitDiffPRNotFound, r.GitDiff == report.GitDiffBaseNotFound && base.Commit == pr.Commit:
		return "git fetch origin " + pr.Commit
	case r.GitDiff == report.GitDiffBaseNotFound:
		return "git fetch origin " + base.Commit + " " + pr.Commit
	}
	return ""
}

// noDiff returns why the commits of two builds cannot show what they copied, or
// "" when they can.
func noDiff(base, pr *snapshot.Snapshot) report.GitDiff {
	switch {
	case base.Commit == "":
		return report.GitDiffBaseNoCommit
	case pr.Commit == "":
		return report.GitDiffPRNoCommit
	case base.Dirty:
		return report.GitDiffBaseDirty
	case pr.Dirty:
		return report.GitDiffPRDirty
	}
	return ""
}

func repoError(ctx context.Context, repo string, err error) error {
	err = fmt.Errorf("comparing the commits in %q: %w", repo, err)
	switch {
	case ctx.Err() != nil:
	case errors.Is(err, exec.ErrNotFound):
		return &ExitError{Code: ExitNoInput, Err: err, Hint: "Install Git, or leave out --repo."}
	case errors.Is(err, gitdiff.ErrRepository):
		return &ExitError{Code: ExitNoInput, Err: err, Hint: "Give --repo a clone of the repository that was built, or leave it out."}
	}
	return &ExitError{Code: ExitInternal, Err: err}
}

// build is a build record and what Ichnos reads from it.
type build struct {
	record   *collect.Record
	snapshot *snapshot.Snapshot
}

func readBuild(ctx context.Context, path string) (build, error) {
	record, err := collect.NewBundleCollector().Collect(ctx, collect.Source{Path: path})
	if err != nil {
		return build{}, inputError(ctx, path, err)
	}
	s, err := collect.Snapshot(ctx, record)
	if err != nil {
		return build{}, inputError(ctx, path, err)
	}
	return build{record: record, snapshot: s}, nil
}

func inputError(ctx context.Context, path string, err error) error {
	err = fmt.Errorf("reading %q: %w", path, err)
	if ctx.Err() != nil || errors.Is(err, collect.ErrInternal) {
		return &ExitError{Code: ExitInternal, Err: err}
	}
	if _, tooLarge := errors.AsType[*collect.LimitError](err); tooLarge {
		return &ExitError{Code: ExitNoInput, Err: err}
	}
	return &ExitError{Code: ExitNoInput, Err: err, Hint: `Export a build record with "docker buildx history export", or download the one that docker/build-push-action uploaded.`}
}
