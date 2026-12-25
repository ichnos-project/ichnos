// Package cli defines the ichnos commands, their flags and their exit codes.
package cli

import (
	"io"
	"runtime/debug"

	"github.com/spf13/cobra"
)

// Streams are where a command writes. Out gets only its result.
type Streams struct {
	Out, Err io.Writer
}

// NewRootCommand returns the ichnos command. It prints no errors: its caller
// prints the one that it returns, and exits with the code of its ExitError.
func NewRootCommand(streams Streams) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "ichnos",
		Short:   "Explain why a container build missed its cache",
		Version: version(),
		Args:    usageArgs(cobra.NoArgs),
		RunE:    func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
		// cobra would print the usage of a failed command to stdout.
		SilenceUsage:      true,
		SilenceErrors:     true,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
	}
	cmd.SetOut(streams.Out)
	cmd.SetErr(streams.Err)
	cmd.SetFlagErrorFunc(usageError)
	// cobra's own flag would also take -v.
	cmd.Flags().Bool("version", false, "print the version")
	cmd.AddCommand(newCompareCommand(streams))
	return cmd
}

func usageError(cmd *cobra.Command, err error) error {
	return &ExitError{Code: ExitUsage, Err: err, Hint: "Run '" + cmd.CommandPath() + " --help' for usage."}
}

func usageArgs(check cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := check(cmd, args); err != nil {
			return usageError(cmd, err)
		}
		return nil
	}
}

func version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "unknown"
}
