package main

import (
	"bytes"
	"log"
	"os"
	"strings"
	"testing"
)

func TestThePanelsFirstQuestionAfterItShowedTheComputerIsSaidOnce(t *testing.T) {
	var said bytes.Buffer
	log.SetOutput(&said)
	defer log.SetOutput(os.Stderr)
	ask := saidOnce(panelShows, func() bool { return true })
	if said.Len() != 0 {
		t.Errorf("said %q before the panel asked", said.String())
	}
	for range 2 {
		if !ask() {
			t.Error("the answer is not the tray's")
		}
	}
	if strings.Count(said.String(), panelShows) != 1 {
		t.Errorf("said %q, want it once", said.String())
	}
}
