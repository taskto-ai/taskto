package main

import (
	"errors"
	"runtime"

	"taskto.ai/taskto/internal/nodereport"
)

var errSudoRules = errors.New("sudo_rules")

type SudoRules = nodereport.SudoRules

func (p *Panel) SudoRules() (SudoRules, error) {
	if runtime.GOOS == "windows" {
		return SudoRules{State: nodereport.SudoNone, Rules: []string{}, Defaults: []string{}, Reasons: []string{}}, nil
	}
	return ask[SudoRules](p, "sudo-rules")
}

func (p *Panel) rulesUnaccepted() error {
	found, err := p.SudoRules()
	if err == nil && (found.State == nodereport.SudoNew || found.State == nodereport.SudoChanged) {
		return errSudoRules
	}
	return nil
}

func (p *Panel) AcceptSudoRules(list string, agreed bool) error {
	p.starting.Lock()
	defer p.starting.Unlock()
	state, _ := p.client.snapshot()
	ran := state == clientRunning
	if agreed {
		p.client.endsForGood()
	}
	p.client.stop()
	_, failure := p.run("", "sudo-rules", "accept", "--list", list)
	if paired(p.stateDir) && (failure == nil || ran) {
		_ = p.noteStart(p.startAlone())
	}
	return failure
}
