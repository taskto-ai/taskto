package main

import (
	"log"
	"os"
	"sync"
	"time"

	"taskto.ai/taskto/internal/nodes/update"
)

const (
	readyFile  = "ready.json"
	wantedFile = "wanted"
	quitLimit  = 10 * time.Second
)

type readyUpdate struct {
	From   string           `json:"from"`
	Target string           `json:"target"`
	Signed update.SignedApp `json:"signed"`
}

func (f updateFolder) ready() (r readyUpdate) {
	f.read(readyFile, &r)
	return r
}

func (f updateFolder) dropReady() { _ = os.Remove(f.path(readyFile)) }

func (f updateFolder) want() error { return replaceFile(f.path(wantedFile), nil) }

func (f updateFolder) wanted() bool {
	_, err := os.Stat(f.path(wantedFile))
	return err == nil
}

func (f updateFolder) unwant() { _ = os.Remove(f.path(wantedFile)) }

func (u *updater) isReady(rel update.Release, signed update.SignedApp) {
	if err := u.folder.write(readyFile, readyUpdate{From: u.version, Target: u.place.target, Signed: signed}); err != nil {
		log.Printf("update: %v", err)
	}
	u.say(updateReady, rel.Version, "")
}

func (u *updater) installOnQuit() {
	rel := u.installable()
	if rel == nil || !u.auto() || u.ends() {
		return
	}
	release, idle := u.rest()
	if !idle {
		log.Print("update: something runs here, so the new version waits for the next start")
		return
	}
	open, _ := u.shut(true)
	j := u.journal(*rel).forAStart()
	j.Quit = true
	u.say(updateInstalling, rel.Version, "")
	if err := u.handOff(j); err != nil {
		log.Printf("update: %v", err)
		both(open, release)()
		u.say(updateReady, rel.Version, "")
	}
}

func (u *updater) installAtStart() bool {
	rel, found := u.leftReady()
	if !found || !u.auto() || u.ends() {
		return false
	}
	release, idle := u.rest()
	if !idle {
		log.Print("update: something runs here, so the new version waits")
		return false
	}
	u.folder.dropReady()
	if err := u.handOff(u.newJournal(rel).forAStart()); err != nil {
		log.Printf("update: %v", err)
		release()
		reason := reasonOf(err, reasonTool)
		u.say(updateFailed, rel.Version, reason)
		u.failed(rel.Version, reason)
		return false
	}
	return true
}

func (u *updater) leftReady() (update.Release, bool) {
	left := u.folder.ready()
	if !u.supported() || u.place.kind == update.AppDeb || u.place.problem != "" || left.From != u.version || left.Target != u.place.target {
		return update.Release{}, false
	}
	rel, err := u.source.ReadApp(left.Signed, u.place.kind)
	if err == nil {
		var verdict update.Verdict
		if verdict, err = update.JudgeApp(u.version, rel); err == nil && verdict != update.Newer {
			return update.Release{}, false
		}
	}
	if err == nil {
		err = u.folder.holds(u.place.kind, rel.File.SHA256)
	}
	if err != nil {
		log.Printf("update: %v", err)
		return update.Release{}, false
	}
	_, _, off := u.putOff(rel.Version)
	return rel, !off
}

func (f updateFolder) holds(kind update.AppKind, hash string) error {
	root, err := os.OpenRoot(string(f))
	if err != nil {
		return err
	}
	defer root.Close()
	return update.VerifyStaged(root, packageName(kind), hash)
}

func (d *desktop) quitsNow(within time.Duration, quit func()) {
	d.late.begin()
	var work sync.WaitGroup
	work.Go(d.panel.updates.installOnQuit)
	waitAtMost(&work, within)
	quit()
}
