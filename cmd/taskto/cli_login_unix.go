//go:build linux || darwin

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/privcheck"
)

var errCLILoginUsage = errors.New("usage: taskto cli-login <claude|codex|grok> [-account n] [-config file] [-data-dir dir]")

var errCLILoginMode = errors.New("this signs in only on a server that runs its coding agents in local mode (-cli-workers local)")

type cliLogin struct {
	problems func(context.Context) []string
	run      func(cliworker.NodeSignIn) error
}

func runCLILogin(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	return cliLogin{problems: privcheck.Process{}.Problems, run: cliworker.NodeSignIn.Run}.start(ctx, args, getenv, stdout, stderr)
}

func (l cliLogin) start(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errCLILoginUsage
	}
	flags := flag.NewFlagSet("cli-login", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	number := flags.Int("account", 1, "")
	configFile := flags.String("config", "", "")
	dataDir := flags.String("data-dir", "", "")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return errCLILoginUsage
	}
	cli := cliworker.CLI(args[0])
	signIn := cliworker.NodeSignIn{CLI: cli, Number: *number, Path: getenv("PATH"), Term: getenv("TERM"), Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
	if err := signIn.Check(); err != nil {
		return err
	}
	cfg, err := serverConfig(*configFile, *dataDir, getenv, stderr)
	if err != nil {
		return err
	}
	problems := l.problems(ctx)
	if err := cfg.ResolveCLIWorkers(func() string { return "local" }); err != nil {
		return err
	}
	if cfg.CLIWorkers != "local" {
		return errCLILoginMode
	}
	if err := privcheck.Enforce("the person who signs a coding agent in", problems, cfg.UnsafePrivilegedAgents); err != nil {
		return err
	}
	if signIn.State, err = filepath.Abs(cfg.DataDir); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(signIn.State, db.FileName)); err != nil {
		return fmt.Errorf("no taskto server keeps its data in %s: give the server's own -data-dir or -config", signIn.State)
	}
	if signIn.Bin, err = exec.LookPath(string(cli)); err == nil {
		signIn.Bin, err = filepath.Abs(signIn.Bin)
	}
	if err != nil {
		return fmt.Errorf("%s is not installed where this terminal looks for programs", cli.Name())
	}
	if err := l.run(signIn); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%s finished. Go back to taskto, Settings, Coding agents, and press Check again: the account is connected only when that check says so.\n", cli.Name())
	return err
}
