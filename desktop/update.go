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
	releasePage      = update.DefaultBase + "/tag/"
	latestPage       = update.DefaultBase + "/latest"
)

type pace struct {
	first time.Duration
	every time.Duration
	again time.Duration
	idle  time.Duration
	hide  bool
}

type appSource interface {
	LatestApp(ctx context.Context, kind update.AppKind) (update.Release, error)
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
	quiet   func() (release func(), idle bool)
	agrees  func() (bool, updateReason)
	prepare func(ctx context.Context, j journal, folder updateFolder) error
	handOff func(j journal) error
	quit    func()
	changed func()

	asked  chan struct{}
	wanted chan struct{}

	mu    sync.Mutex
	view  Update
	found *update.Release
}

func (u *updater) supported() bool { return u.place.kind != "" && u.source != nil }

func (u *updater) begin(outcome refusedUpdate) {
	u.asked, u.wanted = make(chan struct{}, 1), make(chan struct{}, 1)
	u.view = Update{Version: u.version, State: updateUnchecked}
	switch {
	case !u.supported():
		u.view.State = updateUnsupported
	case outcome.Version != "":
		u.view.State, u.view.Available, u.view.Reason = updateFailed, outcome.Version, outcome.Reason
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
			if u.auto() && !u.check(ctx, false) {
				next = u.pace.again
			}
			check.Reset(jittered(next))
			u.installWhenIdle()
		case <-idle.C:
			u.installWhenIdle()
		case <-u.asked:
			u.folder.forget()
			u.check(ctx, true)
		case <-u.wanted:
			u.installNow()
		}
	}
}

func (u *updater) check(ctx context.Context, asked bool) bool {
	if u.changing() {
		return true
	}
	before := u.look()
	u.say(updateChecking, before.Available, "")
	rel, err := u.source.LatestApp(ctx, u.place.kind)
	if update.CodeOf(err) == update.CodeNoPackages {
		u.drop()
		u.say(updateNone, "", "")
		return true
	}
	verdict := update.Current
	if err == nil {
		verdict, err = update.JudgeApp(u.version, rel)
	}
	switch reason := reasonOf(err, reasonUnreachable); {
	case update.CodeOf(err) == update.CodeDowngrade || err == nil && verdict == update.Current:
		u.drop()
		u.say(updateCurrent, "", "")
		return true
	case err != nil && (reason == reasonMajor || reason == reasonProtocol):
		u.drop()
		u.say(updateManual, rel.Version, reason)
		return true
	case err != nil:
		if reason == reasonUnreachable && u.kept() != nil {
			u.say(updateReady, before.Available, "")
			return false
		}
		u.drop()
		u.say(updateFailed, "", reason)
		return false
	}
	return u.take(ctx, rel, asked)
}

func (u *updater) take(ctx context.Context, rel update.Release, asked bool) bool {
	if u.place.kind == update.AppDeb {
		u.keep(&rel)
		u.say(updateManual, rel.Version, reasonDeb)
		return true
	}
	if u.place.problem != "" {
		u.say(updateFailed, rel.Version, u.place.problem)
		return true
	}
	if refused := u.folder.refused(); !asked && refused.Version == rel.Version {
		u.say(updateFailed, rel.Version, refused.Reason)
		return true
	}
	if kept := u.kept(); kept != nil && *kept == rel {
		u.say(updateReady, rel.Version, "")
		return true
	}
	u.drop()
	u.say(updateDownloading, rel.Version, "")
	if err := u.download(ctx, rel); err != nil {
		log.Printf("update: %v", err)
		u.say(updateFailed, rel.Version, reasonOf(err, reasonDisk))
		return false
	}
	u.keep(&rel)
	u.say(updateReady, rel.Version, "")
	return true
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
		_ = root.Remove(name)
		log.Printf("update: %v", err)
		return reasonOf(err, reasonPackage)
	}
	return nil
}

func (u *updater) keep(rel *update.Release) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.found = rel
}

func (u *updater) drop() { u.keep(nil) }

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

func (u *updater) journal(rel update.Release) journal {
	j := journal{ID: newUpdateID(), Phase: phasePrepared, Kind: u.place.kind, Target: u.place.target, From: u.version, To: rel.Version, SHA256: rel.File.SHA256}
	j.ClientRan, j.Hidden, j.Window = u.facts()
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
	if rel == nil || !u.auto() {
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
	u.install(*rel, release)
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
	u.install(*rel, release)
}

func (u *updater) install(rel update.Release, release func()) {
	u.say(updateInstalling, rel.Version, "")
	if err := u.handOff(u.journal(rel)); err != nil {
		log.Printf("update: %v", err)
		release()
		u.drop()
		_ = u.folder.refuse(rel.Version, reasonInstall)
		u.say(updateFailed, rel.Version, reasonInstall)
		return
	}
	u.quit()
}
