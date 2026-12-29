package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"taskto.ai/taskto/internal/lockfile"
)

const (
	helperReady   = "ready"
	helperWait    = 20 * time.Second
	healthyWithin = 2 * time.Minute
	healthyEvery  = 200 * time.Millisecond
)

type launched struct {
	ended <-chan struct{}
	end   func()
}

type platform interface {
	replace(j journal, folder updateFolder) error
	restore(j journal, folder updateFolder) error
	launch(j journal, output io.Writer) (launched, error)
	settled(j journal, folder updateFolder)
	left()
}

type helper struct {
	folder   updateFolder
	platform platform
	within   time.Duration
	output   io.Writer
	unlock   func()
	full     func() bool
	ends     func() bool
}

func applyUpdate(data string) error {
	folder := updatesIn(data)
	output, err := os.OpenFile(folder.path("update.log"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer output.Close()
	log.SetOutput(output)
	h := helper{folder: folder, platform: systemPlatform{}, within: healthyWithin, output: output, ends: sessionEnds, full: func() bool { return diskIsFull(folder.write("room.json", helperReady)) }}
	err = h.run(os.Stdin, func() { fmt.Println(helperReady) })
	if err != nil {
		log.Printf("update: %v", err)
	}
	return err
}

func (h *helper) run(app io.Reader, ready func()) error {
	if err := h.lock(); err != nil {
		return err
	}
	defer func() { h.unlock() }()
	ready()
	_, _ = io.Copy(io.Discard, app)
	j, found := h.folder.load()
	if !found {
		return errors.New("there is no update to finish")
	}
	switch j.Phase {
	case phasePrepared:
		if j.Quit && h.ends != nil && h.ends() {
			log.Print("update: the session ends, so the new version waits for the next start")
			return nil
		}
		return h.install(j)
	case phaseInstalled:
		if !j.Quit {
			return h.prove(j)
		}
	case phaseReplacing, phaseReplaced:
		return h.goBack(j, j.cutOff())
	}
	return nil
}

func (h *helper) lock() error {
	lock, err := lockfile.Lock(h.folder.lock())
	if err == nil {
		h.unlock = sync.OnceFunc(func() { _ = lock.Close() })
	}
	return err
}

func (h *helper) locks() bool { return h.lock() == nil }

func (h *helper) install(j journal) error {
	if err := h.folder.holds(j.Kind, j.SHA256); err != nil {
		return h.goBack(j, reasonOf(err, reasonDownload))
	}
	if err := h.enter(&j, phaseReplacing); err != nil {
		return errors.Join(err, h.goBack(j, reasonDisk))
	}
	if err := h.platform.replace(j, h.folder); err != nil {
		log.Printf("update: %v", err)
		return h.goBack(j, reasonOf(err, reasonInstall))
	}
	if j.Quit {
		return h.leave(j)
	}
	return h.prove(j)
}

func (h *helper) leave(j journal) error {
	if err := h.enter(&j, phaseInstalled); err != nil {
		return errors.Join(err, h.goBack(j, reasonDisk))
	}
	log.Printf("update: %s waits for its first start", j.To)
	h.platform.left()
	h.unlock()
	if !h.folder.wanted() || !h.locks() {
		return nil
	}
	now, found := h.folder.load()
	if !found || now.ID != j.ID || now.Phase != phaseInstalled || !now.Quit {
		return nil
	}
	return h.prove(now)
}

func (h *helper) prove(j journal) error {
	j.Quit, j.Starts = false, 1
	if err := h.enter(&j, phaseReplaced); err != nil {
		return errors.Join(err, h.goBack(j, reasonDisk))
	}
	app, err := h.platform.launch(j, h.output)
	if err != nil {
		log.Printf("update: %v", err)
		return h.goBack(j, reasonNotHealthy)
	}
	if !h.healthy(app, j.ID) {
		app.end()
		if h.full != nil && h.full() {
			return h.goBack(j, reasonDisk)
		}
		return h.goBack(j, reasonNotHealthy)
	}
	log.Printf("update: %s runs in place of %s", j.To, j.From)
	h.platform.settled(j, h.folder)
	h.folder.forget()
	h.folder.clear()
	return nil
}

func (h *helper) enter(j *journal, phase updatePhase) error {
	j.Phase = phase
	log.Printf("update: %s", phase)
	return h.folder.save(*j)
}

func (h *helper) healthy(app launched, id string) bool {
	timeout := time.After(h.within)
	every := time.NewTicker(healthyEvery)
	defer every.Stop()
	for {
		select {
		case <-every.C:
			if h.folder.isHealthy(id) {
				return true
			}
		case <-app.ended:
			return h.folder.isHealthy(id)
		case <-timeout:
			return false
		}
	}
}

func (h *helper) goBack(j journal, reason updateReason) error {
	log.Printf("update: back to %s: %s", j.From, reason)
	quit := j.Quit
	j.Quit, j.Reason = false, reason
	phase := phaseRolledBack
	failure := h.platform.restore(j, h.folder)
	if failure != nil {
		phase, j.Reason = phaseStuck, reasonRestore
	} else {
		h.platform.settled(j, h.folder)
	}
	unsaved := h.enter(&j, phase)
	if unsaved != nil {
		_ = os.Remove(h.folder.pack(j.Kind))
		unsaved = h.enter(&j, phase)
	}
	if unsaved != nil {
		failure = errors.Join(failure, unsaved)
		h.folder.end()
	}
	if h.unlock != nil {
		h.unlock()
	}
	if quit && !h.folder.wanted() {
		return failure
	}
	_, err := h.platform.launch(j, h.output)
	return errors.Join(failure, err)
}

type handOver struct {
	folder updateFolder
	held   io.Closer
}

func (o *handOver) start(j journal) error {
	o.folder.unwant()
	program, err := helperProgram(o.folder)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(context.Background(), program, "-apply-update")
	cmd.Dir = filepath.Dir(program)
	detach(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := startDetached(cmd); err != nil {
		return err
	}
	if err = o.wait(stdout); err == nil {
		err = o.folder.save(j)
	}
	if err == nil {
		o.held = stdin
		return nil
	}
	_ = stdin.Close()
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	return fmt.Errorf("the update's helper did not start: %w", err)
}

func (o *handOver) wait(stdout io.Reader) error {
	said := make(chan error, 1)
	go func() {
		line, err := bufio.NewReader(stdout).ReadString('\n')
		if err == nil && line != helperReady+"\n" {
			err = errors.New("the helper said something else")
		}
		said <- err
	}()
	select {
	case err := <-said:
		return err
	case <-time.After(helperWait):
		return errors.New("the helper said nothing")
	}
}
