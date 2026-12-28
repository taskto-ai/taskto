package cliworker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

const (
	endedTurnsName  = "ended-turns.json"
	endedTurnLife   = 24 * time.Hour
	maxEndedTurns   = 256
	maxEndedBytes   = 64 << 10
	endedStopWait   = 5 * time.Second
	endedToldWait   = 2 * time.Second
	endedToldSettle = 250 * time.Millisecond

	StoppedOnComputer = "this turn was stopped on the computer it ran on"
)

var errEndedByPerson = fmt.Errorf("%w: a person ended it on this computer", errNoTurn)

type endedTurn struct {
	User  int64  `json:"user"`
	Turn  string `json:"turn"`
	Until int64  `json:"until"`
}

type endedTurns struct {
	Turns []endedTurn `json:"turns"`
}

type endedStore struct {
	read  func() ([]byte, error)
	write func([]byte) error
}

func endedFile(dir string) endedStore {
	path := filepath.Join(dir, endedTurnsName)
	return endedStore{
		read:  func() ([]byte, error) { return os.ReadFile(filepath.Clean(path)) },
		write: func(data []byte) error { return writeDurably(dir, path, data) },
	}
}

func (ns *nodeState) loadEnded(store endedStore) {
	ns.store, ns.ended = store, map[tombKey]time.Time{}
	raw, err := store.read()
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	var kept endedTurns
	if err == nil && len(raw) > maxEndedBytes {
		err = errors.New("the file is too large")
	}
	if err == nil {
		err = json.Unmarshal(raw, &kept)
	}
	if err != nil {
		slog.Warn("cliworker: reading the turns a person ended on this computer", "err", err)
		return
	}
	now := ns.now()
	for _, t := range kept.Turns[:min(len(kept.Turns), maxEndedTurns)] {
		until := time.UnixMilli(t.Until)
		if t.User > 0 && turnIDPattern.MatchString(t.Turn) && now.Before(until) {
			ns.ended[tombKey{t.User, t.Turn}] = until
		}
	}
}

func (ns *nodeState) forgetEnded() error {
	if err := ns.store.write([]byte(`{"turns":[]}`)); err != nil {
		return err
	}
	clear(ns.ended)
	return nil
}

func (ns *nodeState) endedByPerson(k tombKey) bool {
	until, ok := ns.ended[k]
	return ok && ns.now().Before(until)
}

func (ns *nodeState) keepEnded(turns []*Turn) error {
	now := ns.now()
	kept := endedTurns{Turns: []endedTurn{}}
	for _, t := range turns {
		if len(kept.Turns) == maxEndedTurns {
			break
		}
		until := now.Add(endedTurnLife)
		ns.ended[tombKey{t.spec.User, t.spec.ID}] = until
		kept.Turns = append(kept.Turns, endedTurn{User: t.spec.User, Turn: t.spec.ID, Until: until.UnixMilli()})
	}
	written := map[tombKey]bool{}
	for _, t := range kept.Turns {
		written[tombKey{t.User, t.Turn}] = true
	}
	for k, until := range ns.ended {
		if !now.Before(until) {
			delete(ns.ended, k)
		} else if !written[k] && len(kept.Turns) < maxEndedTurns {
			kept.Turns = append(kept.Turns, endedTurn{User: k.user, Turn: k.id, Until: until.UnixMilli()})
		}
	}
	data, err := json.Marshal(kept)
	if err != nil {
		return err
	}
	return ns.store.write(data)
}

func (w *Worker) EndTurns() { w.endTurns() }

func (w *Worker) HaltWork() {
	if w.node == nil {
		return
	}
	w.StopJobs()
	w.mu.Lock()
	leaving := w.ending
	w.mu.Unlock()
	w.endTurns()
	w.mu.Lock()
	w.ending = leaving
	w.mu.Unlock()
}

func (w *Worker) endTurns() {
	if w.node == nil {
		return
	}
	w.mu.Lock()
	w.ending = true
	turns := make([]*Turn, 0, len(w.turns))
	for _, t := range w.turns {
		turns = append(turns, t)
	}
	w.mu.Unlock()
	if len(turns) == 0 {
		return
	}
	w.node.mu.Lock()
	err := w.node.keepEnded(turns)
	w.node.mu.Unlock()
	if err != nil {
		slog.Error("cliworker: keeping the turns a person ended on this computer", "err", err)
	}
	var running []*Turn
	for _, t := range turns {
		if t.endHere() {
			running = append(running, t)
		}
	}
	if len(running) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), max(w.cfg.StopGrace, endedStopWait)+endedToldWait)
	defer cancel()
	for _, t := range running {
		select {
		case <-t.ended:
		case <-ctx.Done():
			return
		}
	}
	told, stop := context.WithTimeout(ctx, endedToldWait)
	defer stop()
	for _, t := range running {
		select {
		case <-t.told:
		case <-told.Done():
			return
		}
	}
	time.Sleep(endedToldSettle)
}

func (t *Turn) endHere() bool {
	t.mu.Lock()
	running := !t.done
	t.endedHere = t.endedHere || running
	t.mu.Unlock()
	if running {
		t.stop()
	}
	return running
}

func (t *Turn) tell() { t.toldOnce.Do(func() { close(t.told) }) }

func endedPage(after int) NodeEventsPage {
	return NodeEventsPage{Events: []Event{{Seq: after + 1, Type: EventDone, Status: StatusStopped, Text: StoppedOnComputer}}, Done: true}
}

func (w *Worker) noTurn(ctx context.Context, a cliowner.Account, id string) error {
	if err := w.node.mu.LockContext(ctx); err != nil {
		return err
	}
	defer w.node.mu.Unlock()
	if w.node.endedByPerson(tombKey{a.User, id}) {
		return errEndedByPerson
	}
	return errNoTurn
}
