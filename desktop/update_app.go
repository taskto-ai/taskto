package main

import (
	"context"
	"log"
	"runtime"
	"time"

	"taskto.ai/taskto/internal/nodeactivity"
)

const (
	trialLook  = time.Second
	lateToQuit = time.Minute
)

func (d *desktop) prepareUpdates(data string, at place, outcome refusedUpdate) (hidden bool) {
	u := &updater{version: version, place: at, folder: updatesIn(data)}
	if at.kind != "" && version != "dev" {
		source, err := updateSource(data)
		if err != nil {
			log.Printf("update: %v", err)
		} else {
			u.source = source
		}
	}
	u.pace = updatePace(data)
	over := &handOver{folder: u.folder}
	u.auto = func() bool { return !d.panel.settings.load().ManualUpdates }
	u.facts = func() (bool, bool, bool) {
		state, _ := d.client.snapshot()
		return state == clientRunning, !d.local.IsVisible(), d.taskto.isOpen()
	}
	u.refuses = func() bool { return d.client.refuses() != nodeactivity.RefusesNothing }
	u.quiet, u.rest, u.shut, u.prepare, u.handOff = d.panel.quiet, d.panel.atRest, d.taskto.keepShut, prepareUpdate, over.start
	var agreed bool
	u.agrees = func() (goesOn bool, reason updateReason) {
		agreed = false
		return agreesToUpdate(d.client.doing(), func() bool {
			goesOn, agreed = d.quit.answer()
			return goesOn
		})
	}
	u.quit = func() {
		d.endsForGood(agreed)
		endLate(lateToQuit)
		go d.app.Quit()
	}
	u.changed, u.ends = d.tray.refresh, sessionEnds
	u.begin(outcome)
	d.panel.updates = u
	d.panel.trial = d.trial
	if d.trial != nil {
		d.trial.answers = func() bool { return d.client.doing() != nil }
		if !d.trial.journal.AsStart {
			return d.trial.journal.Hidden
		}
	}
	return u.pace.hide
}

func (d *desktop) installsAtStart() bool { return d.trial == nil && d.panel.updates.installAtStart() }

func agreesToUpdate(running *nodeactivity.Report, ask func() bool) (bool, updateReason) {
	switch {
	case running == nil:
		return false, reasonWork
	case atWork(running) == 0:
		return false, reasonTransfer
	case runtime.GOOS == "windows" && jobsOf(running) > 0:
		return false, reasonJobs
	}
	return ask(), ""
}

func (d *desktop) clientChanged() {
	d.trial.heard()
	d.tray.refresh()
}

func (d *desktop) panelAsks() bool {
	d.trial.panelShown()
	return trayShown()
}

func (d *desktop) beginClient() error {
	if d.trial != nil && !d.trial.journal.ClientRan {
		_, _ = d.panel.Service()
		d.trial.beginDone(nil)
		return nil
	}
	err := d.panel.begin()
	d.trial.beginDone(err)
	return err
}

func (d *desktop) followUpdates(ctx context.Context) {
	every := time.NewTicker(trialLook)
	defer every.Stop()
	for d.trial.waits() {
		select {
		case <-ctx.Done():
			return
		case <-every.C:
		}
	}
	d.panel.updates.follow(ctx)
}

func (p *Panel) CheckForUpdates() { signal(p.updates.asked) }

func (p *Panel) RestartToUpdate() { signal(p.updates.wanted) }

func (p *Panel) SetAutoUpdates(on bool) error {
	if p.changeSettings(func(s *settings) { s.ManualUpdates = !on }) != nil {
		return errNotSaved
	}
	return nil
}

func (p *Panel) OpenRelease() error {
	page := latestPage
	if available := p.updates.look().Available; available != "" {
		page = releasePage + available
	}
	if p.openPage(page) != nil {
		return errWindow
	}
	return nil
}
