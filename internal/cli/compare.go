package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/ichnos-project/ichnos/internal/collect"
	"github.com/ichnos-project/ichnos/internal/compare"
	"github.com/ichnos-project/ichnos/internal/explain"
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
}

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

The exit code is 0 when the builds were compared, whatever missed the cache, 2
for a wrong argument or flag, 3 when a record cannot be read or the builds
cannot be compared, and 4 for any other failure. When both records were read but
cannot be compared, the report is still written and says why.

In a script, put -- before the file names, so that a name such as --help is read
as a file.`,
		Example: `  ichnos compare main.dockerbuild pr.dockerbuild
  ichnos compare --format json -- "$BASE" "$PR"`,
		Args: usageArgs(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.base, opts.pr = args[0], args[1]
			return runCompare(cmd.Context(), opts, streams)
		},
	}
	cmd.Flags().VarP(&opts.format, "format", "f", "output format: markdown or json")
	return cmd
}

func runCompare(ctx context.Context, opts compareOptions, streams Streams) error {
	base, err := readSnapshot(ctx, opts.base)
	if err != nil {
		return err
	}
	pr, err := readSnapshot(ctx, opts.pr)
	if err != nil {
		return err
	}
	r := explain.Report(base, pr, compare.Builds(base, pr))
	write := render.Markdown
	if opts.format == formatJSON {
		write = render.JSON
	}
	if err := write(ctx, streams.Out, r); err != nil {
		return &ExitError{Code: ExitInternal, Err: err}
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

func readSnapshot(ctx context.Context, path string) (*snapshot.Snapshot, error) {
	record, err := collect.NewBundleCollector().Collect(ctx, collect.Source{Path: path})
	if err != nil {
		return nil, inputError(ctx, path, err)
	}
	s, err := collect.Snapshot(ctx, record)
	if err != nil {
		return nil, inputError(ctx, path, err)
	}
	return s, nil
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
