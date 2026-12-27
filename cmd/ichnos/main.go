// Command ichnos explains why a container build missed its cache.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/ichnos-project/ichnos/internal/cli"
	"github.com/ichnos-project/ichnos/internal/render"
)

func main() {
	cmd := cli.NewRootCommand(cli.Streams{Out: os.Stdout, Err: os.Stderr})
	os.Exit(int(run(context.Background(), cmd)))
}

func run(ctx context.Context, cmd *cobra.Command) (code cli.ExitCode) {
	// Go ends a panic with exit code 2, which means a usage error here.
	defer func() {
		if v := recover(); v != nil {
			cmd.PrintErrf("Error: internal failure: %s\n%s", describePanic(v), debug.Stack())
			code = cli.ExitInternal
		}
	}()

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	// A second signal ends the program at once, even in work that does not
	// watch the context.
	context.AfterFunc(ctx, stop)

	err := cmd.ExecuteContext(ctx)
	if err == nil {
		return cli.ExitOK
	}
	cmd.PrintErrln("Error: " + render.LogLine(err.Error()))
	var exit *cli.ExitError
	if !errors.As(err, &exit) {
		return cli.ExitInternal
	}
	if exit.Hint != "" {
		cmd.PrintErrln(exit.Hint)
	}
	if exit.Code == cli.ExitOK {
		return cli.ExitInternal
	}
	return exit.Code
}

// describePanic gives only the type of a value that is not the Go runtime's,
// because it can hold text from a build record.
func describePanic(v any) string {
	if err, ok := v.(runtime.Error); ok {
		return render.LogLine(err.Error())
	}
	return fmt.Sprintf("%T", v)
}
