package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

const (
	maxPID       = 1 << 22
	maxRecord    = 1 << 10
	killWait     = 2 * time.Second
	defaultGrace = 5 * time.Second
)

var (
	ErrRecordDamaged      = errors.New("the record of an earlier browser is damaged: remove it to start a browser")
	ErrLeftoverUnverified = errors.New("a process of an earlier browser still runs and can't be shown to be this computer's: try again, or stop it")
	ErrRecordTooLarge     = errors.New("the browser's record would be larger than it may be read back: use a shorter state directory")
	ErrBrowserInUse       = errors.New("this browser is in use by another process of this computer")
	ErrLockReplaced       = errors.New("the lock of an earlier browser was replaced while it may still run: stop it, or remove its record")
	ErrProfileInUse       = errors.New("another process uses the browser's profile: stop it, or remove the Singleton files in the profile")
	errNoProcess          = errors.New("no such process")
)

var (
	processStartOf = processStart
	sendSignal     = signalGroup
	afterTerm      = func() {}
	beforeRelease  = func() {}
	afterLock      = func(*os.Root, string) {}
	hostName       = os.Hostname
)

type procRecord struct {
	PGID    int    `json:"pgid"`
	Start   string `json:"start"`
	Boot    string `json:"boot"`
	Profile string `json:"profile"`
	Lock    string `json:"lock"`
}

type launch struct {
	lock *os.File
	root *os.Root
	id   string
	pgid int
	life *os.File
}

func recordName(kind Kind) string { return string(kind) + ".pid" }

func (d *DesktopHost) grace() time.Duration {
	if d.Grace > 0 {
		return d.Grace
	}
	return defaultGrace
}

func (d *DesktopHost) profileOf(kind Kind) string {
	if kind == Testing {
		return DesktopPaths(d.State).Testing()
	}
	return DesktopPaths(d.State).Profile()
}

func decodeRecord(raw []byte) (procRecord, bool) {
	var rec procRecord
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&rec) != nil || hasAmbiguousKey(raw) {
		return rec, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return rec, false
	}
	ok := rec.PGID > 1 && rec.PGID <= maxPID && rec.Start != "" && rec.Boot != "" && validFileID(rec.Lock)
	return rec, ok
}

func hasAmbiguousKey(raw []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		return false
	}
	seen := map[string]bool{}
	for dec.More() {
		key, err := dec.Token()
		name, isName := key.(string)
		if err != nil || !isName || seen[name] || !recordFields[name] {
			return true
		}
		seen[name] = true
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return false
		}
	}
	return false
}

var recordFields = map[string]bool{"pgid": true, "start": true, "boot": true, "profile": true, "lock": true}

func validFileID(s string) bool {
	dev, ino, ok := strings.Cut(s, ":")
	if !ok {
		return false
	}
	_, derr := strconv.ParseInt(dev, 10, 64)
	_, ierr := strconv.ParseUint(ino, 10, 64)
	return derr == nil && ierr == nil
}

func readRecord(root *os.Root, kind Kind) (procRecord, bool, error) {
	raw, err := readRegular(root, recordName(kind), maxRecord)
	if raw == nil && err == nil {
		return procRecord{}, false, nil
	}
	if err != nil {
		return procRecord{}, true, fmt.Errorf("%w: %w", ErrRecordDamaged, err)
	}
	rec, ok := decodeRecord(raw)
	if !ok {
		return procRecord{}, true, ErrRecordDamaged
	}
	return rec, true, nil
}

type groupState int

const (
	groupGone groupState = iota
	groupLive
	groupEnding
	groupUnknown
)

func groupStateOf(pgid int) groupState {
	err := sendSignal(pgid, 0)
	switch {
	case err == nil:
		return groupLive
	case errors.Is(err, syscall.ESRCH):
		return groupGone
	case errors.Is(err, syscall.EPERM):
		return unsignalledGroupState(pgid)
	}
	return groupUnknown
}

func unsignalledGroupState(pgid int) groupState {
	members, err := groupMembers(pgid)
	switch {
	case err != nil:
		return groupUnknown
	case len(members) == 0 && errors.Is(sendSignal(pgid, 0), syscall.ESRCH):
		return groupGone
	case onlyEndingMembers(members, processUID()):
		return groupEnding
	}
	return groupUnknown
}

func waitGroupEnded(pgid int, within time.Duration) bool {
	deadline := time.Now().Add(within)
	for {
		state := groupStateOf(pgid)
		if state == groupGone {
			return true
		}
		if time.Now().After(deadline) {
			return state == groupEnding
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type verdict int

const (
	verdictStale verdict = iota
	verdictOurs
	verdictLeaderless
	verdictEnding
	verdictUnknown
)

func (r procRecord) verdict() verdict {
	boot, err := bootID()
	switch {
	case err != nil:
		return verdictUnknown
	case boot != r.Boot:
		return verdictStale
	}
	switch groupStateOf(r.PGID) {
	case groupGone:
		return verdictStale
	case groupEnding:
		return verdictEnding
	case groupUnknown:
		return verdictUnknown
	}
	start, err := processStartOf(r.PGID)
	switch {
	case errors.Is(err, errNoProcess):
		return verdictLeaderless
	case err != nil:
		return verdictUnknown
	case start != r.Start:
		return verdictStale
	}
	return verdictOurs
}

func (r procRecord) reap(grace time.Duration) error {
	_ = sendSignal(r.PGID, sigTerm)
	afterTerm()
	if waitGroupEnded(r.PGID, grace) {
		return nil
	}
	switch r.verdict() {
	case verdictStale, verdictEnding:
		return nil
	case verdictLeaderless, verdictUnknown:
		return fmt.Errorf("%w: its identity could not be shown again before KILL", ErrLeftoverUnverified)
	}
	_ = sendSignal(r.PGID, sigKill)
	if !waitGroupEnded(r.PGID, killWait) {
		return fmt.Errorf("%w: the process group %d survived", ErrLeftoverUnverified, r.PGID)
	}
	return nil
}

func (d *DesktopHost) acquire(kind Kind) (*launch, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.held[kind] != nil {
		return nil, ErrBrowserInUse
	}
	root, err := d.openBase()
	if err != nil {
		return nil, err
	}
	name := string(kind) + ".lock"
	f, err := root.OpenFile(name, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		root.Close()
		return nil, err
	}
	if err := lockExclusive(f); err != nil {
		f.Close()
		root.Close()
		return nil, ErrBrowserInUse
	}
	afterLock(root, name)
	held, herr := f.Stat()
	now, nerr := root.Lstat(name)
	if herr != nil || nerr != nil || !os.SameFile(held, now) {
		f.Close()
		root.Close()
		return nil, fmt.Errorf("%s was replaced while it was locked", name)
	}
	l := &launch{lock: f, root: root, id: fileID(held)}
	if d.held == nil {
		d.held = map[Kind]*launch{}
	}
	d.held[kind] = l
	return l, nil
}

func (d *DesktopHost) LeaderGone(kind Kind, pgid int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if l := d.held[kind]; l != nil && l.pgid == pgid && l.life != nil {
		l.life.Close()
		l.life = nil
	}
}

func (d *DesktopHost) release(kind Kind) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if l := d.held[kind]; l != nil {
		delete(d.held, kind)
		if l.life != nil {
			l.life.Close()
			l.life = nil
		}
		l.lock.Close()
		l.root.Close()
	}
}

func (d *DesktopHost) claim(kind Kind) (*launch, error) {
	if runningAsRoot() {
		return nil, ErrRoot
	}
	l, err := d.acquire(kind)
	if err != nil {
		return nil, err
	}
	if err := d.sweep(l, kind); err != nil {
		d.release(kind)
		return nil, fmt.Errorf("%s browser: %w", kind, err)
	}
	return l, nil
}

func (d *DesktopHost) sweep(l *launch, kind Kind) error {
	rec, found, err := readRecord(l.root, kind)
	if !found || err != nil {
		return err
	}
	if rec.Profile != d.profileOf(kind) {
		return fmt.Errorf("%w: it names another profile", ErrRecordDamaged)
	}
	switch rec.verdict() {
	case verdictLeaderless, verdictEnding:
		if !waitGroupEnded(rec.PGID, d.grace()) {
			return fmt.Errorf("%w: its leader is gone", ErrLeftoverUnverified)
		}
	case verdictUnknown:
		return fmt.Errorf("%w: its state can't be read", ErrLeftoverUnverified)
	case verdictOurs:
		if rec.Lock != l.id {
			return ErrLockReplaced
		}
		if err := rec.reap(d.grace()); err != nil {
			return err
		}
	}
	return l.root.Remove(recordName(kind))
}

func (d *DesktopHost) StopLeftovers() error {
	if runningAsRoot() {
		return ErrRoot
	}
	var errs error
	for _, kind := range []Kind{Personal, Testing} {
		if _, err := d.claim(kind); err != nil {
			errs = errors.Join(errs, err)
			continue
		}
		d.release(kind)
	}
	return errs
}

func (d *DesktopHost) Stopped(kind Kind, pgid int) {
	d.mu.Lock()
	l := d.held[kind]
	d.mu.Unlock()
	if l == nil || l.pgid != pgid {
		return
	}
	defer d.release(kind)
	state := groupStateOf(pgid)
	if state != groupGone && (state != groupEnding || kind != Testing) {
		return
	}
	if err := l.root.Remove(recordName(kind)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return
	}
	if kind == Testing {
		_ = removeTesting(l.root)
	}
}

func removeTesting(root *os.Root) error {
	if err := privateDir(root, "testing"); err != nil {
		return err
	}
	return root.RemoveAll("testing")
}

func (d *DesktopHost) Clean(cliowner.Account) error {
	l, err := d.claim(Testing)
	if err != nil {
		return err
	}
	defer d.release(Testing)
	return removeTesting(l.root)
}

func profileLockStale(root *os.Root, dir string) (bool, error) {
	target, err := root.Readlink(dir + "/SingletonLock")
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return true, nil
	case err != nil:
		return false, ErrProfileInUse
	}
	i := strings.LastIndexByte(target, '-')
	pid, _ := strconv.Atoi(target[i+1:])
	host, _ := hostName()
	if i <= 0 || pid <= 1 || pid > maxPID || target[:i] != host {
		return false, ErrProfileInUse
	}
	if !processGone(pid) {
		return false, ErrProfileInUse
	}
	return true, nil
}

func clearProfileLocks(root *os.Root, dir string) error {
	if _, err := root.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if stale, err := profileLockStale(root, dir); !stale {
		return err
	}
	for _, name := range []string{"SingletonLock", "SingletonSocket", "SingletonCookie"} {
		if err := root.Remove(dir + "/" + name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

var watcherLag string

func gateScript(gateFD, lifeFD int) string {
	var closes strings.Builder
	for fd := 3; fd < gateFD; fd++ {
		fmt.Fprintf(&closes, "exec %d<&-; ", fd)
	}
	return fmt.Sprintf(`read -r _ <&%[1]d || exit 1; exec %[1]d<&-; trap '' TERM; ( %[4]s%[3]swhile read -r _; do :; done <&%[2]d; kill -9 0 ) & trap - TERM; exec %[2]d<&-; exec /usr/bin/env -i "$@"`, gateFD, lifeFD, closes.String(), watcherLag)
}

func gatedCommand(gateFD, lifeFD int, env, argv []string) []string {
	shell := append([]string{"/bin/sh", "-c", gateScript(gateFD, lifeFD), "sh"}, env...)
	return append(shell, argv...)
}

func (d *DesktopHost) run(l *launch, kind Kind, p Paths, argv, env []string, extra []*os.File, stillNamed func() error) (*exec.Cmd, error) {
	gateR, gateW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer gateW.Close()
	lifeR, lifeW, err := os.Pipe()
	if err != nil {
		gateR.Close()
		return nil, err
	}
	shell := gatedCommand(3+len(extra), 4+len(extra), env, argv)
	cmd := exec.CommandContext(context.Background(), shell[0], shell[1:]...)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	cmd.Dir = p.Home()
	cmd.ExtraFiles = append(append([]*os.File(nil), extra...), gateR, lifeR)
	NewSession(cmd)
	err = cmd.Start()
	gateR.Close()
	lifeR.Close()
	if err != nil {
		lifeW.Close()
		return nil, err
	}
	err = stillNamed()
	if err == nil {
		err = d.publish(l, kind, cmd.Process.Pid, gateW)
	}
	if err != nil {
		lifeW.Close()
		_ = signalGroup(cmd.Process.Pid, sigKill)
		_ = cmd.Wait()
		return nil, err
	}
	l.life = lifeW
	return cmd, nil
}

func (d *DesktopHost) publish(l *launch, kind Kind, pgid int, gate *os.File) error {
	start, err := processStartOf(pgid)
	if err != nil {
		return err
	}
	boot, err := bootID()
	if err != nil {
		return err
	}
	b, err := json.Marshal(procRecord{PGID: pgid, Start: start, Boot: boot, Profile: d.profileOf(kind), Lock: l.id})
	if err != nil {
		return err
	}
	if len(b) > maxRecord {
		return ErrRecordTooLarge
	}
	if err := atomicWrite(l.root, recordName(kind), b); err != nil {
		return err
	}
	beforeRelease()
	if _, err := gate.Write([]byte("\n")); err != nil {
		return err
	}
	l.pgid = pgid
	return nil
}
