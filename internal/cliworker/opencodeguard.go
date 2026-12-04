package cliworker

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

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
	if p != AllowAll {
		rules = append(rules, openCodeRule{Action: "execute", Resource: "*", Effect: "deny"})
	}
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

var (
	slotLockTries = 200
	slotLockPause = 25 * time.Millisecond
)

type resetPauses struct {
	afterOpen  func()
	afterClear func()
	afterMake  func(name string)
	contended  func()
}

type settingsHold struct {
	layoutRoot string
	slotPath   string
	homePath   string
	slot       *os.Root
	home       *os.Root
	lock       *os.File
	config     *os.Root
	approvals  *approvalDatabase
}

func (h *settingsHold) Close() {
	if h.config != nil {
		h.config.Close()
	}
	if h.lock != nil {
		h.lock.Close()
	}
	h.slot.Close()
	h.home.Close()
}

func (h *settingsHold) Exec(start func() error) error {
	defer h.Close()
	if err := h.Verify(); err != nil {
		return fmt.Errorf("checking OpenCode's settings: %w", err)
	}
	return start()
}

func (h *settingsHold) Verify() error {
	if err := sameDirectory(h.layoutRoot, h.slotPath, h.slot); err != nil {
		return err
	}
	if err := sameDirectory(h.layoutRoot, h.homePath, h.home); err != nil {
		return err
	}
	if err := h.homeSettingsAreAbsent(); err != nil {
		return err
	}
	if err := h.configIsNamed("config"); err != nil {
		return err
	}
	entries, err := fs.ReadDir(h.config.FS(), ".")
	if err == nil && len(entries) > 0 {
		err = errors.New("a settings directory that is not empty")
	}
	if err == nil && h.approvals != nil {
		err = h.approvals.verify()
	}
	return err
}

func (h *settingsHold) homeSettingsAreAbsent() error {
	_, err := h.home.Lstat(".opencode")
	if err == nil {
		return errors.New("home settings that the cleanup removed")
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (h *settingsHold) configIsNamed(name string) error {
	named, err := h.slot.Lstat(name)
	if err != nil {
		return err
	}
	held, err := h.config.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(named, held) {
		return errors.New("a settings directory that the cleanup did not make")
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
	h := &settingsHold{layoutRoot: layoutRoot, slotPath: slotPath, homePath: homePath, slot: slot, home: home}
	if h.lock, err = lockSlot(slot, pauses.contended); err == nil {
		err = h.recreate(pauses)
	}
	if err != nil {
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
	if err := h.makeConfig(pauses.afterMake); err != nil {
		return err
	}
	if err := h.clearApprovals(); err != nil {
		return err
	}
	return h.Verify()
}

func (h *settingsHold) makeConfig(afterMake func(name string)) error {
	if _, err := h.slot.Lstat("config"); err == nil {
		return errors.New("a settings directory that the cleanup did not make")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	staging := ".config-" + rand.Text()
	if err := h.slot.Mkdir(staging, 0o700); err != nil {
		return err
	}
	var err error
	if h.config, err = h.slot.OpenRoot(staging); err == nil {
		if afterMake != nil {
			afterMake(staging)
		}
		if err = h.configIsNamed(staging); err == nil {
			err = h.slot.Rename(staging, "config")
		}
	}
	if err != nil {
		_ = h.slot.Remove(staging)
	}
	return err
}

func lockSlot(slot *os.Root, contended func()) (*os.File, error) {
	dir, err := slot.Open(".")
	if err != nil {
		return nil, err
	}
	for range slotLockTries {
		if err := lockfile.Try(dir); err == nil {
			return dir, nil
		} else if !errors.Is(err, lockfile.ErrLocked) {
			dir.Close()
			return nil, err
		}
		if contended != nil {
			contended()
		}
		time.Sleep(slotLockPause)
	}
	dir.Close()
	return nil, errors.New("another turn of this account is still preparing OpenCode's settings")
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
