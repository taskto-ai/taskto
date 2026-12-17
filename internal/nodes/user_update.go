package nodes

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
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
	errUpdateRequest   = errors.New("the update request is not valid")
	hashText           = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type updateRequest struct {
	Version string `json:"version"`
	Consent string `json:"consent,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
}

func (r updateRequest) legacy() bool { return r.SHA256 != "" }

func (r updateRequest) valid() bool {
	if _, ok := update.ParseVersion(r.Version); !ok {
		return false
	}
	if r.SHA256 != "" && (!hashText.MatchString(r.SHA256) || r.Consent != "") {
		return false
	}
	return r.Consent == "" || hashText.MatchString(r.Consent)
}

func decodeUpdateRequest(data []byte) (updateRequest, error) {
	var r updateRequest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&r) != nil || !r.valid() {
		return updateRequest{}, errUpdateRequest
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return updateRequest{}, errUpdateRequest
	}
	return r, nil
}

type IdleProbe struct {
	mu      sync.Mutex
	quiesce func() (func(), bool)
}

func (p *IdleProbe) Set(quiesce func() (func(), bool)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.quiesce = quiesce
}

func (p *IdleProbe) Quiesce() (func(), bool) {
	p.mu.Lock()
	fn := p.quiesce
	p.mu.Unlock()
	if fn == nil {
		return func() {}, true
	}
	return fn()
}

func startUpdater(ctx context.Context, cancel context.CancelFunc, build func(quiesce func() (func(), bool)) *nodeUpdater) (*IdleProbe, func()) {
	probe := &IdleProbe{}
	updater := build(probe.Quiesce)
	if updater == nil {
		return probe, func() {}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if updater.run(ctx) {
			cancel()
		}
	}()
	return probe, func() {
		cancel()
		<-done
	}
}

type updateTarget interface {
	Root() *os.Root
	Install(staged update.Staged, hook func(string) error) error
	Close()
}

type nodeUpdater struct {
	request  func() (updateRequest, bool, error)
	clear    func()
	program  func() (updateTarget, error)
	source   func() (update.Source, error)
	mode     func() string
	running  string
	quiesce  func() (func(), bool)
	lock     func() (func(), error)
	inCopy   func() bool
	report   func(string)
	poll     time.Duration
	every    time.Duration
	first    time.Duration
	idleWait time.Duration
	step     func(string) error
	busy     func(error) bool
	deferred bool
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
	if _, found, _ := u.request(); !found {
		return false
	}
	unlock, err := u.lock()
	if err != nil {
		return false
	}
	defer unlock()
	request, found, err := u.request()
	if !found {
		return false
	}
	if err != nil {
		u.clear()
		u.report("an update request was refused: " + err.Error())
		return false
	}
	u.deferred = false
	installed := u.install(ctx, request)
	if !u.deferred {
		u.clear()
	}
	return installed
}

func (u *nodeUpdater) install(ctx context.Context, request updateRequest) bool {
	src, err := u.source()
	if err != nil {
		u.report("the update could not start: " + err.Error())
		return false
	}
	latest, cancel := context.WithTimeout(ctx, updateCheckLimit)
	rel, err := src.Latest(latest)
	cancel()
	if err != nil {
		u.report("the update to " + request.Version + " was refused: " + err.Error())
		return false
	}
	if !request.legacy() && rel.Version != request.Version {
		u.report("an update request for " + request.Version + " was refused: the release is " + rel.Version)
		return false
	}
	if !rel.Signed && request.Consent != rel.File.SHA256 {
		u.report("an update request for " + request.Version + " was refused: the unsigned release was not confirmed")
		return false
	}
	if verdict, err := update.Judge(u.running, rel); err != nil || verdict != update.Newer {
		u.report("an update request for " + request.Version + " was refused: it is not a newer version of this release line")
		return false
	}
	return u.fulfil(ctx, src, rel)
}

func (u *nodeUpdater) fulfil(ctx context.Context, src update.Source, rel update.Release) bool {
	if !u.inCopy() {
		u.report("an update was asked for, but this node does not run the installed program: restart it by hand after the update")
		return false
	}
	target, err := u.program()
	if err != nil {
		if u.busy != nil && u.busy(err) {
			u.deferred = true
			return false
		}
		u.report("the installed program could not be opened: " + err.Error())
		return false
	}
	defer target.Close()
	staged, err := src.Stage(ctx, rel, target.Root())
	if err != nil {
		u.report("the update to " + rel.Version + " was not staged: " + err.Error())
		return false
	}
	resume, ok := u.waitQuiesce(ctx)
	if !ok {
		u.report("the update to " + rel.Version + " waits for the next request: a turn was still running")
		return false
	}
	if err := target.Install(staged, u.step); err != nil {
		resume()
		u.report("the program could not be replaced: " + err.Error())
		return false
	}
	u.report("updated to " + rel.Version + ": restarting")
	return true
}

func (u *nodeUpdater) waitQuiesce(ctx context.Context) (func(), bool) {
	deadline := time.NewTimer(u.idleWait)
	defer deadline.Stop()
	tick := time.NewTicker(u.poll)
	defer tick.Stop()
	for {
		if resume, ok := u.quiesce(); ok {
			return resume, true
		}
		select {
		case <-ctx.Done():
			return nil, false
		case <-deadline.C:
			return nil, false
		case <-tick.C:
		}
	}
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
	unlock, err := u.lock()
	if err != nil {
		u.report("the update to " + rel.Version + " waits for the next check: " + err.Error())
		return false
	}
	defer unlock()
	return u.fulfil(ctx, src, rel)
}

func offerUpdate(ctx context.Context, src update.Source, running string, checkOnly bool, out io.Writer, terminal func() bool, confirm func(string) bool) (update.Release, string, bool, error) {
	rel, err := src.Latest(ctx)
	if err != nil {
		return update.Release{}, "", false, err
	}
	verdict, err := update.Judge(running, rel)
	if err != nil {
		return update.Release{}, "", false, err
	}
	if verdict == update.Current {
		_, err = fmt.Fprintf(out, "taskto %s is the newest release.\n", running)
		return rel, "", false, err
	}
	if _, err := fmt.Fprintf(out, "taskto %s is available (this is %s).\n", rel, running); err != nil {
		return rel, "", false, err
	}
	if checkOnly {
		return rel, "", false, nil
	}
	consent := ""
	if !rel.Signed {
		if !terminal() {
			return rel, "", false, errUpdateTerminal
		}
		if _, err := fmt.Fprintln(out, "This release is not signed: its archive is checked only against SHA256SUMS, which comes from the same place."); err != nil {
			return rel, "", false, err
		}
		if !confirm("Install it anyway?") {
			return rel, "", false, errUpdateDeclined
		}
		consent = rel.File.SHA256
	}
	return rel, consent, true, nil
}

func jitterWithin(limit time.Duration) time.Duration {
	var b [4]byte
	_, _ = rand.Read(b[:])
	n := time.Duration(uint32(b[0])<<24|uint32(b[1])<<16|uint32(b[2])<<8|uint32(b[3])) % limit
	return n + time.Minute
}

func programVersion(path string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-version")
	cmd.Env = []string{}
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	version := strings.TrimSpace(string(out))
	if len(version) > 100 || strings.ContainsAny(version, "\n\x00") {
		return "", errors.New("the program printed more than a version")
	}
	return version, nil
}
