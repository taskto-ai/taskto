package cliworker

import (
	"time"

	"taskto.ai/taskto/internal/nodeactivity"
)

func (w *Worker) held() bool {
	return w.node != nil && w.node.paused != nil && w.node.paused()
}

func (w *Worker) Activity(user int64) []nodeactivity.Item {
	running := w.turnsAndSignIns()
	if w.node == nil || w.node.jobs == nil {
		return running
	}
	jobs, err := w.node.jobs.List(user)
	if err != nil {
		return running
	}
	for _, job := range jobs {
		if !job.Status.Over() {
			running = append(running, nodeactivity.At(nodeactivity.Job, "", time.UnixMilli(job.Started)))
		}
	}
	return running
}

func (w *Worker) turnsAndSignIns() []nodeactivity.Item {
	w.mu.Lock()
	defer w.mu.Unlock()
	var running []nodeactivity.Item
	for _, t := range w.turns {
		if !t.Over() {
			running = append(running, nodeactivity.At(nodeactivity.Turn, string(t.spec.CLI), t.began))
		}
	}
	for _, l := range w.logins {
		if info := l.Info(); !info.State.Final() {
			running = append(running, nodeactivity.At(nodeactivity.SignIn, string(info.CLI), info.StartedAt))
		}
	}
	return running
}
