package cliworker

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"taskto.ai/taskto/internal/cliworker/opencodeacp"
	"taskto.ai/taskto/internal/lockfile"
)

var openCodeAgents = []string{"build", "plan", "general", "explore", "compaction", "summary", "title"}

type openCodeRule struct {
	Action   string `json:"action"`
	Resource string `json:"resource"`
	Effect   string `json:"effect"`
}

type openCodeAgent struct {
	Permissions []openCodeRule `json:"permissions"`
}

type openCodeSettings struct {
	Permissions []openCodeRule           `json:"permissions"`
	Agents      map[string]openCodeAgent `json:"agents"`
}

func openCodeSettingsFor(p Permissions) string {
	effect := "ask"
	if p == AllowAll {
		effect = "allow"
	}
	rules := []openCodeRule{{Action: "*", Resource: "*", Effect: effect}}
	s := openCodeSettings{Permissions: rules, Agents: make(map[string]openCodeAgent, len(openCodeAgents))}
	for _, name := range openCodeAgents {
		s.Agents[name] = openCodeAgent{Permissions: rules}
	}
	b, _ := json.Marshal(s)
	return string(b)
}

func openCodeEnv(p Permissions) []string {
	return []string{
		"OPENCODE_CONFIG_CONTENT=" + openCodeSettingsFor(p),
		"OPENCODE_DISABLE_PROJECT_CONFIG=1",
		"OPENCODE_CONFIG_PROJECT_DISABLE=1",
		"OPENCODE_DISABLE_CLAUDE_CODE=1",
		"OPENCODE_DISABLE_AUTOUPDATE=1",
	}
}

func openCodeOverrides(extra []string) []string {
	var kept []string
	for _, kv := range extra {
		name, _, _ := strings.Cut(kv, "=")
		if name == "HOME" || name == "TMPDIR" || strings.HasPrefix(name, "XDG_") || strings.HasPrefix(name, "OPENCODE_") {
			continue
		}
		kept = append(kept, kv)
	}
	return kept
}

const slotLockName = "reset.lock"

var (
	slotLockTries = 200
	slotLockPause = 25 * time.Millisecond
	errLockMoved  = errors.New("a lock file that changed while it was locked")
)

type resetPauses struct {
	afterOpen  func()
	afterClear func()
	afterLock  func()
	contended  func()
}

type settingsHold struct {
	layoutRoot string
	slotPath   string
	homePath   string
	slot       *os.Root
	home       *os.Root
	lock       *os.File
	config     os.FileInfo
}

func (h *settingsHold) Close() {
	h.lock.Close()
	h.slot.Close()
	h.home.Close()
}

func (h *settingsHold) Verify() error {
	if err := sameDirectory(h.layoutRoot, h.slotPath, h.slot); err != nil {
		return err
	}
	if err := sameDirectory(h.layoutRoot, h.homePath, h.home); err != nil {
		return err
	}
	named, err := h.slot.Lstat("config")
	if err != nil {
		return err
	}
	if !os.SameFile(named, h.config) {
		return errors.New("a settings directory that the cleanup did not make")
	}
	dir, err := h.slot.Open("config")
	if err != nil {
		return err
	}
	defer dir.Close()
	if names, err := dir.Readdirnames(1); err != nil && !errors.Is(err, io.EOF) || len(names) > 0 {
		return errors.New("a settings directory that is not empty")
	}
	return nil
}

func holdOpenCodeSettings(layoutRoot, slotPath, homePath string, pauses resetPauses) (*settingsHold, error) {
	slot, err := openUnlinked(layoutRoot, slotPath)
	if err != nil {
		return nil, err
	}
	home, err := openUnlinked(layoutRoot, homePath)
	if err != nil {
		slot.Close()
		return nil, err
	}
	lock, err := lockSlot(slot, pauses)
	if err != nil {
		slot.Close()
		home.Close()
		return nil, err
	}
	h := &settingsHold{layoutRoot: layoutRoot, slotPath: slotPath, homePath: homePath, slot: slot, home: home, lock: lock}
	if err := h.recreate(pauses); err != nil {
		h.Close()
		return nil, err
	}
	return h, nil
}

func (h *settingsHold) recreate(pauses resetPauses) error {
	if pauses.afterOpen != nil {
		pauses.afterOpen()
	}
	if err := clearBelow(h.slot, "config"); err != nil {
		return err
	}
	if err := clearBelow(h.home, ".opencode"); err != nil {
		return err
	}
	if pauses.afterClear != nil {
		pauses.afterClear()
	}
	if err := h.slot.Mkdir("config", 0o700); err != nil {
		return err
	}
	info, err := h.slot.Lstat("config")
	if err != nil {
		return err
	}
	h.config = info
	return h.Verify()
}

func lockSlot(slot *os.Root, pauses resetPauses) (*os.File, error) {
	for range slotLockTries {
		f, err := tryLockSlot(slot, pauses.afterLock)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, lockfile.ErrLocked) && !errors.Is(err, errLockMoved) {
			return nil, err
		}
		if pauses.contended != nil {
			pauses.contended()
		}
		time.Sleep(slotLockPause)
	}
	return nil, errors.New("another turn of this account is still preparing OpenCode's settings")
}

func tryLockSlot(slot *os.Root, afterLock func()) (*os.File, error) {
	f, err := slot.OpenFile(slotLockName, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockfile.Try(f); err != nil {
		f.Close()
		return nil, err
	}
	if afterLock != nil {
		afterLock()
	}
	held, err := f.Stat()
	if err == nil {
		var named os.FileInfo
		if named, err = slot.Lstat(slotLockName); err == nil && !os.SameFile(held, named) {
			err = errLockMoved
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func openUnlinked(layoutRoot, path string) (*os.Root, error) {
	opened, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	if err := sameDirectory(layoutRoot, path, opened); err != nil {
		opened.Close()
		return nil, err
	}
	return opened, nil
}

func sameDirectory(layoutRoot, path string, opened *os.Root) error {
	if err := noLinks(layoutRoot, path); err != nil {
		return err
	}
	held, err := opened.Stat(".")
	if err != nil {
		return err
	}
	named, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(held, named) {
		return errors.New("a directory that changed while it was opened")
	}
	return nil
}

func noLinks(root, path string) error {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("a directory outside the worker's layout")
	}
	current := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("a linked directory in the way")
		}
	}
	return nil
}

func clearBelow(root *os.Root, name string) error {
	if err := root.RemoveAll(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func settleOpenCode(done Event, bypassed bool, stopped stopReason, cancelled, waitFailed bool, timeout time.Duration) Event {
	switch {
	case bypassed:
		done.Status, done.Text = StatusFailed, opencodeacp.ErrApprovalBypass.Error()
	case stopped == stopByTimeout:
		done.Status, done.Text = StatusFailed, fmt.Sprintf("the CLI ran longer than %s and was stopped", timeout)
	case stopped == stopByUser || cancelled:
		done.Status, done.Text = StatusStopped, "stopped"
	case done.Status == StatusOK && waitFailed:
		done.Status, done.Text = StatusFailed, "OpenCode exited unsuccessfully"
	}
	return done
}
