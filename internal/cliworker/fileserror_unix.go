//go:build unix

package cliworker

import "fmt"

type filesError struct {
	code string
	err  error
}

func (e filesError) Error() string { return e.code + ": " + e.err.Error() }

func (e filesError) Unwrap() error { return filesCodes[e.code] }

func filesErr(code string, format string, args ...any) error {
	return filesError{code: code, err: fmt.Errorf(format, args...)}
}
