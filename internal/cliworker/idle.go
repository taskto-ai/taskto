package cliworker

func (w *Worker) Idle() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.running == 0 && len(w.turns) == 0 && len(w.terminals) == 0 && len(w.logins) == 0
}
