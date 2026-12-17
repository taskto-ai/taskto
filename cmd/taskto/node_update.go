package main

import (
	"errors"
	"flag"
	"io"
)

func runUserNodeUpdate(args []string, update func(checkOnly bool) error) error {
	flags := flag.NewFlagSet("node update", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	check := flags.Bool("check", false, "say whether a newer release exists and change nothing")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("usage: taskto node update [--check]")
	}
	return update(*check)
}
