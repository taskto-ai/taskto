package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"taskto.ai/taskto/internal/darwinsign"
	"taskto.ai/taskto/internal/nodes/update"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "::error::"+err.Error())
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "verify-darwin" {
		return verifyDarwin(args[1:])
	}
	return update.RunPack(args, os.Stdout, os.Stderr, os.Getenv, time.Now)
}

func verifyDarwin(args []string) error {
	flags := flag.NewFlagSet("verify-darwin", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	file := flags.String("file", "", "the macOS program the signing job made")
	digest := flags.String("sha256", "", "the SHA-256 the signing job verified it at")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || *file == "" {
		return errors.New("usage: nodepack verify-darwin -file program -sha256 hex")
	}
	data, err := os.ReadFile(*file)
	if err != nil {
		return err
	}
	return darwinsign.Verify(data, *digest)
}
