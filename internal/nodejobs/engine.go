package nodejobs

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

type Launcher func(exe string, args, env []string) (*exec.Cmd, <-chan struct{}, error)

type Config struct {
	Root   string
	Exe    string
	Env    []string
	Hold   func() func()
	Now    func() time.Time
	Scope  string
	Poll   time.Duration
	Launch Launcher
}

type Request struct {
	ID           string
	User         int64
	Conversation int64
	Command      string
	Dir          string
	Deadline     int64
}

type Engine struct {
	cfg Config

	startMu sync.Mutex

	mu      sync.Mutex
	release func()
	closed  bool
	stop    chan struct{}
	done    chan struct{}
}

func New(cfg Config) (*Engine, error) {
	if !filepath.IsAbs(cfg.Root) || !filepath.IsAbs(cfg.Exe) {
		return nil, errors.New("nodejobs: the jobs folder and the program must be absolute paths")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Poll <= 0 {
		cfg.Poll = 5 * time.Second
	}
	if cfg.Launch == nil {
		cfg.Launch = launch
	}
	if err := os.MkdirAll(cfg.Root, 0o700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(cfg.Root)
	if err != nil || !info.IsDir() {
		return nil, errors.New("nodejobs: the jobs folder is not a folder")
	}
	e := &Engine{cfg: cfg, stop: make(chan struct{}), done: make(chan struct{})}
	e.prune()
	e.refresh()
	go e.watch()
	return e, nil
}

func (e *Engine) Close() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.closed = true
	close(e.stop)
	e.mu.Unlock()
	<-e.done
	e.mu.Lock()
	if e.release != nil {
		e.release()
		e.release = nil
	}
	e.mu.Unlock()
}

func (e *Engine) watch() {
	defer close(e.done)
	tick := time.NewTicker(e.cfg.Poll)
	defer tick.Stop()
	for {
		select {
		case <-e.stop:
			return
		case <-tick.C:
			e.refresh()
		}
	}
}

func (e *Engine) refresh() {
	live := e.live() > 0
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.cfg.Hold == nil {
		return
	}
	switch {
	case live && e.release == nil:
		e.release = e.cfg.Hold()
	case !live && e.release != nil:
		e.release()
		e.release = nil
	}
}

func (e *Engine) dir(id string) string { return filepath.Join(e.cfg.Root, id) }

func (e *Engine) ids() []string {
	entries, err := os.ReadDir(e.cfg.Root)
	if err != nil {
		return nil
	}
	var ids []string
	for _, entry := range entries {
		if entry.IsDir() && ValidID(entry.Name()) {
			ids = append(ids, entry.Name())
		}
	}
	return ids
}

func (e *Engine) live() int {
	n := 0
	for _, id := range e.ids() {
		if info, err := e.get(id, 0); err == nil && !info.Status.Over() {
			n++
		}
	}
	return n
}

func (e *Engine) prune() {
	cutoff := e.cfg.Now().Add(-keepEnded).UnixMilli()
	for _, id := range e.ids() {
		dir := e.dir(id)
		info, err := e.get(id, 0)
		if err == nil && (!info.Status.Over() || info.Ended > cutoff) {
			continue
		}
		if fi, serr := os.Stat(dir); err != nil && serr == nil && fi.ModTime().UnixMilli() > cutoff {
			continue
		}
		_ = os.RemoveAll(dir)
	}
}

func (e *Engine) Start(req Request) (Info, error) {
	now := e.cfg.Now()
	spec := Spec{
		ID: req.ID, User: req.User, Conversation: req.Conversation, Command: req.Command, Dir: req.Dir,
		Env: append(slices.Clone(e.cfg.Env), "TASKTO_JOB="+req.ID), Deadline: req.Deadline, Keep: OutputCap,
	}
	if err := spec.Check(now); err != nil {
		return Info{}, err
	}
	e.startMu.Lock()
	defer e.startMu.Unlock()
	dir := e.dir(spec.ID)
	if known, err := readSpec(dir); err == nil {
		if known.User != spec.User || known.Conversation != spec.Conversation || known.Command != spec.Command {
			return Info{}, ErrExists
		}
		return e.get(spec.ID, TailMax)
	}
	e.prune()
	if e.live() >= MaxRunning {
		return Info{}, ErrLimit
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return Info{}, fmt.Errorf("%w: %w", ErrStart, err)
	}
	if err := writeJSON(filepath.Join(dir, specName), spec); err != nil {
		_ = os.RemoveAll(dir)
		return Info{}, fmt.Errorf("%w: %w", ErrStart, err)
	}
	if err := e.spawn(dir, spec.ID); err != nil {
		_ = os.RemoveAll(dir)
		return Info{}, fmt.Errorf("%w: %w", ErrStart, err)
	}
	e.refresh()
	return e.get(spec.ID, TailMax)
}

func (e *Engine) spawn(dir, id string) error {
	args := []string{SuperviseArg, dir}
	if e.cfg.Scope != "" {
		scoped := append([]string{"--user", "--scope", "--quiet", "--collect", "--unit=taskto-job-" + id, "--", e.cfg.Exe}, args...)
		if e.launchAndWait(dir, e.cfg.Scope, scoped, scopeEnvironment(e.cfg.Env)) == nil {
			return nil
		}
	}
	return e.launchAndWait(dir, e.cfg.Exe, args, e.cfg.Env)
}

func scopeEnvironment(base []string) []string {
	env := slices.Clone(base)
	for _, name := range []string{"XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"} {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return env
}

var errNotStarted = errors.New("the supervisor wrote no state")

func (e *Engine) launchAndWait(dir, exe string, args, env []string) error {
	_, exited, err := e.cfg.Launch(exe, args, env)
	if err != nil {
		return err
	}
	timeout := time.After(startWait)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := readState(dir); err == nil {
			return nil
		}
		select {
		case <-exited:
			if _, err := readState(dir); err == nil {
				return nil
			}
			return errNotStarted
		case <-timeout:
			return errNotStarted
		case <-tick.C:
		}
	}
}

func (e *Engine) Get(id string, tail int) (Info, error) { return e.get(id, tail) }

func (e *Engine) get(id string, tail int) (Info, error) {
	if !ValidID(id) {
		return Info{}, ErrNotFound
	}
	dir := e.dir(id)
	spec, err := readSpec(dir)
	if err != nil {
		return Info{}, ErrNotFound
	}
	state, err := readState(dir)
	if errors.Is(err, os.ErrNotExist) {
		return e.unstarted(dir, spec, tail)
	}
	if err != nil {
		return Info{}, err
	}
	if state.Status == Running && !lockHeld(filepath.Join(dir, lockName)) {
		if again, err := readState(dir); err == nil {
			state = again
		}
		if state.Status == Running {
			state.Status, state.Ended = Lost, e.cfg.Now().UnixMilli()
			if err := writeState(dir, state); err != nil {
				return Info{}, err
			}
		}
	}
	return e.describe(dir, spec, state, tail)
}

func (e *Engine) unstarted(dir string, spec Spec, tail int) (Info, error) {
	fi, err := os.Stat(filepath.Join(dir, specName))
	if err != nil {
		return Info{}, ErrNotFound
	}
	state := State{Status: Running, Started: fi.ModTime().UnixMilli()}
	if e.cfg.Now().Sub(fi.ModTime()) > 2*startWait {
		state.Status, state.Ended = Lost, e.cfg.Now().UnixMilli()
		if err := writeState(dir, state); err != nil {
			return Info{}, err
		}
	}
	return e.describe(dir, spec, state, tail)
}

func (e *Engine) describe(dir string, spec Spec, state State, tail int) (Info, error) {
	text, size, err := readTail(dir, min(tail, TailMax))
	if err != nil {
		return Info{}, err
	}
	return Info{
		ID: spec.ID, Conversation: spec.Conversation, Status: state.Status, Started: state.Started, Ended: state.Ended,
		Exit: state.Exit, Truncated: state.Truncated, Size: min(size, OutputCap), Tail: text,
	}, nil
}

func (e *Engine) Stop(id string) (Info, error) {
	info, err := e.get(id, TailMax)
	if err != nil || info.Status.Over() {
		return info, err
	}
	marker, err := os.OpenFile(filepath.Join(e.dir(id), stopName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	switch {
	case err == nil:
		_ = marker.Close()
	case !errors.Is(err, os.ErrExist):
		return Info{}, err
	}
	timeout := time.After(stopWait)
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-timeout:
			return e.get(id, TailMax)
		case <-tick.C:
			if info, err = e.get(id, TailMax); err != nil || info.Status.Over() {
				e.refresh()
				return info, err
			}
		}
	}
}

func (e *Engine) List(user int64) ([]Info, error) {
	var out []Info
	for _, id := range e.ids() {
		spec, err := readSpec(e.dir(id))
		if err != nil || spec.User != user {
			continue
		}
		if info, err := e.get(id, 0); err == nil {
			out = append(out, info)
		}
	}
	slices.SortFunc(out, func(a, b Info) int {
		switch {
		case a.Started > b.Started:
			return -1
		case a.Started < b.Started:
			return 1
		}
		return 0
	})
	if len(out) > MaxListed {
		out = out[:MaxListed]
	}
	return out, nil
}

func (e *Engine) Owner(id string) (int64, error) {
	if !ValidID(id) {
		return 0, ErrNotFound
	}
	spec, err := readSpec(e.dir(id))
	if err != nil {
		return 0, ErrNotFound
	}
	return spec.User, nil
}
