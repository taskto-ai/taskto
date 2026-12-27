package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const agentOutputLimit = 1 << 20

type agentProgram struct {
	path string
	dir  string
	env  []string
}

type limitedText struct{ strings.Builder }

func (t *limitedText) Write(data []byte) (int, error) {
	_, _ = t.Builder.Write(data[:min(len(data), max(0, agentOutputLimit-t.Len()))])
	return len(data), nil
}

func (a agentProgram) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, a.path, args...)
	cmd.Dir, cmd.Env, cmd.WaitDelay = a.dir, a.env, outputWait
	return cmd
}

func (a agentProgram) ask(ctx context.Context, args ...string) (out, said string, err error) {
	ctx, cancel := context.WithTimeout(ctx, agentAnswerWait)
	defer cancel()
	cmd := a.command(ctx, args...)
	aloneInGroup(cmd)
	var stdout, stderr limitedText
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	return stdout.String(), stderr.String(), err
}

func (a agentProgram) do(ctx context.Context, step agentStep) error {
	if step.terminal {
		return runOnTerminal(ctx, a, step.args)
	}
	cmd := a.command(ctx, step.args...)
	aloneInGroup(cmd)
	return cmd.Run()
}

func (a agentProgram) lines(steps []agentStep) []string {
	shown := make([]string, len(steps))
	for i, step := range steps {
		shown[i] = strings.Join(append([]string{a.path}, step.args...), " ")
	}
	return shown
}

func findAgent(name string, dirs []string) (string, agentState) {
	state := agentMissing
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			continue
		}
		path := filepath.Join(dir, name+agentSuffix)
		if trustedAgent(path) {
			return path, ""
		}
		if onlyScript(filepath.Join(dir, name)) {
			state = agentScript
		}
	}
	return "", state
}

func withSearchPath(fixed []string) []string {
	return append(fixed, filepath.SplitList(os.Getenv("PATH"))...)
}
