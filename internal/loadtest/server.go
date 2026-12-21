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
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Server struct {
	Base       string
	Version    string
	SetupToken string
	mu         sync.Mutex
	cmd        *exec.Cmd
	dir        string
	exited     chan struct{}
	opts       StartOptions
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
	return StartServerIn(ctx, opts, dir)
}

func StartServerIn(ctx context.Context, opts StartOptions, dir string) (*Server, error) {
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
	s := &Server{cmd: cmd, dir: dir, exited: make(chan struct{}), opts: opts}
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

var killWait = 15 * time.Second

func (s *Server) Kill() {
	_ = s.cmd.Process.Kill()
	select {
	case <-s.exited:
	case <-time.After(killWait):
	}
}

func (s *Server) Dir() string { return s.dir }

func (s *Server) DataDir() string { return filepath.Join(s.dir, "data") }

func (s *Server) pid() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cmd.Process.Pid
}

func psOutput(args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", args...).Output()
	if err != nil {
		return ""
	}
	return string(out)
}

func (s *Server) RSSKiB() int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(psOutput("-o", "rss=", "-p", strconv.Itoa(s.pid()))), 10, 64)
	return n
}

func (s *Server) ChildrenRSSKiB() int64 {
	pid := strconv.Itoa(s.pid())
	var total int64
	for _, line := range strings.Split(psOutput("-axo", "ppid=,rss="), "\n") {
		if fields := strings.Fields(line); len(fields) == 2 && fields[0] == pid {
			n, _ := strconv.ParseInt(fields[1], 10, 64)
			total += n
		}
	}
	return total
}

func (s *Server) Restart(ctx context.Context, kill bool) error {
	port := strings.TrimPrefix(s.Base, "http://")
	if kill {
		s.Kill()
	} else {
		_ = s.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-s.exited:
		case <-time.After(30 * time.Second):
			s.Kill()
		}
	}
	next, err := StartServerIn(ctx, StartOptions{Bin: s.opts.Bin, Flags: append(slices.Clone(s.opts.Flags), "-addr", port), PathPrefix: s.opts.PathPrefix}, s.dir)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cmd, s.exited = next.cmd, next.exited
	return nil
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
