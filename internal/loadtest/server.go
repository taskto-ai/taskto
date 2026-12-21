package loadtest

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type Server struct {
	Base       string
	Version    string
	SetupToken string
	cmd        *exec.Cmd
	dir        string
	exited     chan struct{}
}

var (
	listenAddr   = regexp.MustCompile(`addr=(\S+)`)
	listenVer    = regexp.MustCompile(`version=(\S+)`)
	setupTokenRe = regexp.MustCompile(`setup_token=([A-Za-z0-9_-]{43})`)
)

type StartError struct{ Reason string }

func (e *StartError) Error() string {
	switch e.Reason {
	case "binary_missing":
		return "the server binary is not there: build it with make load or pass -bin"
	case "exited_before_listening":
		return "the server exited before it was listening"
	case "not_listening_in_time":
		return "the server was not listening after a minute"
	}
	return "the server could not be started"
}

type StartOptions struct {
	Bin        string
	Flags      []string
	PathPrefix string
}

func StartServer(ctx context.Context, opts StartOptions) (*Server, error) {
	if _, err := os.Stat(opts.Bin); err != nil {
		return nil, &StartError{Reason: "binary_missing"}
	}
	dir, err := os.MkdirTemp("", "taskto-load-")
	if err != nil {
		return nil, err
	}
	args := append([]string{"-addr", "127.0.0.1:0", "-data-dir", filepath.Join(dir, "data"), "-insecure-cookies"}, opts.Flags...)
	cmd := exec.CommandContext(ctx, opts.Bin, args...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 15 * time.Second
	path := os.Getenv("PATH")
	if opts.PathPrefix != "" {
		path = opts.PathPrefix + string(os.PathListSeparator) + path
	}
	cmd.Env = []string{"PATH=" + path, "HOME=" + dir}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, &StartError{Reason: "start_failed"}
	}
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(dir)
		return nil, &StartError{Reason: "start_failed"}
	}
	s := &Server{cmd: cmd, dir: dir, exited: make(chan struct{})}
	found := make(chan struct{})
	go func() {
		defer close(s.exited)
		scanner := bufio.NewScanner(stderr)
		scanner.Buffer(make([]byte, 64<<10), 1<<20)
		var once bool
		for scanner.Scan() {
			line := scanner.Text()
			if m := setupTokenRe.FindStringSubmatch(line); m != nil {
				s.SetupToken = m[1]
			}
			if strings.Contains(line, "taskto listening") && !once {
				if m := listenAddr.FindStringSubmatch(line); m != nil {
					s.Base = "http://" + m[1]
				}
				if m := listenVer.FindStringSubmatch(line); m != nil {
					s.Version = m[1]
				}
				once = true
				close(found)
			}
		}
		_, _ = io.Copy(io.Discard, stderr)
		_ = cmd.Wait()
	}()
	select {
	case <-found:
		return s, nil
	case <-s.exited:
		s.Stop()
		return nil, &StartError{Reason: "exited_before_listening"}
	case <-time.After(time.Minute):
		s.Stop()
		return nil, &StartError{Reason: "not_listening_in_time"}
	}
}

func (s *Server) Stop() {
	if s.cmd.Process != nil {
		_ = s.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-s.exited:
		case <-time.After(15 * time.Second):
			_ = s.cmd.Process.Kill()
			<-s.exited
		}
	}
	_ = os.RemoveAll(s.dir)
}

func (s *Server) DataDir() string { return filepath.Join(s.dir, "data") }

func (s *Server) RSSKiB() int64 {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-o", "rss=", "-p", strconv.Itoa(s.cmd.Process.Pid)).Output()
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	return n
}

type Readiness struct {
	WaitedMS int64    `json:"waited_ms"`
	Failed   []string `json:"failed"`
}

func WaitReady(ctx context.Context, c *Client, timeout time.Duration) (Readiness, error) {
	start := time.Now()
	deadline := start.Add(timeout)
	for {
		var body struct {
			Ready  bool     `json:"ready"`
			Failed []string `json:"failed"`
		}
		reply := c.Do(ctx, "GET", "/healthz/ready", nil, &body)
		if reply.Status == 200 && body.Ready {
			ready := Readiness{WaitedMS: time.Since(start).Milliseconds(), Failed: []string{}}
			for _, name := range body.Failed {
				ready.Failed = append(ready.Failed, CleanCode(name))
			}
			return ready, nil
		}
		if time.Now().After(deadline) {
			return Readiness{}, fmt.Errorf("the server was not ready after %s: /healthz/ready answered %d", timeout, reply.Status)
		}
		select {
		case <-ctx.Done():
			return Readiness{}, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}
