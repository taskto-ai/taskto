package cliworker

import "testing"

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
