package main

import (
	"bytes"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/ichnos-project/ichnos/internal/cli"
)

func TestRun(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		code   cli.ExitCode
		stderr string
	}{
		{"success", nil, cli.ExitOK, ""},
		{"exit error", &cli.ExitError{Code: cli.ExitUsage, Err: errors.New("bad\nflag"), Hint: "Try this."}, cli.ExitUsage, "Error: bad\ufffdflag\nTry this.\n"},
		{"no hint", &cli.ExitError{Code: cli.ExitNoInput, Err: errors.New("no file")}, cli.ExitNoInput, "Error: no file\n"},
		{"empty exit error", &cli.ExitError{}, cli.ExitInternal, "Error: unknown error\n"},
		{"any other error", errors.New("broken"), cli.ExitInternal, "Error: broken\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			cmd := &cobra.Command{SilenceErrors: true, SilenceUsage: true, RunE: func(*cobra.Command, []string) error { return tt.err }}
			cmd.SetArgs([]string{})
			cmd.SetOut(&out)
			cmd.SetErr(&errOut)
			if code := run(t.Context(), cmd); code != tt.code {
				t.Errorf("run() = %d, want %d", code, tt.code)
			}
			if errOut.String() != tt.stderr || out.Len() != 0 {
				t.Errorf("run() wrote %q to stderr and %q to stdout, want %q and nothing", errOut.String(), out.String(), tt.stderr)
			}
		})
	}
}

func TestRunPanic(t *testing.T) {
	for name, tt := range map[string]struct {
		cause func()
		want  string
	}{
		"runtime error": {func() { clear(make([]int, 1)[:len(os.Args)+1]) }, "Error: internal failure: runtime error: slice bounds out of range"},
		"other value":   {func() { regexp.MustCompile(strings.Repeat("(", 2) + "ichnos-fake-secret") }, "Error: internal failure: string\n"},
	} {
		t.Run(name, func(t *testing.T) {
			var errOut bytes.Buffer
			cmd := &cobra.Command{SilenceErrors: true, SilenceUsage: true, Run: func(*cobra.Command, []string) { tt.cause() }}
			cmd.SetArgs([]string{})
			cmd.SetErr(&errOut)
			if code := run(t.Context(), cmd); code != cli.ExitInternal {
				t.Errorf("run() = %d, want %d", code, cli.ExitInternal)
			}
			if got := errOut.String(); !strings.HasPrefix(got, tt.want) || !strings.Contains(got, "main_test.go") || strings.Contains(got, "ichnos-fake") {
				t.Errorf("run() wrote %q, want %q, the stack and no other value", got, tt.want)
			}
		})
	}
}

// TestRunHostileFileName checks that no file name can put a control character
// or a command in a CI log.
func TestRunHostileFileName(t *testing.T) {
	var out, errOut bytes.Buffer
	cmd := cli.NewRootCommand(cli.Streams{Out: &out, Err: &errOut})
	cmd.SetArgs([]string{"compare", "a\n::error::x\x1b[31m\u202e##[error]##vso[task]", "b"})
	if code := run(t.Context(), cmd); code != cli.ExitNoInput {
		t.Errorf("run() = %d, want %d", code, cli.ExitNoInput)
	}
	got := errOut.String()
	if out.Len() != 0 || strings.ContainsAny(got, "\x1b\u202e") || strings.Contains(got, "##") || strings.Contains(got, "\n::") {
		t.Errorf("run() wrote %q to stderr and %q to stdout", got, out.String())
	}
}

// TestThirdPartyLicenses checks that THIRD_PARTY_LICENSES.md, which each release
// carries, names every module in go.mod.
func TestThirdPartyLicenses(t *testing.T) {
	mod, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	licenses, err := os.ReadFile("../../THIRD_PARTY_LICENSES.md")
	if err != nil {
		t.Fatal(err)
	}
	modules := regexp.MustCompile(`(?m)^(?:require )?\s*(\S+) v\d`).FindAllSubmatch(mod, -1)
	if len(modules) == 0 {
		t.Fatal("found no module in go.mod")
	}
	for _, m := range modules {
		if !bytes.Contains(licenses, append([]byte("\n## "), append(m[1], '\n')...)) {
			t.Errorf("THIRD_PARTY_LICENSES.md has no section for %s", m[1])
		}
	}
}
