package cli

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/ichnos-project/ichnos/internal/collect"
	"github.com/ichnos-project/ichnos/pkg/report"
)

const lab = "../../testdata/buildkit-v0.34.0"

func newCommand(out, errOut io.Writer, args ...string) *cobra.Command {
	cmd := NewRootCommand(Streams{Out: out, Err: errOut})
	cmd.SetArgs(append([]string{}, args...))
	return cmd
}

func execute(t *testing.T, out io.Writer, args ...string) (stderr string, err error) {
	t.Helper()
	var errOut bytes.Buffer
	err = newCommand(out, &errOut, args...).ExecuteContext(t.Context())
	return errOut.String(), err
}

func exitCode(err error) ExitCode {
	var exit *ExitError
	switch {
	case err == nil:
		return ExitOK
	case errors.As(err, &exit):
		return exit.Code
	}
	return ExitInternal
}

func labPair(scenario string) (base, pr string) {
	return filepath.Join(lab, scenario, "base.dockerbuild"), filepath.Join(lab, scenario, "pr.dockerbuild")
}

// TestCompareLab runs the command on every recorded pair of builds.
func TestCompareLab(t *testing.T) {
	scenarios, err := os.ReadDir(lab)
	if err != nil || len(scenarios) == 0 {
		t.Fatalf("ReadDir(%s) = %d scenarios, error %v", lab, len(scenarios), err)
	}
	for _, scenario := range scenarios {
		t.Run(scenario.Name(), func(t *testing.T) {
			t.Parallel()
			base, pr := labPair(scenario.Name())
			var markdown, jsonOut bytes.Buffer
			stderr, err := execute(t, &markdown, "compare", base, pr)
			if err != nil || stderr != "" {
				t.Fatalf("compare error = %v, stderr %q", err, stderr)
			}
			if !strings.HasPrefix(markdown.String(), "## Build cache report\n") {
				t.Errorf("compare wrote %q, want a Markdown report", markdown.String())
			}
			stderr, err = execute(t, &jsonOut, "compare", "-f", "json", base, pr)
			if err != nil || stderr != "" {
				t.Fatalf("compare -f json error = %v, stderr %q", err, stderr)
			}
			var r report.Report
			if err := json.Unmarshal(jsonOut.Bytes(), &r); err != nil {
				t.Fatalf("compare -f json wrote no report: %v", err)
			}
			if r.Status != report.StatusCompared || len(r.Platforms) == 0 {
				t.Errorf("report has status %q and %d platforms, want a comparison", r.Status, len(r.Platforms))
			}
			// The lab gives its build arguments values with this prefix.
			for _, out := range []string{markdown.String(), jsonOut.String()} {
				if strings.Contains(out, "ichnos-fake") {
					t.Errorf("the output holds the value of a build argument:\n%s", out)
				}
			}
		})
	}
}

// TestCompareAcrossBuildKitVersions compares records of the last BuildKit
// version that leaves the target platform out of the provenance with each
// other, and with those of a version that names it.
func TestCompareAcrossBuildKitVersions(t *testing.T) {
	const previous = "../../testdata/buildkit-v0.33.1"
	for scenario, want := range map[string]map[string][]int{
		"control":       {"linux/amd64": {}},
		"two-platforms": {"linux/amd64": {}, "linux/arm64": {6, 7}},
	} {
		for _, dirs := range [][2]string{{previous, previous}, {previous, lab}, {lab, previous}} {
			base := filepath.Join(dirs[0], scenario, "base.dockerbuild")
			pr := filepath.Join(dirs[1], scenario, "pr.dockerbuild")
			t.Run(base+" "+pr, func(t *testing.T) {
				var out bytes.Buffer
				if _, err := execute(t, &out, "compare", "-f", "json", base, pr); err != nil {
					t.Fatal(err)
				}
				var r report.Report
				if err := json.Unmarshal(out.Bytes(), &r); err != nil {
					t.Fatal(err)
				}
				got := map[string][]int{}
				for _, p := range r.Platforms {
					got[p.Platform] = []int{}
					for _, m := range p.Misses {
						got[p.Platform] = append(got[p.Platform], m.Step.Lines.Start)
					}
				}
				if !maps.EqualFunc(got, want, slices.Equal) || len(r.NotCompared) > 0 {
					t.Errorf("misses = %v and %d platforms not compared, want %v and none", got, len(r.NotCompared), want)
				}
			})
		}
	}
}

// TestDocumentedExample checks that the example in docs/report.md is what the
// command writes.
func TestDocumentedExample(t *testing.T) {
	doc, err := os.ReadFile("../../docs/report.md")
	if err != nil {
		t.Fatal(err)
	}
	base, pr := labPair("two-cache-imports")
	var out bytes.Buffer
	if _, err := execute(t, &out, "compare", "-f", "json", base, pr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doc), "```json\n"+out.String()+"```\n") {
		t.Errorf("docs/report.md does not hold the report on two-cache-imports:\n%s", out.String())
	}
}

// TestReadmeExample checks that the example in README.md is what the command
// writes, as a block quote.
func TestReadmeExample(t *testing.T) {
	doc, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	base, pr := labPair("rotating-build-arg")
	var out bytes.Buffer
	if _, err := execute(t, &out, "compare", base, pr); err != nil {
		t.Fatal(err)
	}
	var quote strings.Builder
	for line := range strings.Lines(out.String()) {
		quote.WriteString(strings.TrimRight("> "+line, " \n") + "\n")
	}
	if !strings.Contains(string(doc), "\n\n"+quote.String()+"\n") {
		t.Errorf("README.md does not hold the report on rotating-build-arg:\n%s", quote.String())
	}
}

func TestCompareNamesTheCause(t *testing.T) {
	base, pr := labPair("changed-build-arg")
	var out bytes.Buffer
	if _, err := execute(t, &out, "compare", base, pr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "`MODE`") {
		t.Errorf("the report does not name the build argument that changed:\n%s", out.String())
	}
}

func TestCompareExitCodes(t *testing.T) {
	base, pr := labPair("control")
	dir := t.TempDir()
	text := filepath.Join(dir, "text.dockerbuild")
	if err := os.WriteFile(text, []byte("FROM alpine"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.dockerbuild")
	tests := []struct {
		name    string
		args    []string
		code    ExitCode
		message string
	}{
		{"same file twice", []string{"compare", base, base}, ExitOK, ""},
		{"long format flag", []string{"compare", "--format=json", base, pr}, ExitOK, ""},
		{"no arguments", []string{"compare"}, ExitUsage, "accepts 2 arg(s), received 0"},
		{"one argument", []string{"compare", base}, ExitUsage, "accepts 2 arg(s), received 1"},
		{"three arguments", []string{"compare", base, pr, pr}, ExitUsage, "accepts 2 arg(s), received 3"},
		{"unknown format", []string{"compare", "-f", "xml", base, pr}, ExitUsage, "must be markdown or json"},
		{"empty format", []string{"compare", "-f", "", base, pr}, ExitUsage, "must be markdown or json"},
		{"unknown flag", []string{"compare", "--nope", base, pr}, ExitUsage, "unknown flag: --nope"},
		{"-v is free for later", []string{"-v"}, ExitUsage, "unknown shorthand flag"},
		{"file named like a flag", []string{"compare", base, "--", "--help"}, ExitNoInput, "--help"},
		{"unknown command", []string{"nope"}, ExitUsage, `unknown command "nope"`},
		{"unknown help topic", []string{"help", "nope"}, ExitUsage, `unknown help topic "nope"`},
		{"help topic below a command", []string{"help", "compare", "nope"}, ExitUsage, `unknown help topic "compare nope"`},
		{"missing base", []string{"compare", missing, pr}, ExitNoInput, "missing.dockerbuild"},
		{"missing pull request", []string{"compare", base, missing}, ExitNoInput, "missing.dockerbuild"},
		{"directory", []string{"compare", dir, pr}, ExitNoInput, "not a regular file"},
		{"not a record", []string{"compare", base, text}, ExitNoInput, "text.dockerbuild"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			stderr, err := execute(t, &out, tt.args...)
			if got := exitCode(err); got != tt.code {
				t.Fatalf("exit code = %d, want %d (error %v)", got, tt.code, err)
			}
			if stderr != "" {
				t.Errorf("the command printed %q to stderr, which its caller does", stderr)
			}
			if tt.code == ExitOK {
				return
			}
			if !strings.Contains(err.Error(), tt.message) {
				t.Errorf("error = %q, want it to hold %q", err, tt.message)
			}
			if out.Len() != 0 {
				t.Errorf("a failed command wrote %q to stdout", out.String())
			}
			var exit *ExitError
			if errors.As(err, &exit); exit.Hint == "" {
				t.Error("the error does not say what to do next")
			}
		})
	}
}

func TestInternalFailureIsNoInputError(t *testing.T) {
	err := inputError(t.Context(), "a", fmt.Errorf("%w: x", collect.ErrInternal))
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != ExitInternal || exit.Hint != "" {
		t.Errorf("inputError() = %+v, want code %d and no hint about the record", exit, ExitInternal)
	}
}

func TestCompareBuildsWithoutACommonPlatform(t *testing.T) {
	r := &report.Report{Status: report.StatusNoCommonPlatform}
	err := reportError(r)
	if got := exitCode(err); got != ExitNoInput || !strings.Contains(err.Error(), "no-common-platform") {
		t.Errorf("reportError() = %v with exit code %d, want code %d and the status", err, got, ExitNoInput)
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, os.ErrClosed }

func TestCompareClosedStdout(t *testing.T) {
	base, pr := labPair("control")
	for _, f := range []string{"markdown", "json"} {
		_, err := execute(t, brokenWriter{}, "compare", "-f", f, base, pr)
		if !errors.Is(err, os.ErrClosed) || exitCode(err) != ExitInternal {
			t.Errorf("compare -f %s error = %v with exit code %d, want ErrClosed and %d", f, err, exitCode(err), ExitInternal)
		}
	}
}

func TestCompareCancelled(t *testing.T) {
	base, pr := labPair("control")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var out bytes.Buffer
	err := newCommand(&out, io.Discard, "compare", base, pr).ExecuteContext(ctx)
	if !errors.Is(err, context.Canceled) || exitCode(err) != ExitInternal || out.Len() != 0 {
		t.Errorf("compare error = %v with exit code %d and output %q, want Canceled, %d and none", err, exitCode(err), out.String(), ExitInternal)
	}
}

func TestRootHelpAndVersion(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want string
	}{
		{nil, "ichnos [command]"},
		{[]string{"--help"}, "ichnos [command]"},
		{[]string{"help"}, "ichnos [command]"},
		{[]string{"help", "compare"}, "compare BASE PR"},
		{[]string{"help", "help"}, "ichnos help [command]"},
		{[]string{"--version"}, "ichnos version " + version()},
	} {
		var out bytes.Buffer
		if _, err := execute(t, &out, tt.args...); err != nil || !strings.Contains(out.String(), tt.want) {
			t.Errorf("ichnos %v wrote %q, error %v, want %q", tt.args, out.String(), err, tt.want)
		}
	}
}
