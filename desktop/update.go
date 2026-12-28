package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"math/big"
	"os"
	"sync"
	"time"

	"taskto.ai/taskto/internal/lockfile"
	"taskto.ai/taskto/internal/nodes/update"
)

const (
	updateFirstCheck = 30 * time.Second
	updateEvery      = 24 * time.Hour
	updateAgain      = time.Hour
	updateIdleEvery  = 30 * time.Second
	badPackageTries  = 3
	releasePage      = update.DefaultBase + "/tag/"
	latestPage       = update.DefaultBase + "/latest"
)

type pace struct {
	first time.Duration
	every time.Duration
	again time.Duration
	idle  time.Duration
	hide  bool

	patient bool
}

type appSource interface {
	LatestApp(ctx context.Context, kind update.AppKind) (update.Release, update.SignedApp, error)
	ReadApp(signed update.SignedApp, kind update.AppKind) (update.Release, error)
	FetchFile(ctx context.Context, rel update.Release, root *os.Root, name string) error
}

type place struct {
	kind    update.AppKind
	target  string
	problem updateReason
}

type updater struct {
	version string
	place   place
	source  appSource
	folder  updateFolder
	pace    pace

	auto    func() bool
	facts   func() (clientRan, hidden, window bool)
	refuses func() bool
	quiet   func() (release func(), idle bool)
	shut    func(evenOpen bool) (open func(), shut bool)
	rest    func() (release func(), idle bool)
	ends    func() bool
	agrees  func() (bool, updateReason)
	prepare func(ctx context.Context, j journal, folder updateFolder) error
	handOff func(j journal) error
	quit    func()
	changed func()

	asked  chan struct{}
	wanted chan struct{}

	misses int
	behind setback
	retry  time.Duration

	mu    sync.Mutex
	view  Update
	found *update.Release
}

func (u *updater) supported() bool { return u.place.kind != "" && u.source != nil }

func (u *updater) begin(outcome refusedUpdate) {
	u.asked, u.wanted = make(chan struct{}, 1), make(chan struct{}, 1)
	u.view = Update{Version: u.version, State: updateUnchecked}
	u.behind = u.folder.setback()
	switch {
	case !u.supported():
		u.view.State = updateUnsupported
	case outcome.Version != "":
		u.view.State, u.view.Available, u.view.Reason = updateFailed, outcome.Version, outcome.Reason
		if !outcome.Reason.endsVersion() {
			u.failed(outcome.Version, outcome.Reason)
		}
	}
}

func (u *updater) look() Update {
	if u == nil {
		return Update{Version: version, State: updateUnsupported}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	view := u.view
	view.Auto = u.auto()
	return view
}

func (u *updater) say(state updateState, available string, reason updateReason) {
	u.mu.Lock()
	before := u.view
	u.view.State, u.view.Available, u.view.Reason, u.view.Command = state, available, reason, ""
	if reason == reasonDeb && u.found != nil {
		u.view.Command = debCommand(*u.found)
	}
	same := before == u.view
	u.mu.Unlock()
	if !same {
		log.Printf("update: %s %s %s", state, available, reason)
		u.changed()
	}
}

func debCommand(rel update.Release) string {
	name := rel.File.Name
	return fmt.Sprintf("curl -fLO %s/download/%s/%s &&\necho '%s  %s' | sha256sum -c - &&\nsudo apt install ./%s", update.DefaultBase, rel.Version, name, rel.File.SHA256, name, name)
}

func signal(to chan struct{}) {
	select {
	case to <- struct{}{}:
	default:
	}
}

func jittered(d time.Duration) time.Duration {
	extra, err := rand.Int(rand.Reader, big.NewInt(int64(d)/6+1))
	if err != nil {
		return d
	}
	return d + time.Duration(extra.Int64())
}

func (p pace) backOff(tries int) time.Duration {
	wait := p.again
	for ; tries > 1 && wait < p.every; tries-- {
		wait *= 2
	}
	return min(wait, p.every)
}

func (u *updater) follow(ctx context.Context) {
	if !u.supported() {
		return
	}
	check := time.NewTimer(jittered(u.pace.first))
	defer check.Stop()
	idle := time.NewTicker(u.pace.idle)
	defer idle.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-check.C:
			next := u.pace.every
			if u.auto() {
				next = u.check(ctx, false)
			}
			check.Reset(jittered(next))
			u.installWhenIdle()
		case <-idle.C:
			u.installWhenIdle()
		case <-u.asked:
			u.folder.forget()
			u.behind, u.misses = setback{}, 0
			u.check(ctx, true)
		case <-u.wanted:
			u.installNow()
		}
		if u.retry > 0 {
			check.Reset(jittered(u.retry))
			u.retry = 0
		}
	}
}

func (u *updater) check(ctx context.Context, asked bool) time.Duration {
	if u.changing() {
		return u.pace.every
	}
	before := u.look()
	u.say(updateChecking, before.Available, "")
	rel, signed, err := u.source.LatestApp(ctx, u.place.kind)
	missed := u.misses + 1
	u.misses = 0
	if update.CodeOf(err) == update.CodeNoPackages {
		u.drop()
		u.say(updateNone, "", "")
		return u.pace.every
	}
	verdict := update.Current
	if err == nil {
		verdict, err = update.JudgeApp(u.version, rel)
	}
	switch reason := reasonOf(err, reasonUnreachable); {
	case update.CodeOf(err) == update.CodeDowngrade || err == nil && verdict == update.Current:
		u.drop()
		u.say(updateCurrent, "", "")
		return u.pace.every
	case err != nil && (reason == reasonMajor || reason == reasonProtocol):
		u.drop()
		u.say(updateManual, rel.Version, reason)
		return u.pace.every
	case err != nil:
		u.misses = missed
		if reason == reasonUnreachable && u.kept() != nil {
			u.say(updateReady, before.Available, "")
		} else {
			u.drop()
			u.say(updateFailed, "", reason)
		}
		return u.pace.backOff(missed)
	}
	return u.take(ctx, rel, signed, asked)
}

func (u *updater) take(ctx context.Context, rel update.Release, signed update.SignedApp, asked bool) time.Duration {
	if u.place.kind == update.AppDeb {
		u.keep(&rel)
		u.say(updateManual, rel.Version, reasonDeb)
		return u.pace.every
	}
	if u.place.problem != "" {
		u.say(updateFailed, rel.Version, u.place.problem)
		return u.pace.every
	}
	if reason, wait, off := u.putOff(rel.Version); off && !asked {
		u.say(updateFailed, rel.Version, reason)
		return wait
	}
	if kept := u.kept(); kept != nil && *kept == rel {
		u.isReady(rel, signed)
		return u.pace.every
	}
	u.drop()
	u.say(updateDownloading, rel.Version, "")
	if err := u.download(ctx, rel); err != nil {
		if ctx.Err() != nil {
			return u.pace.every
		}
		log.Printf("update: %v", err)
		reason := reasonOf(err, reasonDisk)
		u.say(updateFailed, rel.Version, reason)
		return u.failed(rel.Version, reason)
	}
	u.keep(&rel)
	u.isReady(rel, signed)
	return u.pace.every
}

func (u *updater) putOff(version string) (reason updateReason, wait time.Duration, off bool) {
	if refused := u.folder.refused(); refused.Version == version {
		return refused.Reason, u.pace.every, true
	}
	if u.behind.Version != version {
		return "", 0, false
	}
	if u.behind.Bad >= badPackageTries {
		return u.behind.Reason, u.pace.every, true
	}
	wait = time.Until(u.behind.Again)
	return u.behind.Reason, wait, wait > 0 && wait <= u.pace.every
}

func (u *updater) failed(version string, reason updateReason) time.Duration {
	if u.behind.Version != version {
		u.behind = setback{Version: version}
	}
	u.behind.Reason = reason
	u.behind.Tries++
	if reason.badPackage() {
		u.behind.Bad++
	}
	wait := u.pace.backOff(u.behind.Tries)
	u.behind.Again = time.Now().Add(wait)
	if err := u.folder.write("setback.json", u.behind); err != nil {
		log.Printf("update: %v", err)
	}
	u.retry = wait
	return wait
}

func (u *updater) download(ctx context.Context, rel update.Release) error {
	if err := os.MkdirAll(string(u.folder), 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(string(u.folder))
	if err != nil {
		return err
	}
	defer root.Close()
	name := packageName(u.place.kind)
	if update.VerifyStaged(root, name, rel.File.SHA256) != nil {
		if err := u.source.FetchFile(ctx, rel, root, name); err != nil {
			return err
		}
	}
	if err := u.prepare(ctx, u.journal(rel), u.folder); err != nil {
		log.Printf("update: %v", err)
		reason := reasonOf(err, reasonTool)
		if reason != reasonTool {
			_ = root.Remove(name)
		}
		return reason
	}
	return nil
}

func (u *updater) keep(rel *update.Release) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.found = rel
}

func (u *updater) drop() {
	u.keep(nil)
	u.folder.dropReady()
}

func (u *updater) kept() *update.Release {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.found
}

func (u *updater) changing() bool {
	if u.look().State == updateInstalling {
		return true
	}
	if _, found := u.folder.load(); found {
		return true
	}
	held, err := lockfile.Lock(u.folder.lock())
	if err != nil {
		return !errors.Is(err, os.ErrNotExist)
	}
	_ = held.Close()
	return false
}

func (u *updater) newJournal(rel update.Release) journal {
	return journal{ID: newUpdateID(), Phase: phasePrepared, Kind: u.place.kind, Target: u.place.target, From: u.version, To: rel.Version, SHA256: rel.File.SHA256}
}

func (u *updater) journal(rel update.Release) journal {
	j := u.newJournal(rel)
	j.ClientRan, j.Hidden, j.Window = u.facts()
	j.Refused = u.refuses()
	return j
}

func (u *updater) installable() *update.Release {
	rel := u.kept()
	if rel == nil || u.place.kind == update.AppDeb || u.look().State == updateInstalling {
		return nil
	}
	return rel
}

func (u *updater) installWhenIdle() {
	rel := u.installable()
	if rel == nil || !u.auto() || u.pace.patient {
		return
	}
	if _, _, window := u.facts(); window {
		u.say(updateWaiting, rel.Version, reasonWindow)
		return
	}
	release, idle := u.quiet()
	if !idle {
		u.say(updateWaiting, rel.Version, reasonWork)
		return
	}
	if u.refuses() {
		release()
		u.say(updateWaiting, rel.Version, reasonRefuses)
		return
	}
	open, shut := u.shut(false)
	if !shut {
		release()
		u.say(updateWaiting, rel.Version, reasonWindow)
		return
	}
	if !u.auto() {
		open()
		release()
		return
	}
	u.install(*rel, both(open, release))
}

func both(first, second func()) func() {
	return func() {
		first()
		second()
	}
}

func (u *updater) installNow() {
	rel := u.installable()
	if rel == nil {
		return
	}
	release, idle := u.quiet()
	if !idle {
		agreed, reason := u.agrees()
		if reason != "" {
			u.say(updateWaiting, rel.Version, reason)
		}
		if !agreed {
			return
		}
		release = func() {}
	}
	open, _ := u.shut(true)
	u.install(*rel, both(open, release))
}

func (u *updater) install(rel update.Release, release func()) {
	u.say(updateInstalling, rel.Version, "")
	if err := u.handOff(u.journal(rel)); err != nil {
		log.Printf("update: %v", err)
		release()
		u.drop()
		reason := reasonOf(err, reasonTool)
		u.say(updateFailed, rel.Version, reason)
		u.failed(rel.Version, reason)
		return
	}
	u.quit()
}
