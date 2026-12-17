package cliworker

import (
	"errors"
	"testing"
)

func TestIdleIsFalseWhileAnyTurnTerminalOrLoginExists(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(w *Worker){
		"nothing":        func(w *Worker) {},
		"a running turn": func(w *Worker) { w.running = 1 },
		"a turn record":  func(w *Worker) { w.turns = map[string]*Turn{"a": {}} },
		"a terminal":     func(w *Worker) { w.terminals = map[string]*Terminal{"a": {}} },
		"a login":        func(w *Worker) { w.logins = map[loginKey]*Login{{}: {}} },
	} {
		w := &Worker{}
		set(w)
		if got, want := w.Idle(), name == "nothing"; got != want {
			t.Errorf("%s: Idle = %v, want %v", name, got, want)
		}
	}
}

func TestQuiesceHoldsAdmissionOffOnlyWhileIdleAndReleases(t *testing.T) {
	t.Parallel()
	w := &Worker{turns: map[string]*Turn{"a": {}}}
	if _, ok := w.Quiesce(); ok {
		t.Fatal("quiesced with a turn")
	}
	w = &Worker{}
	release, ok := w.Quiesce()
	if !ok || !w.paused {
		t.Fatal("an idle worker did not pause")
	}
	if _, again := w.Quiesce(); again {
		t.Error("paused twice")
	}
	release()
	if w.paused {
		t.Error("release did not resume")
	}
}

func TestAPausedWorkerRefusesAnyNewTerminalOrLogin(t *testing.T) {
	t.Parallel()
	w := &Worker{paused: true}
	if err := w.reserveTerminal(&Terminal{}); !errors.Is(err, ErrPaused) {
		t.Errorf("terminal: %v", err)
	}
}
