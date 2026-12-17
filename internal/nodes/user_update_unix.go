//go:build linux || darwin

package nodes

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"taskto.ai/taskto/internal/nodes/update"
)

const (
	UpdateAuto        = "auto"
	UpdateNotify      = "notify"
	UpdateOff         = "off"
	updateRequestName = "update.request"
	updateRequestMax  = 1024
	updateStagedName  = "taskto.new"
	updateIdleWait    = 6 * time.Hour
	updatePoll        = 5 * time.Second
	updateEvery       = 24 * time.Hour
	updateFirstWithin = time.Hour
	updateCheckLimit  = 15 * time.Minute
)

var (
	errUpdateNoProgram = errors.New("no installed program: run taskto node install first")
	errUpdateDeclined  = errors.New("not confirmed: nothing was changed")
	errUpdateTerminal  = errors.New("this release is not signed, so it asks you to confirm: run this in a terminal")
	hashText           = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type updateRequest struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
}

func (r updateRequest) valid() bool {
	_, ok := update.ParseVersion(r.Version)
	return ok && hashText.MatchString(r.SHA256)
}

func writeUpdateRequest(state *os.Root, r updateRequest) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	temp := ".update-" + rand.Text() + ".tmp"
	file, err := state.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = state.Rename(temp, updateRequestName)
	}
	if err != nil {
		_ = state.Remove(temp)
	}
	return err
}

func readUpdateRequest(state *os.Root) (updateRequest, bool, error) {
	link, err := state.Lstat(updateRequestName)
	if errors.Is(err, fs.ErrNotExist) {
		return updateRequest{}, false, nil
	}
	if err != nil || !link.Mode().IsRegular() {
		return updateRequest{}, true, errors.New("the update request is not a regular file")
	}
	file, err := state.OpenFile(updateRequestName, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return updateRequest{}, true, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > updateRequestMax || !ownedByThisUser(info) {
		return updateRequest{}, true, errors.New("the update request is not a small file of this account")
	}
	data, err := io.ReadAll(io.LimitReader(file, updateRequestMax+1))
	if err != nil {
		return updateRequest{}, true, err
	}
	var r updateRequest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&r) != nil || !r.valid() {
		return updateRequest{}, true, errors.New("the update request is not valid")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return updateRequest{}, true, errors.New("the update request is not valid")
	}
	return r, true, nil
}

type IdleProbe struct {
	mu sync.Mutex
	fn func() bool
}

func (p *IdleProbe) Set(fn func() bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fn = fn
}

func (p *IdleProbe) Idle() bool {
	p.mu.Lock()
	fn := p.fn
	p.mu.Unlock()
	return fn == nil || fn()
}

type nodeUpdater struct {
	state    *os.Root
	program  func() (*os.Root, error)
	source   func() (update.Source, error)
	mode     func() string
	running  string
	idle     func() bool
	inCopy   func() bool
	report   func(string)
	poll     time.Duration
	every    time.Duration
	first    time.Duration
	idleWait time.Duration
	step     func(string) error
}

func (u *nodeUpdater) run(ctx context.Context) bool {
	if u.running == "" {
		return false
	}
	pollTimer := time.NewTicker(u.poll)
	defer pollTimer.Stop()
	check := time.NewTimer(u.first)
	defer check.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-pollTimer.C:
			if u.serveRequest(ctx) {
				return true
			}
		case <-check.C:
			check.Reset(u.every)
			if u.checkAndInstall(ctx) {
				return true
			}
		}
	}
}

func (u *nodeUpdater) serveRequest(ctx context.Context) bool {
	request, found, err := readUpdateRequest(u.state)
	if !found {
		return false
	}
	_ = u.state.Remove(updateRequestName)
	if err != nil {
		u.report("an update request was refused: " + err.Error())
		return false
	}
	return u.install(ctx, request)
}

func (u *nodeUpdater) install(ctx context.Context, request updateRequest) bool {
	if verdict, err := update.Judge(u.running, update.Release{Version: request.Version}); err != nil || verdict != update.Newer {
		u.report("an update request for " + request.Version + " was refused: it is not a newer version of this release line")
		return false
	}
	if !u.inCopy() {
		u.report("an update was asked for, but this node does not run the installed program: restart it by hand after the update")
		return false
	}
	bin, err := u.program()
	if err != nil {
		u.report("the installed program could not be opened: " + err.Error())
		return false
	}
	defer func() { _ = bin.Close() }()
	if err := update.VerifyStaged(bin, updateStagedName, request.SHA256); err != nil {
		u.report("the new program was not installed: " + err.Error())
		return false
	}
	if !u.waitIdle(ctx) {
		u.report("the update to " + request.Version + " waits for the next request: a turn was still running")
		return false
	}
	if err := (update.Steps{Root: bin, Hook: u.step}).SwapUnix(userProgramName, updateStagedName); err != nil {
		u.report("the program could not be replaced: " + err.Error())
		return false
	}
	u.report("updated to " + request.Version + ": restarting")
	return true
}

func (u *nodeUpdater) waitIdle(ctx context.Context) bool {
	deadline := time.NewTimer(u.idleWait)
	defer deadline.Stop()
	tick := time.NewTicker(u.poll)
	defer tick.Stop()
	for !u.idle() {
		select {
		case <-ctx.Done():
			return false
		case <-deadline.C:
			return false
		case <-tick.C:
		}
	}
	return true
}

func (u *nodeUpdater) checkAndInstall(ctx context.Context) bool {
	mode := u.mode()
	if mode == UpdateOff {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, updateCheckLimit)
	defer cancel()
	src, err := u.source()
	if err != nil {
		u.report("the update check could not start: " + err.Error())
		return false
	}
	rel, err := src.Latest(ctx)
	if err != nil {
		u.report("the update check failed: " + err.Error())
		return false
	}
	verdict, err := update.Judge(u.running, rel)
	if err != nil {
		u.report("the update check refused " + rel.Version + ": " + err.Error())
		return false
	}
	if verdict != update.Newer {
		return false
	}
	if mode != UpdateAuto || !rel.Signed || !u.inCopy() {
		u.report(rel.Version + " is available: run taskto node update")
		return false
	}
	bin, err := u.program()
	if err != nil {
		u.report("the installed program could not be opened: " + err.Error())
		return false
	}
	staged, err := src.Stage(ctx, rel, bin)
	_ = bin.Close()
	if err != nil {
		u.report("the update to " + rel.Version + " was not staged: " + err.Error())
		return false
	}
	return u.install(ctx, updateRequest{Version: rel.Version, SHA256: staged.SHA256})
}

func (h userServiceHost) installedCopyRuns() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	running, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return false
	}
	installed, err := filepath.EvalSymlinks(h.programPath())
	return err == nil && running == installed
}

func productionNodeUpdater(state *NodeState, report func(string), idle func() bool) *nodeUpdater {
	h, err := productionUserServiceHost(io.Discard)
	if err != nil {
		report("updates are off: " + err.Error())
		return nil
	}
	return &nodeUpdater{
		state:   state.Root,
		program: func() (*os.Root, error) { return h.openSteps(h.backend.programSteps(), false) },
		source:  update.NewSource,
		mode: func() string {
			settings, err := LoadNodeSettings(state.Root)
			if err != nil || settings.Updates == "" {
				return UpdateAuto
			}
			return settings.Updates
		},
		running:  NodeVersion,
		idle:     idle,
		inCopy:   h.installedCopyRuns,
		report:   report,
		poll:     updatePoll,
		every:    updateEvery,
		first:    jitterWithin(updateFirstWithin),
		idleWait: updateIdleWait,
	}
}

func jitterWithin(limit time.Duration) time.Duration {
	var b [4]byte
	_, _ = rand.Read(b[:])
	n := time.Duration(uint32(b[0])<<24|uint32(b[1])<<16|uint32(b[2])<<8|uint32(b[3])) % limit
	return n + time.Minute
}

type userUpdateHost struct {
	userServiceHost
	running string
	source  func() (update.Source, error)
	confirm func(question string) bool
	step    func(string) error
}

func updateUserOn(ctx context.Context, h userUpdateHost, checkOnly bool) error {
	if h.euid() == 0 {
		return errUserRoot
	}
	if err := refuseProtectedInstall(h.marker); err != nil {
		return err
	}
	src, err := h.source()
	if err != nil {
		return err
	}
	rel, err := src.Latest(ctx)
	if err != nil {
		return err
	}
	verdict, err := update.Judge(h.running, rel)
	if err != nil {
		return err
	}
	if verdict == update.Current {
		_, err = fmt.Fprintf(h.out, "taskto %s is the newest release.\n", h.running)
		return err
	}
	if _, err := fmt.Fprintf(h.out, "taskto %s is available (this is %s).\n", rel, h.running); err != nil {
		return err
	}
	if checkOnly {
		return nil
	}
	if !rel.Signed {
		if !h.terminal() {
			return errUpdateTerminal
		}
		if _, err := fmt.Fprintln(h.out, "This release is not signed: its archive is checked only against SHA256SUMS, which comes from the same place."); err != nil {
			return err
		}
		if !h.confirm("Install it anyway?") {
			return errUpdateDeclined
		}
	}
	return h.install(ctx, src, rel)
}

func (h userUpdateHost) install(ctx context.Context, src update.Source, rel update.Release) error {
	state, err := h.openState()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	dir, err := state.Root.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	unlock, err := lockNamed(dir, installLockName, errors.New("another install, update or uninstall is running"))
	if err != nil {
		return err
	}
	defer unlock()
	bin, err := h.openSteps(h.backend.programSteps(), false)
	if errors.Is(err, fs.ErrNotExist) {
		return errUpdateNoProgram
	}
	if err != nil {
		return err
	}
	defer func() { _ = bin.Close() }()
	if _, err := bin.Lstat(userProgramName); err != nil {
		return errUpdateNoProgram
	}
	staged, err := src.Stage(ctx, rel, bin)
	if err != nil {
		return err
	}
	releaseServe, err := lockServe(dir)
	if errors.Is(err, errServeRunning) {
		if err := writeUpdateRequest(state.Root, updateRequest{Version: rel.Version, SHA256: staged.SHA256}); err != nil {
			return err
		}
		_, err = fmt.Fprintf(h.out, "Asked the running node to install %s when no turn is running (at most 6 hours). It restarts itself.\n", rel.Version)
		return err
	}
	if err != nil {
		return err
	}
	defer releaseServe()
	if err := (update.Steps{Root: bin, Hook: h.step}).SwapUnix(userProgramName, updateStagedName); err != nil {
		return err
	}
	_, err = fmt.Fprintf(h.out, "Updated to %s. The previous program is kept as %s. No node was running: start it again to use the new program.\n", rel.Version, update.PreviousName)
	return err
}

func UpdateUserNode(running string, checkOnly bool, in io.Reader, out io.Writer) error {
	h, err := productionUserServiceHost(out)
	if err != nil {
		return err
	}
	reader := bufio.NewReader(in)
	return updateUserOn(context.Background(), userUpdateHost{
		userServiceHost: h,
		running:         running,
		source:          update.NewSource,
		confirm: func(question string) bool {
			_, _ = fmt.Fprintf(out, "%s [y/N] ", question)
			line, _ := reader.ReadString('\n')
			answer := strings.ToLower(strings.TrimSpace(line))
			return answer == "y" || answer == "yes"
		},
	}, checkOnly)
}
