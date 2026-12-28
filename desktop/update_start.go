package main

import (
	"io"
	"log"
	"os"
	"sync"
	"time"

	"taskto.ai/taskto/internal/lockfile"
)

const trialStarts = 2

type startPlan int

const (
	startNormally startPlan = iota
	startOnTrial
	startNothing
	startRestore
	startProve
)

func planStart(folder updateFolder, version string, link bool) (startPlan, journal, io.Closer) {
	j, found := folder.load()
	if !found {
		return startNormally, journal{}, nil
	}
	lock, err := lockfile.Lock(folder.lock())
	waited := err != nil && j.Quit
	if waited {
		if err := folder.want(); err != nil {
			log.Printf("update: %v", err)
		}
		lock, err = lockfile.Lock(folder.lock())
		if j, found = folder.load(); !found {
			if err == nil {
				_ = lock.Close()
			}
			return startNormally, journal{}, nil
		}
	}
	if err != nil {
		if j.Phase == phaseReplaced && j.To == version {
			return startOnTrial, j, nil
		}
		if j.Phase == phaseRolledBack || j.Phase == phaseStuck {
			return startNormally, j, nil
		}
		return startNothing, j, nil
	}
	plan := planAlone(folder, &j, version, link, waited)
	if plan != startOnTrial {
		_ = lock.Close()
		return plan, j, nil
	}
	return plan, j, lock
}

func planAlone(folder updateFolder, j *journal, version string, link, waited bool) startPlan {
	switch {
	case j.Phase == phasePrepared && j.Quit:
		folder.end()
		*j = journal{}
	case j.Phase == phasePrepared:
		j.Phase, j.Reason = phaseRolledBack, reasonInterrupted
	case j.Phase == phaseReplacing:
		return startRestore
	case j.Phase == phaseInstalled && j.Quit && (waited && j.To != version || j.To == version && !link):
		return startProve
	case j.Phase == phaseInstalled && j.To == version:
		return onTrial(folder, j)
	case j.Phase != phaseReplaced && j.Phase != phaseInstalled:
	case j.To != version:
		j.Phase, j.Reason = phaseRolledBack, reasonInterrupted
	case folder.isHealthy(j.ID):
		j.Phase = ""
	case j.Starts >= trialStarts:
		return startRestore
	default:
		return onTrial(folder, j)
	}
	return startNormally
}

func onTrial(folder updateFolder, j *journal) startPlan {
	j.Phase, j.Quit = phaseReplaced, false
	j.Starts++
	if err := folder.save(*j); err != nil {
		log.Printf("update: %v", err)
	}
	return startOnTrial
}

func settleStart(folder updateFolder, j journal, at platform) (outcome refusedUpdate) {
	if j.ID == "" {
		return folder.refused()
	}
	if j.Phase == "" {
		folder.forget()
	} else {
		outcome = refusedUpdate{j.To, j.Reason}
	}
	if outcome.Reason.endsVersion() {
		_ = folder.refuse(j.To, j.Reason)
	}
	if j.Phase == phaseStuck {
		folder.end()
	} else {
		at.settled(j, folder)
		folder.clear()
	}
	return outcome
}

type trial struct {
	folder   updateFolder
	journal  journal
	alone    io.Closer
	platform platform
	answers  func() bool

	mu     sync.Mutex
	panel  bool
	begun  bool
	passed bool
}

func (t *trial) panelShown() { t.see(func() { t.panel = true }) }

func (t *trial) beginDone(err error) {
	t.see(func() { t.begun = err == nil || !t.journal.needsClient() })
}

func (t *trial) see(note func()) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	note()
	t.judge(!t.journal.needsClient() || t.answers())
}

func (t *trial) judge(client bool) {
	if t.passed || !t.panel || !t.begun || !client || holdsBack() {
		return
	}
	if err := t.folder.markHealthy(t.journal.ID); err != nil {
		log.Printf("update: %v", err)
		return
	}
	t.passed = true
	log.Printf("update: %s is healthy", t.journal.To)
	if t.alone != nil {
		t.platform.settled(t.journal, t.folder)
		t.folder.clear()
		_ = t.alone.Close()
	}
}

func (t *trial) quits() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.judge(true)
}

func (t *trial) heard() { t.see(func() {}) }

func (t *trial) waits() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.passed
}

func startAfterUpdate(data string, at place, link bool) (*trial, refusedUpdate, bool) {
	folder := updatesIn(data)
	if at.kind == "" {
		return nil, refusedUpdate{}, true
	}
	over := &handOver{folder: folder}
	plan, j, alone := planStart(folder, version, link)
	if plan == startProve {
		j.Quit = false
		err := over.start(j)
		if err == nil {
			return nil, refusedUpdate{}, false
		}
		log.Printf("update: %v", err)
		if plan, j, alone = planStart(folder, version, true); plan == startProve {
			return nil, refusedUpdate{}, true
		}
	}
	switch plan {
	case startNothing:
		log.Print("update: the app is being replaced, so this one ends")
		return nil, refusedUpdate{}, false
	case startRestore:
		j.Reason, j.Quit = j.cutOff(), false
		if err := over.start(j); err != nil {
			log.Printf("update: %v", err)
			return nil, refusedUpdate{j.To, reasonRestore}, true
		}
		return nil, refusedUpdate{}, false
	case startOnTrial:
		failOnPurpose()
		return &trial{folder: folder, journal: j, alone: alone, platform: systemPlatform{}}, refusedUpdate{}, true
	}
	return nil, settleStart(folder, j, systemPlatform{}), true
}

func endLate(after time.Duration) { time.AfterFunc(after, func() { os.Exit(0) }) }
