package cliworker

func (w *Worker) idleLocked() bool {
	return w.running == 0 && len(w.turns) == 0 && len(w.terminals) == 0 && len(w.logins) == 0
}

func (w *Worker) Idle() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.idleLocked()
}

func (w *Worker) Quiesce() (release func(), ok bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.paused || !w.idleLocked() {
		return nil, false
	}
	w.paused = true
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.paused = false
	}, true
}
