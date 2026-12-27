package cli

// ExitCode is the status that the program ends with.
type ExitCode int

// The exit codes of proposal 002.
const (
	ExitOK ExitCode = 0
	// ExitUsage is a wrong command, argument or flag.
	ExitUsage ExitCode = 2
	// ExitNoInput means that the input cannot be read or compared.
	ExitNoInput ExitCode = 3
	// ExitInternal is any other failure, and an interrupted run.
	ExitInternal ExitCode = 4
)

// ExitError is an error that ends the program with Code.
type ExitError struct {
	Code ExitCode
	Err  error
	// Hint says what to do next, in full sentences. It is empty when Err
	// already says it.
	Hint string
}

func (e *ExitError) Error() string {
	if e.Err == nil {
		return "unknown error"
	}
	return e.Err.Error()
}

func (e *ExitError) Unwrap() error { return e.Err }
