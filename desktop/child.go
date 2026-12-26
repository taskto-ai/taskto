package main

import (
	"context"
	"io"
	"os/exec"
	"time"
)

const outputWait = 2 * time.Second

type child struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	done  chan struct{}
	err   error
}

func startChild(output, errors io.Writer, program string, args ...string) (*child, error) {
	cmd := exec.CommandContext(context.Background(), program, args...)
	hideConsole(cmd)
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = output, errors, outputWait
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, err
	}
	c := &child{cmd: cmd, stdin: stdin, done: make(chan struct{})}
	go func() {
		defer close(c.done)
		c.err = cmd.Wait()
	}()
	return c, nil
}

func (c *child) ended() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *child) order(line string) {
	_, _ = io.WriteString(c.stdin, line+"\n")
}

func (c *child) end(within time.Duration) {
	_ = c.stdin.Close()
	select {
	case <-c.done:
		return
	case <-time.After(within):
	}
	_ = c.cmd.Process.Kill()
	select {
	case <-c.done:
	case <-time.After(outputWait + time.Second):
	}
}
