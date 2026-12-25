//go:build unix

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/ichnos-project/ichnos/internal/cli"
)

// TestRunStopsOnSIGTERM checks the signal that CI systems cancel a job with.
func TestRunStopsOnSIGTERM(t *testing.T) {
	var got error
	cmd := &cobra.Command{SilenceErrors: true, SilenceUsage: true, RunE: func(cmd *cobra.Command, _ []string) error {
		if got = syscall.Kill(syscall.Getpid(), syscall.SIGTERM); got != nil {
			return fmt.Errorf("sending SIGTERM: %w", got)
		}
		select {
		case <-cmd.Context().Done():
			got = cmd.Context().Err()
		case <-time.After(10 * time.Second):
			got = errors.New("the context was not cancelled")
		}
		return got
	}}
	cmd.SetArgs([]string{})
	cmd.SetErr(io.Discard)
	if code := run(t.Context(), cmd); code != cli.ExitInternal || !errors.Is(got, context.Canceled) {
		t.Errorf("run() = %d after %v, want %d after Canceled", code, got, cli.ExitInternal)
	}
}

// TestSecondSignalEndsTheProgram runs itself as a child whose command ignores
// its context.
func TestSecondSignalEndsTheProgram(t *testing.T) {
	const variable = "ICHNOS_TEST_IGNORE_CONTEXT"
	if os.Getenv(variable) != "" {
		cmd := &cobra.Command{Run: func(cmd *cobra.Command, _ []string) {
			cmd.Println("started")
			<-cmd.Context().Done()
			cmd.Println("cancelled")
			time.Sleep(time.Minute)
		}}
		cmd.SetArgs([]string{})
		run(t.Context(), cmd)
		return
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := &exec.Cmd{
		Path: program,
		Args: []string{program, "-test.run=^TestSecondSignalEndsTheProgram$"},
		Env:  append(os.Environ(), variable+"=1"),
	}
	stderr, err := child.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	defer time.AfterFunc(30*time.Second, func() { _ = child.Process.Kill() }).Stop()
	lines := bufio.NewScanner(stderr)
	for _, want := range []string{"started", "cancelled"} {
		if !lines.Scan() || lines.Text() != want {
			t.Fatalf("the child wrote %q, want %q", lines.Text(), want)
		}
		if want == "cancelled" {
			// The context ends just before the program stops catching signals.
			time.Sleep(200 * time.Millisecond)
		}
		if err = child.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
	}
	err = child.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("the child ended with %v, want a signal", err)
	}
	if status, ok := exit.Sys().(syscall.WaitStatus); !ok || !status.Signaled() || status.Signal() != syscall.SIGTERM {
		t.Errorf("the child ended with %v, want SIGTERM", err)
	}
}
