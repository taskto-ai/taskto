package cliworker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const defaultGrace = 10 * time.Minute

const maxRecordBytes = 512

var recordWait = 5 * time.Second

var recordRetry = 250 * time.Millisecond

const loginRetryWait = time.Second

var recordNamePattern = regexp.MustCompile(`^(turn|login)-[A-Za-z0-9_-]{1,80}-[0-9]+\.pid$`)

type TunnelState interface {
	State() (up bool, seq uint64)
	Changed() <-chan struct{}
	Stopped() <-chan struct{}
	NoGrant() <-chan struct{}
}

func realTimer(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTimer(d)
	return t.C, func() { t.Stop() }
}

func (w *Worker) nodeRecord(kind, name string) string {
	if w.node == nil {
		return ""
	}
	return filepath.Join(w.stateDir(), fmt.Sprintf("%s-%s-%d.pid", kind, name, w.recordSeq.Add(1)))
}

func publishRecord(req helperRequest) error {
	if req.Record == "" {
		return nil
	}
	if !recordNamePattern.MatchString(filepath.Base(req.Record)) || filepath.Dir(req.Record) != filepath.Join(req.LayoutRoot, ".worker") {
		return errors.New("invalid record")
	}
	pid := os.Getpid()
	start, err := startTime(pid)
	if err != nil {
		return fmt.Errorf("reading the process start time: %w", err)
	}
	return createExclusive(req.Record, []byte(nodeRecordLine(bootID(), pid, start)))
}

func nodeRecordLine(boot string, pid int, start string) string {
	if boot == "" {
		boot = "-"
	}
	return boot + " " + strconv.Itoa(pid) + " " + start + "\n"
}

func (w *Worker) waitGroupGone(pgid int, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for w.groupAlive(pgid) {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
	return true
}

type groupChecker func(int) bool

func (w *Worker) setGroupCheck(check groupChecker) groupChecker {
	var next *groupChecker
	if check != nil {
		next = &check
	}
	if old := w.groupCheck.Swap(next); old != nil {
		return *old
	}
	return nil
}

func (w *Worker) groupAlive(pgid int) bool {
	if check := w.groupCheck.Load(); check != nil {
		return (*check)(pgid)
	}
	return groupExists(pgid)
}

func (w *Worker) groupHeld(t *Turn) bool {
	t.mu.Lock()
	pgid, released := t.pgid, t.released
	t.mu.Unlock()
	return !released && pgid > 1 && w.groupAlive(pgid)
}

func (w *Worker) dropRecord(t *Turn, record string, pgid int) {
	if gone, _ := w.removeRecord(record, pgid); gone {
		t.releaseGroup()
	}
}

func (w *Worker) awaitFinishedLogin(ctx context.Context, key loginKey) {
	if w.node == nil {
		return
	}
	w.mu.Lock()
	old := w.logins[key]
	w.mu.Unlock()
	if old == nil || !old.Info().State.Final() || old.ended() {
		return
	}
	select {
	case <-old.Done():
	case <-ctx.Done():
	case <-time.After(w.cfg.StopGrace + loginRetryWait):
	}
}

func (w *Worker) recordName(record string) (string, bool) {
	name := filepath.Base(record)
	return name, recordNamePattern.MatchString(name) && filepath.Dir(record) == w.stateDir()
}

type holdsRecord struct{}

func (w *Worker) holdRecord(ctx context.Context, record string, pgid int) {
	if w.node != nil && ctx.Value(holdsRecord{}) != nil {
		w.holdUntilRecordGone(record, pgid)
		return
	}
	w.removeRecord(record, pgid)
}

func (w *Worker) holdUntilRecordGone(record string, pgid int) {
	for {
		_, removed := w.removeRecord(record, pgid)
		if removed || w.node == nil {
			return
		}
		if _, ok := w.recordName(record); !ok || w.shuttingDown() {
			return
		}
		time.Sleep(recordRetry)
	}
}

func (w *Worker) shuttingDown() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.closed
}

func (w *Worker) removeRecord(record string, pgid int) (groupGone, removed bool) {
	name, ok := w.recordName(record)
	if !ok {
		return false, false
	}
	if !w.waitGroupGone(pgid, recordWait) {
		slog.Error("cliworker: a CLI's process group outlived its run; its record stays for the next start", "record", filepath.Base(record))
		return false, false
	}
	root, err := os.OpenRoot(w.stateDir())
	if err != nil {
		return true, errors.Is(err, fs.ErrNotExist)
	}
	defer root.Close()
	err = root.Remove(name)
	return true, err == nil || errors.Is(err, fs.ErrNotExist)
}

func (w *Worker) forgetAfterKeep(id string, t *Turn) {
	time.AfterFunc(w.cfg.Keep, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.turns[id] != t {
			return
		}
		if w.node != nil && w.groupHeld(t) {
			w.forgetAfterKeep(id, t)
			return
		}
		delete(w.turns, id)
	})
}

func (w *Worker) sweepNodeRecords() error {
	dir := w.stateDir()
	temps, err := entriesMatching(dir, func(name string) bool { return strings.HasPrefix(name, ".new-") })
	if err != nil {
		return fmt.Errorf("cliworker: looking for the CLIs an earlier worker left running: %w", err)
	}
	for _, t := range temps {
		_ = os.Remove(t)
	}
	records, err := entriesWithSuffix(dir, ".pid")
	if err != nil {
		return fmt.Errorf("cliworker: looking for the CLIs an earlier worker left running: %w", err)
	}
	boot := bootID()
	for _, rec := range records {
		pgid, err := readNodeRecord(rec, boot)
		if err != nil {
			return fmt.Errorf("cliworker: reading what an earlier worker left running: %w", err)
		}
		if pgid == 0 {
			_ = os.Remove(rec)
			continue
		}
		slog.Warn("cliworker: stopping a CLI left running by an earlier worker", "pgid", pgid, "record", filepath.Base(rec))
		if err := signalGroup(pgid, sigKill); err != nil {
			return fmt.Errorf("cliworker: stopping what an earlier worker left running: %w", err)
		}
		if !w.waitGroupGone(pgid, recordWait) {
			return errors.New("cliworker: a CLI an earlier worker left running did not stop")
		}
		_ = os.Remove(rec)
	}
	return nil
}

func readNodeRecord(path, boot string) (int, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, nil
	}
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return 0, err
	}
	defer f.Close()
	return parseNodeRecord(f, boot)
}

func parseNodeRecord(r io.Reader, boot string) (int, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxRecordBytes+1))
	if err != nil || len(b) > maxRecordBytes {
		return 0, err
	}
	recBoot, rest, ok := strings.Cut(strings.TrimSpace(string(b)), " ")
	pgid, start, valid := parseRecord(rest)
	if !ok || !valid || (recBoot != "-" && boot != "" && recBoot != boot) {
		return 0, nil
	}
	if now, err := startTime(pgid); err == nil && now != start {
		return 0, nil
	}
	return pgid, nil
}

func (w *Worker) StopAll() { w.stopAllIf(func() bool { return true }) }

func (w *Worker) Revoke() {
	w.mu.Lock()
	w.revoked = true
	if w.node != nil && w.node.stopFiles != nil {
		w.node.stopFiles()
	}
	w.mu.Unlock()
	w.StopAll()
	w.StopJobs()
}

func (w *Worker) StopJobs() {
	if w.node != nil && w.node.jobs != nil {
		w.node.jobs.StopAll()
	}
}

func (w *Worker) stopAllIf(still func() bool) {
	w.mu.Lock()
	turns := make([]*Turn, 0, len(w.turns))
	for _, t := range w.turns {
		turns = append(turns, t)
	}
	logins := make([]*Login, 0, len(w.logins))
	for _, l := range w.logins {
		logins = append(logins, l)
	}
	w.mu.Unlock()
	if !still() {
		return
	}
	for _, l := range logins {
		l.stop()
	}
	for _, t := range turns {
		t.stop()
	}
}

func (w *Worker) WatchTunnel(ctx context.Context, ts TunnelState) error {
	ns := w.node
	if ns == nil {
		return ErrNotNode
	}
	stopped := ts.Stopped()
	grants := ts.NoGrant()
	watched, endWatch := context.WithCancel(ctx)
	defer endWatch()
	go func() {
		for {
			select {
			case <-grants:
				w.StopJobs()
			case <-stopped:
				return
			case <-watched.Done():
				return
			}
		}
	}()
	for {
		if w.revokedBy(stopped) {
			return nil
		}
		changed := ts.Changed()
		up, seq := ts.State()
		if !up {
			fire, stop := ns.timer(ns.grace)
			select {
			case <-fire:
				w.stopAllIf(func() bool { _, now := ts.State(); return now == seq })
			case <-changed:
			case <-stopped:
			case <-ctx.Done():
				stop()
				w.revokedBy(stopped)
				return nil
			}
			stop()
		}
		select {
		case <-changed:
		case <-stopped:
		case <-ctx.Done():
			w.revokedBy(stopped)
			return nil
		}
	}
}

func (w *Worker) forgetLogin(key loginKey) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if l := w.logins[key]; l != nil && l.ended() {
		delete(w.logins, key)
	}
}

func (w *Worker) revokedBy(stopped <-chan struct{}) bool {
	select {
	case <-stopped:
		w.Revoke()
		return true
	default:
		return false
	}
}

func (w *Worker) holdAwake() func() {
	if w.node == nil || w.node.hold == nil {
		return func() {}
	}
	return w.node.hold()
}
