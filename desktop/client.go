package main

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type clientState string

const (
	clientStopped  clientState = "stopped"
	clientRunning  clientState = "running"
	clientStopping clientState = "stopping"
	clientFailed   clientState = "failed"
)

const (
	clientStopWait = 20 * time.Second
	clientLogLines = 200
	clientLineSize = 4096
)

type localClient struct {
	program  string
	args     []string
	changed  func()
	stopWait time.Duration

	mu      sync.Mutex
	state   clientState
	log     []string
	partial []byte
	child   *child
}

func newLocalClient(program string, changed func()) *localClient {
	return &localClient{program: program, args: []string{"node", "serve", "--with-app"}, changed: changed, stopWait: clientStopWait, state: clientStopped}
}

func (c *localClient) tell() { go c.changed() }

func (c *localClient) snapshot() (clientState, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state, append([]string{}, c.log...)
}

func (c *localClient) Write(data []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.partial = append(c.partial, data...)
	for {
		line, rest, found := bytes.Cut(c.partial, []byte("\n"))
		if !found && len(c.partial) < clientLineSize {
			return len(data), nil
		}
		c.log = append(c.log, strings.TrimRight(string(line), "\r"))
		c.log = c.log[max(0, len(c.log)-clientLogLines):]
		c.partial = rest
	}
}

func (c *localClient) start() error {
	defer c.tell()
	c.mu.Lock()
	for c.child != nil && c.state == clientStopping {
		stopping := c.child
		c.mu.Unlock()
		<-stopping.done
		c.settle(stopping)
		c.mu.Lock()
	}
	defer c.mu.Unlock()
	if c.child != nil {
		return nil
	}
	started, err := startChild(c, c.program, c.args...)
	if err != nil {
		c.state = clientFailed
		return err
	}
	c.child, c.state = started, clientRunning
	go func() {
		<-started.done
		c.settle(started)
	}()
	return nil
}

func (c *localClient) settle(ended *child) {
	c.mu.Lock()
	if c.child != ended {
		c.mu.Unlock()
		return
	}
	asked := c.state == clientStopping
	c.child, c.state = nil, clientStopped
	if ended.err != nil && !asked {
		c.state = clientFailed
	}
	c.mu.Unlock()
	c.tell()
}

func (c *localClient) stop() {
	c.mu.Lock()
	running := c.child
	if running == nil {
		c.mu.Unlock()
		return
	}
	c.state = clientStopping
	c.mu.Unlock()
	c.tell()
	running.end(c.stopWait)
	c.settle(running)
}

func (c *localClient) command(ctx context.Context, input string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, c.program, append([]string{"node"}, args...)...)
	hideConsole(cmd)
	cmd.Stdin, cmd.WaitDelay = strings.NewReader(input), outputWait
	var out, failure strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &failure
	if err := cmd.Run(); err != nil {
		if text := strings.TrimSpace(failure.String()); text != "" {
			return out.String(), errors.New(text)
		}
		return out.String(), err
	}
	return out.String(), nil
}
