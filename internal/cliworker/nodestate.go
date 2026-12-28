package cliworker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/nodejobs"
)

const (
	tombstoneLife = 15 * time.Minute
	maxTombstones = 1024
	nodeMaxTurns  = 3
	workFD        = 3
)

var nodeStopWait = 10 * time.Second

var openRaceForTest func(stage string)

func raceForTest(stage string) {
	if f := openRaceForTest; f != nil {
		f(stage)
	}
}

var (
	ErrStopped   = errors.New("this turn was stopped before it started")
	ErrNodeState = errors.New("the computer's pairing state is damaged")
	ErrNotNode   = errors.New("this worker is not a paired computer's")
	errNodeDir   = errors.New("the folder for this conversation could not be opened")
	errUnbound   = errors.New("no account is paired yet")

	pairingPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

type NodeMode struct {
	Paired          cliowner.Account
	StateDir        string
	WorkDir         string
	AllowUnprompted bool
	Relay           ToolRelay
	Trust           func(path string) string
	Now             func() time.Time
	Grace           time.Duration
	Timer           func(time.Duration) (<-chan time.Time, func())
	Hold            func() func()
	MaxUpload       int64
	MaxStaging      int64
	UploadSweep     time.Duration
	Jobs            *nodejobs.Engine
	Refuse          nodeactivity.Holding
}

type nodePair struct {
	User     int64      `json:"user"`
	Identity string     `json:"identity"`
	Pairing  string     `json:"pairing,omitempty"`
	Earlier  []nodePair `json:"earlier,omitempty"`
}

func (p nodePair) of(a cliowner.Account) bool { return p.User == a.User && p.Identity == a.Identity }

func (p nodePair) valid() bool {
	return p.User > 0 && cliowner.IsIdentity(p.Identity) && (p.Pairing == "" || pairingPattern.MatchString(p.Pairing)) &&
		!slices.ContainsFunc(p.Earlier, func(e nodePair) bool { return e.Pairing == "" || len(e.Earlier) > 0 || !e.valid() })
}

type tombKey struct {
	user int64
	id   string
}

type nodeLock struct {
	once sync.Once
	ch   chan struct{}
}

func (l *nodeLock) gate() chan struct{} {
	l.once.Do(func() { l.ch = make(chan struct{}, 1) })
	return l.ch
}

func (l *nodeLock) Lock() { l.gate() <- struct{}{} }

func (l *nodeLock) Unlock() { <-l.gate() }

func (l *nodeLock) LockContext(ctx context.Context) error {
	select {
	case l.gate() <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type nodeState struct {
	transfer    func(http.ResponseWriter, *http.Request, int64, string)
	busy        map[int64]bool
	stopFiles   context.CancelFunc
	uploads     *uploadBook
	stopUploads func()

	openWork func(int64) (*os.File, string, error)
	denied   string
	run      func(context.Context, *Turn, string) Event
	record   func(string) error
	mu       nodeLock
	state    string
	root     *os.Root
	realWork string
	pairing  string
	bound    *nodePair
	broken   bool
	tombs    map[tombKey]time.Time
	ended    map[tombKey]time.Time
	store    endedStore
	allow    bool
	relay    ToolRelay
	now      func() time.Time
	boot     string
	versions versionState
	grace    time.Duration
	timer    func(time.Duration) (<-chan time.Time, func())
	hold     func() func()
	jobs     *nodejobs.Engine
	refuse   nodeactivity.Holding
	login    func(context.Context, *Login, string)
	helper   func(context.Context, helperRequest, helperStreams) error
}

func openNodeState(m NodeMode) (*nodeState, error) {
	if !filepath.IsAbs(m.StateDir) || !filepath.IsAbs(m.WorkDir) {
		return nil, errors.New("cliworker: a paired computer's state and work folders must be absolute paths")
	}
	if err := os.MkdirAll(m.StateDir, 0o700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(m.WorkDir, 0o700); err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(m.WorkDir)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(real)
	if err != nil {
		return nil, err
	}
	ns := &nodeState{state: m.StateDir, root: root, realWork: real, tombs: map[tombKey]time.Time{}, allow: m.AllowUnprompted, relay: m.Relay, now: m.Now, grace: m.Grace, timer: m.Timer, boot: randomBoot(), uploads: newUploadBook(m), hold: m.Hold, jobs: m.Jobs, refuse: m.Refuse}
	if ns.now == nil {
		ns.now = time.Now
	}
	if ns.grace <= 0 {
		ns.grace = defaultGrace
	}
	if ns.timer == nil {
		ns.timer = realTimer
	}
	ns.loadEnded(endedFile(m.StateDir))
	if ns.pairing, err = ns.loadPairing(); err != nil {
		_ = root.Close()
		return nil, err
	}
	switch raw, err := os.ReadFile(ns.identityFile()); {
	case err == nil:
		var p nodePair
		if json.Unmarshal(raw, &p) != nil || !p.valid() {
			ns.broken = true
			break
		}
		ns.bound = &p
		if p.Pairing != "" {
			ns.pairing = p.Pairing
		}
	case !errors.Is(err, fs.ErrNotExist) || present(ns.pairedFile()):
		ns.broken = true
	}
	if err := ns.follow(m.Paired); err != nil {
		_ = root.Close()
		return nil, err
	}
	return ns, nil
}

func (ns *nodeState) follow(a cliowner.Account) error {
	switch {
	case !a.Valid() || ns.broken:
		return nil
	case ns.bound == nil:
		return ns.bind(a)
	case ns.bound.of(a):
		return nil
	}
	next := nodePair{User: a.User, Identity: a.Identity}
	for _, p := range append(ns.bound.Earlier, nodePair{User: ns.bound.User, Identity: ns.bound.Identity, Pairing: ns.pairing}) {
		if p.of(a) {
			next.Pairing = p.Pairing
		} else {
			next.Earlier = append(next.Earlier, p)
		}
	}
	if next.Pairing == "" {
		id, err := newPairingID()
		if err != nil {
			return err
		}
		next.Pairing = id
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := ns.forgetEnded(); err != nil {
		return err
	}
	if err := writeDurably(ns.state, ns.identityFile(), raw); err != nil {
		return err
	}
	ns.bound, ns.pairing = &next, next.Pairing
	return nil
}

func newPairingID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func randomBoot() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (ns *nodeState) identityFile() string { return filepath.Join(ns.state, "identity") }

func (ns *nodeState) pairedFile() string { return filepath.Join(ns.state, "paired") }

func present(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

func (ns *nodeState) loadPairing() (string, error) {
	path := filepath.Join(ns.state, "pairing-id")
	raw, err := os.ReadFile(filepath.Clean(path))
	if err == nil {
		if id := string(raw); pairingPattern.MatchString(id) {
			return id, nil
		}
		return "", ErrNodeState
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if present(ns.identityFile()) || present(ns.pairedFile()) {
		return "", ErrNodeState
	}
	id, err := newPairingID()
	if err != nil {
		return "", err
	}
	if err := createExclusive(path, []byte(id)); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return ns.loadPairing()
		}
		return "", err
	}
	return id, nil
}

func createExclusive(path string, data []byte) error {
	path = filepath.Clean(path)
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	_, werr := f.Write(data)
	serr := errors.Join(f.Sync(), fault("filesync", path))
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		return err
	}
	if err := os.Link(tmp, path); err != nil {
		return err
	}
	if err := syncDir(filepath.Dir(path)); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func (ns *nodeState) access(a cliowner.Account) error {
	switch {
	case ns.broken:
		return ErrNodeState
	case ns.bound == nil:
		return errUnbound
	case !ns.bound.of(a):
		return ErrUnknownAccount
	}
	return nil
}

func (ns *nodeState) bind(a cliowner.Account) error {
	if ns.bound != nil {
		return nil
	}
	p := nodePair{User: a.User, Identity: a.Identity}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := createExclusive(ns.identityFile(), raw); err != nil {
		return err
	}
	if err := createExclusive(ns.pairedFile(), nil); err != nil {
		_ = os.Remove(ns.identityFile())
		return err
	}
	ns.bound = &p
	return nil
}

func (ns *nodeState) openConversation(conversation int64) (*os.File, string, error) {
	if ns.openWork != nil {
		return ns.openWork(conversation)
	}
	f, path, err := ns.open(conversation, true)
	if err != nil {
		slog.Warn("cliworker: opening a conversation's folder", "err", err)
		return nil, "", errNodeDir
	}
	return f, path, nil
}

func (ns *nodeState) open(conversation int64, create bool) (*os.File, string, error) {
	if create {
		if err := ns.root.Mkdir(ns.pairing, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, "", err
		}
	}
	pairingInfo, err := ns.root.Lstat(ns.pairing)
	if err != nil {
		return nil, "", err
	}
	raceForTest("pairing")
	sub, err := ns.root.OpenRoot(ns.pairing)
	if err != nil {
		return nil, "", err
	}
	defer sub.Close()
	self, err := sub.Open(".")
	if err != nil {
		return nil, "", err
	}
	selfInfo, err := self.Stat()
	_ = self.Close()
	if err != nil || !os.SameFile(pairingInfo, selfInfo) {
		return nil, "", errors.New("the pairing folder changed while it was opened")
	}
	name := "c" + strconv.FormatInt(conversation, 10)
	if create {
		if err := sub.Mkdir(name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, "", err
		}
	}
	info, err := sub.Lstat(name)
	if err != nil {
		return nil, "", err
	}
	if !info.IsDir() {
		return nil, "", errNodeDir
	}
	raceForTest("conversation")
	f, err := sub.Open(name)
	if err != nil {
		return nil, "", err
	}
	held, err := f.Stat()
	if err != nil || !held.IsDir() || !os.SameFile(info, held) {
		_ = f.Close()
		return nil, "", errors.New("the conversation folder changed while it was opened")
	}
	return f, filepath.Join(ns.realWork, ns.pairing, name), nil
}

func (ns *nodeState) stoppedBefore(k tombKey) bool {
	exp, ok := ns.tombs[k]
	return ok && ns.now().Before(exp)
}

func (ns *nodeState) tombstone(k tombKey) error {
	now := ns.now()
	if _, ok := ns.tombs[k]; !ok && len(ns.tombs) >= maxTombstones {
		for old, exp := range ns.tombs {
			if !now.Before(exp) {
				delete(ns.tombs, old)
			}
		}
		if len(ns.tombs) >= maxTombstones {
			return ErrBusy
		}
	}
	ns.tombs[k] = now.Add(tombstoneLife)
	return nil
}

func (n *nodeState) refuses(tool string, input json.RawMessage, work string) bool {
	return n != nil && touchesState(tool, input, work, n.denied)
}
