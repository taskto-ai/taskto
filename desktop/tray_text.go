package main

import (
	"fmt"

	"taskto.ai/taskto/internal/nodeactivity"
)

func clientLabel(state clientState, doing *nodeactivity.Report) string {
	if state != clientRunning || doing == nil {
		return "Client: " + string(state)
	}
	word := "running"
	if doing.Paused {
		word = "paused"
	}
	if len(doing.Running) == 0 {
		return "Client: " + word
	}
	return fmt.Sprintf("Client: %s, %d at work", word, len(doing.Running))
}

func pauseLabel(doing *nodeactivity.Report) string {
	if doing != nil && doing.Paused {
		return "Resume"
	}
	return "Pause"
}
