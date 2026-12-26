package main

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"time"

	"taskto.ai/taskto/internal/nodeactivity"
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

	mu       sync.Mutex
	state    clientState
	log      []string
	problem  string
	child    *child
	activity *nodeactivity.Report
	refusal  nodeactivity.Refusal
	holds    int
	agreed   bool
	answer   chan nodeactivity.HoldReply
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

type lines struct {
	partial []byte
	take    func(line string)
}

func (l *lines) Write(data []byte) (int, error) {
	l.partial = append(l.partial, data...)
	for {
		line, rest, found := bytes.Cut(l.partial, []byte("\n"))
		if !found && len(l.partial) < clientLineSize {
			return len(data), nil
		}
		l.take(strings.TrimRight(string(line), "\r"))
		l.partial = rest
	}
}

func (c *localClient) note(line string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.log = append(c.log, line)
	c.log = c.log[max(0, len(c.log)-clientLogLines):]
}

func (c *localClient) fault(line string) {
	c.note(line)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.problem = line
}

func (c *localClient) lastFault() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.problem
}

func (c *localClient) hear(line string) {
	if reply, found := nodeactivity.ParseHoldReply(line); found {
		c.answered(reply)
		return
	}
	if refusal, found := nodeactivity.ParseRefusal(line); found {
		c.mu.Lock()
		c.refusal = refusal
		c.mu.Unlock()
		c.tell()
		return
	}
	report, found := nodeactivity.Parse(line)
	if !found {
		c.note(line)
		return
	}
	c.mu.Lock()
	c.activity = &report
	c.mu.Unlock()
	c.tell()
}

func (c *localClient) doing() *nodeactivity.Report {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.activity
}

func (c *localClient) refuses() nodeactivity.Refusal {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.refusal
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
	c.problem, c.agreed = "", false
	started, err := startChild(&lines{take: c.hear}, &lines{take: c.fault}, c.program, c.args...)
	if err != nil {
		c.state, c.problem = clientFailed, errClient.Error()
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
	c.child, c.state, c.activity, c.refusal = nil, clientStopped, nil, nodeactivity.RefusesNothing
	if ended.err != nil && !asked {
		c.state = clientFailed
	}
	c.mu.Unlock()
	c.tell()
}

func (c *localClient) endsForGood() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.agreed = c.child != nil
}

func (c *localClient) stop() {
	c.mu.Lock()
	running := c.child
	if running == nil {
		c.mu.Unlock()
		return
	}
	first, agreed := c.state != clientStopping, c.agreed
	c.state = clientStopping
	c.mu.Unlock()
	c.tell()
	if first && agreed {
		running.order(nodeactivity.EndOrder)
	}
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
		return out.String(), errClient
	}
	return out.String(), nil
}
