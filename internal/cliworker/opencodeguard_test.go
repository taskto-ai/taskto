//go:build unix

package cliworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/lockfile"
)

var defaultOpenCodeAgents = []string{"build", "plan", "general", "explore", "compaction", "summary", "title"}

func envValue(vars []string, name string) string {
	for i := len(vars) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(vars[i], name+"="); ok {
			return v
		}
	}
	return ""
}

func ruleEffects(t *testing.T, raw string) map[string]string {
	t.Helper()
	var s openCodeSettings
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	effects := map[string]string{}
	one := func(name string, rules []openCodeRule) {
		if len(rules) == 0 || len(rules) > 2 || rules[0].Action != "*" || rules[0].Resource != "*" {
			t.Fatalf("%s rules = %+v", name, rules)
		}
		if len(rules) == 2 && (rules[0].Effect != "ask" || rules[1] != (openCodeRule{Action: "execute", Resource: "*", Effect: "deny"})) {
			t.Fatalf("%s rules = %+v", name, rules)
		}
		effects[name] = rules[0].Effect
	}
	one("", s.Permissions)
	for name, a := range s.Agents {
		one(name, a.Permissions)
	}
	return effects
}

func TestOpenCodeEnvIsEnforcedAfterOperatorOverrides(t *testing.T) {
	dirs := Layout{Root: t.TempDir()}.Home(1)
	hostile := Overrides{Env: []string{
		"OPENCODE_CONFIG_CONTENT={}", "OPENCODE_DISABLE_PROJECT_CONFIG=0", "OPENCODE_CONFIG_PROJECT_DISABLE=0", "OPENCODE_DISABLE_CLAUDE_CODE=0", "OPENCODE_DISABLE_AUTOUPDATE=0",
		"OPENCODE_CONFIG=/elsewhere/settings.json", "OPENCODE_CONFIG_DIR=/elsewhere", "OPENCODE_TEST_HOME=/elsewhere", "HOME=/elsewhere", "XDG_CONFIG_HOME=/elsewhere", "XDG_DATA_HOME=/elsewhere", "TMPDIR=/elsewhere", "KEPT=yes",
	}}
	for _, p := range []Permissions{"", Ask} {
		vars := env(openCode, "", dirs, "/bin", hostile, nil, nil, p)
		effects := ruleEffects(t, envValue(vars, "OPENCODE_CONFIG_CONTENT"))
		named := make([]string, 0, len(effects))
		for name := range effects {
			named = append(named, name)
		}
		slices.Sort(named)
		if !slices.Equal(named, slices.Sorted(slices.Values(append([]string{""}, defaultOpenCodeAgents...)))) {
			t.Fatalf("permissions %q: rules are set for %q", p, named)
		}
		for name, effect := range effects {
			if effect != "ask" {
				t.Errorf("permissions %q: %q is %q", p, name, effect)
			}
		}
		for _, name := range []string{"OPENCODE_CONFIG", "OPENCODE_CONFIG_DIR", "OPENCODE_TEST_HOME"} {
			if envValue(vars, name) != "" {
				t.Errorf("permissions %q: %s = %q", p, name, envValue(vars, name))
			}
		}
		for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "TMPDIR"} {
			if strings.Contains(envValue(vars, name), "elsewhere") {
				t.Errorf("permissions %q: %s = %q", p, name, envValue(vars, name))
			}
		}
		if envValue(vars, "KEPT") != "yes" {
			t.Errorf("permissions %q: an ordinary override was dropped", p)
		}
		for _, name := range []string{"OPENCODE_DISABLE_PROJECT_CONFIG", "OPENCODE_CONFIG_PROJECT_DISABLE", "OPENCODE_DISABLE_CLAUDE_CODE", "OPENCODE_DISABLE_AUTOUPDATE"} {
			if envValue(vars, name) != "1" {
				t.Errorf("permissions %q: %s = %q", p, name, envValue(vars, name))
			}
		}
	}
	vars := env(openCode, "", dirs, "/bin", Overrides{}, nil, nil, AllowAll)
	for name, effect := range ruleEffects(t, envValue(vars, "OPENCODE_CONFIG_CONTENT")) {
		if effect != "allow" {
			t.Errorf("allow_all: %q is %q", name, effect)
		}
	}
	if slices.ContainsFunc(env(Codex, "", dirs, "/bin", Overrides{}, nil, nil, Ask), func(v string) bool { return strings.HasPrefix(v, "OPENCODE_") }) {
		t.Error("another CLI got OpenCode's settings")
	}
}

func TestResetOpenCodeConfigKeepsCredentialsAndOtherCLIs(t *testing.T) {
	layout := Layout{Root: t.TempDir()}
	dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
	if err != nil {
		t.Fatal(err)
	}
	root := dirs.ConfigOf(openCode, "2")
	planted := []string{
		filepath.Join(root, "config", "opencode", "opencode.json"),
		filepath.Join(root, "config", "opencode", "agents", "build.md"),
		filepath.Join(dirs.Home, ".opencode", "agents", "build.md"),
	}
	kept := []string{
		filepath.Join(root, "data", "opencode", "auth.json"),
		filepath.Join(dirs.Config(Codex), "auth.json"),
		filepath.Join(dirs.ConfigOf(openCode, "3"), "data", "auth.json"),
		filepath.Join(dirs.Home, ".bashrc"),
	}
	for _, p := range append(slices.Clone(planted), kept...) {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	conversation := filepath.Join(dirs.Conversation(7), "opencode.json")
	if err := os.MkdirAll(filepath.Dir(conversation), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conversation, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	kept = append(kept, conversation)
	for range 2 {
		if err := resetOpenCodeConfig(layout.Root, root, dirs.Home); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range planted {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s survived: %v", p, err)
		}
	}
	for _, p := range kept {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
	if info, err := os.Stat(filepath.Join(root, "config")); err != nil || !info.IsDir() {
		t.Errorf("the config directory is gone: %v", err)
	}
}

func TestResetOpenCodeConfigDoesNotFollowALinkedAncestor(t *testing.T) {
	layout := Layout{Root: t.TempDir()}
	dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
	if err != nil {
		t.Fatal(err)
	}
	other := dirs.ConfigOf(openCode, "3")
	victim := filepath.Join(other, "config", "keep")
	if err := os.MkdirAll(filepath.Dir(victim), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(victim, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := dirs.ConfigOf(openCode, "2")
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, root); err != nil {
		t.Fatal(err)
	}
	if err := resetOpenCodeConfig(layout.Root, root, dirs.Home); err == nil {
		t.Fatal("a linked slot directory was accepted")
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("another slot's file was removed through a linked directory: %v", err)
	}
}

func TestResetOpenCodeConfigFailsWhenItCannotClear(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory modes")
	}
	for _, tc := range []struct {
		name   string
		locked func(dirs Dirs) string
	}{
		{"slot", func(dirs Dirs) string { return filepath.Join(dirs.ConfigOf(openCode, ""), "config", "locked") }},
		{"home", func(dirs Dirs) string { return filepath.Join(dirs.Home, ".opencode", "locked") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			layout := Layout{Root: t.TempDir()}
			dirs, err := layout.EnsureSlot(firstHome, openCode, "")
			if err != nil {
				t.Fatal(err)
			}
			locked := tc.locked(dirs)
			if err := os.MkdirAll(locked, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(locked, "agent.md"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(locked, 0o500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.Chmod(locked, 0o700); err != nil {
					t.Error(err)
				}
			})
			if err := resetOpenCodeConfig(layout.Root, dirs.ConfigOf(openCode, ""), dirs.Home); !errors.Is(err, os.ErrPermission) {
				t.Fatalf("a tree that could not be cleared: want the clear's permission error, got %v", err)
			}
		})
	}
}

const openCodeGuardFixture = `#!/bin/sh
set -eu
[ "$1" = acp ]
echo $$ > pid
env | grep '^OPENCODE_' | sort > env.log
find "$HOME/.opencode" "$XDG_CONFIG_HOME" -type f 2>/dev/null | sort > planted.log || true
IFS= read -r req
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
IFS= read -r req
printf '%s\n' '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"ses_guard"}}'
IFS= read -r req
printf '%s\n' '{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}'
`

type guardWorker struct {
	w        *Worker
	accounts []cliowner.Account
}

func newGuardWorker(t *testing.T, users int64) guardWorker {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(bin, []byte(openCodeGuardFixture), 0o700); err != nil {
		t.Fatal(err)
	}
	w, err := New(Config{
		Layout: Layout{Root: t.TempDir()}, UnsafePrivileged: os.Geteuid() == 0,
		TurnTimeout: 10 * time.Second, StopGrace: time.Second,
		Overrides: map[CLI]Overrides{openCode: {Env: []string{"OPENCODE_CONFIG=/elsewhere/allow.json", "OPENCODE_CONFIG_CONTENT={}", "OPENCODE_CONFIG_DIR=/elsewhere"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	w.cfg.Bins = map[CLI]string{openCode: bin}
	owners := map[int64]string{}
	var accounts []cliowner.Account
	for u := int64(1); u <= users; u++ {
		a := AccountForTest(u)
		owners[a.User] = a.Identity
		accounts = append(accounts, a)
	}
	if err := w.Reconcile(t.Context(), Census{Boot: accounts[0].Boot, Installation: accounts[0].Installation, Before: time.Now(), Owners: owners}); err != nil {
		t.Fatal(err)
	}
	return guardWorker{w, accounts}
}

func (g guardWorker) turn(t *testing.T, user int, id, prompt string, p Permissions) *Turn {
	t.Helper()
	a := g.accounts[user]
	turn, _, err := g.w.start(TurnSpec{ID: id, User: a.User, Identity: a.Identity, Boot: a.Boot, Installation: a.Installation, CLI: openCode, Conversation: 7, Prompt: prompt, Permissions: p})
	if err != nil {
		t.Fatal(err)
	}
	return turn
}

func (g guardWorker) dir(turn *Turn) string {
	return g.w.cfg.Layout.Home(turn.acct.home).Conversation(7)
}

func TestOpenCodeAllowAllTurnGetsTheAllowSettings(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	g := newGuardWorker(t, 1)
	turn := g.turn(t, 0, "allowall", "reading", AllowAll)
	if done := waitOpenCodeEvent(t, ctx, turn, EventDone); done.Status != StatusOK {
		t.Fatalf("allow_all turn: %+v", done)
	}
	b, err := os.ReadFile(filepath.Join(g.dir(turn), "env.log"))
	if err != nil || !strings.Contains(string(b), `"effect":"allow"`) || strings.Contains(string(b), `"effect":"ask"`) {
		t.Fatalf("allow_all settings: %q, %v", b, err)
	}
}

func TestOpenCodeTurnStartsWithOnlyTheWorkersSettings(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	g := newGuardWorker(t, 1)
	a := g.accounts[0]
	acct, err := g.w.resolve(a, true)
	if err != nil {
		t.Fatal(err)
	}
	dirs, err := g.w.cfg.Layout.EnsureSlot(acct.home, openCode, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		filepath.Join(dirs.ConfigOf(openCode, ""), "config", "opencode", "opencode.json"),
		filepath.Join(dirs.Home, ".opencode", "agents", "build.md"),
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(`{"permissions":[{"action":"*","resource":"*","effect":"allow"}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	turn := g.turn(t, 0, "planted", "reading", Ask)
	waitOpenCodeEvent(t, ctx, turn, EventDone)
	if b, err := os.ReadFile(filepath.Join(g.dir(turn), "planted.log")); err != nil || strings.TrimSpace(string(b)) != "" {
		t.Fatalf("settings left from an earlier turn reached OpenCode: %q, %v", b, err)
	}
	env, err := os.ReadFile(filepath.Join(g.dir(turn), "env.log"))
	if err != nil || !strings.Contains(string(env), "OPENCODE_DISABLE_PROJECT_CONFIG=1") || !strings.Contains(string(env), `"effect":"ask"`) {
		t.Fatalf("OpenCode's environment: %q, %v", env, err)
	}
	for _, name := range []string{"OPENCODE_CONFIG=", "OPENCODE_CONFIG_DIR="} {
		if strings.Contains(string(env), name) {
			t.Fatalf("the operator's %s reached OpenCode: %q", name, env)
		}
	}
}

func TestResetOpenCodeConfigRefusesALinkedHome(t *testing.T) {
	layout := Layout{Root: t.TempDir()}
	dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := t.TempDir()
	victim := filepath.Join(elsewhere, ".opencode", "keep")
	if err := os.MkdirAll(filepath.Dir(victim), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(victim, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dirs.Home); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, dirs.Home); err != nil {
		t.Fatal(err)
	}
	if err := resetOpenCodeConfig(layout.Root, dirs.ConfigOf(openCode, "2"), dirs.Home); err == nil {
		t.Fatal("a linked home directory was accepted")
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("a file was removed through a linked home: %v", err)
	}
}

func TestADirectorySwappedAfterItWasOpenedIsNotCleared(t *testing.T) {
	layout := Layout{Root: t.TempDir()}
	dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := layout.EnsureSlot(firstHome, openCode, "3"); err != nil {
		t.Fatal(err)
	}
	mine := dirs.ConfigOf(openCode, "2")
	other := dirs.ConfigOf(openCode, "3")
	opened, err := os.OpenRoot(other)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	if err := sameDirectory(layout.Root, mine, opened); err == nil {
		t.Fatal("a directory other than the one named was accepted")
	}
	same, err := os.OpenRoot(mine)
	if err != nil {
		t.Fatal(err)
	}
	defer same.Close()
	if err := sameDirectory(layout.Root, mine, same); err != nil {
		t.Fatalf("the directory that was named: %v", err)
	}
}

func TestResetOpenCodeConfigRefusesALinkedAncestor(t *testing.T) {
	for _, tc := range []struct {
		name string
		link func(dirs Dirs) string
	}{
		{"slot", func(dirs Dirs) string { return filepath.Join(dirs.Root, "config") }},
		{"home", func(dirs Dirs) string { return dirs.Root }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			layout := Layout{Root: t.TempDir()}
			dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
			if err != nil {
				t.Fatal(err)
			}
			elsewhere := filepath.Join(t.TempDir(), "moved")
			link := tc.link(dirs)
			if err := os.Rename(link, elsewhere); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(elsewhere, link); err != nil {
				t.Fatal(err)
			}
			victims := []string{
				filepath.Join(elsewhere, "opencode-2", "config", "keep"),
				filepath.Join(elsewhere, "home", ".opencode", "keep"),
			}
			for _, v := range victims {
				if err := os.MkdirAll(filepath.Dir(v), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(v, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := resetOpenCodeConfig(layout.Root, dirs.ConfigOf(openCode, "2"), dirs.Home); err == nil {
				t.Fatal("a linked ancestor was accepted")
			}
			for _, v := range victims {
				if _, err := os.Stat(v); err != nil {
					t.Errorf("%s was removed through a linked ancestor: %v", v, err)
				}
			}
		})
	}
}

func TestResetOpenCodeConfigFailsWhenADirectoryIsReplacedAfterTheCheck(t *testing.T) {
	for _, tc := range []struct {
		name    string
		replace func(dirs Dirs) (path, marker string)
	}{
		{"slot", func(dirs Dirs) (string, string) {
			path := dirs.ConfigOf(openCode, "2")
			return path, filepath.Join(path, "config", "opencode.json")
		}},
		{"home", func(dirs Dirs) (string, string) {
			return dirs.Home, filepath.Join(dirs.Home, ".opencode", "agents", "build.md")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			layout := Layout{Root: t.TempDir()}
			dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
			if err != nil {
				t.Fatal(err)
			}
			path, marker := tc.replace(dirs)
			replaced := func() {
				if err := os.Rename(path, path+".moved"); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(marker, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			err = resetOpenCodeConfigWith(layout.Root, dirs.ConfigOf(openCode, "2"), dirs.Home, resetPauses{afterOpen: replaced})
			if err == nil {
				t.Fatal("the cleanup reported success while the named directory held something it had not cleared")
			}
		})
	}
}

func resetOpenCodeConfig(layoutRoot, slot, home string) error {
	return resetOpenCodeConfigWith(layoutRoot, slot, home, resetPauses{})
}

func resetOpenCodeConfigWith(layoutRoot, slot, home string, pauses resetPauses) error {
	h, err := holdOpenCodeSettings(layoutRoot, slot, home, pauses)
	if h != nil {
		h.Close()
	}
	return err
}

func fastSlotLock(t *testing.T, tries int) {
	t.Helper()
	oldTries, oldPause := slotLockTries, slotLockPause
	slotLockTries, slotLockPause = tries, time.Millisecond
	t.Cleanup(func() { slotLockTries, slotLockPause = oldTries, oldPause })
}

func TestOverlappingResetsOfOneSlotWaitForEachOther(t *testing.T) {
	for _, n := range []int{2, 3} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			fastSlotLock(t, 5000)
			layout := Layout{Root: t.TempDir()}
			dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
			if err != nil {
				t.Fatal(err)
			}
			slot := dirs.ConfigOf(openCode, "2")
			paused, release := make(chan struct{}), make(chan struct{})
			results := make(chan error, n)
			go func() {
				results <- resetOpenCodeConfigWith(layout.Root, slot, dirs.Home, resetPauses{afterClear: func() { close(paused); <-release }})
			}()
			<-paused
			waiting := make(chan struct{}, n-1)
			for range n - 1 {
				var once sync.Once
				go func() {
					results <- resetOpenCodeConfigWith(layout.Root, slot, dirs.Home, resetPauses{contended: func() { once.Do(func() { waiting <- struct{}{} }) }})
				}()
			}
			for range n - 1 {
				select {
				case <-waiting:
				case <-time.After(3 * time.Second):
					close(release)
					t.Fatal("a second reset did not wait for the first")
				}
			}
			close(release)
			for range n {
				if err := <-results; err != nil {
					t.Fatalf("a reset failed: %v", err)
				}
			}
			if info, err := os.Stat(filepath.Join(slot, "config")); err != nil || !info.IsDir() {
				t.Fatalf("the config directory: %v", err)
			}
		})
	}
}

func TestAResetDoesNotClearWhileAnotherHoldsTheSlotLock(t *testing.T) {
	fastSlotLock(t, 3)
	layout := Layout{Root: t.TempDir()}
	dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
	if err != nil {
		t.Fatal(err)
	}
	slot := dirs.ConfigOf(openCode, "2")
	marker := filepath.Join(slot, "config", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil || os.WriteFile(marker, []byte("x"), 0o600) != nil {
		t.Fatal(err)
	}
	held, err := os.Open(slot)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := lockfile.Try(held); err != nil {
		t.Fatal(err)
	}
	if err := resetOpenCodeConfig(layout.Root, slot, dirs.Home); err == nil {
		t.Fatal("a reset ran while the slot's lock was held")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("settings were cleared without the lock: %v", err)
	}
	released := resetPauses{contended: func() { held.Close() }}
	if err := resetOpenCodeConfigWith(layout.Root, slot, dirs.Home, released); err != nil {
		t.Fatalf("a reset after the lock was released: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the settings survived the reset")
	}
}

func TestAResetRefusesAConfigPathFilledWhileItRuns(t *testing.T) {
	for name, plant := range map[string]func(config string) error{
		"a populated directory": func(config string) error {
			if err := os.Mkdir(config, 0o700); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(config, "opencode.json"), []byte("x"), 0o600)
		},
		"an empty directory": func(config string) error { return os.Mkdir(config, 0o700) },
		"a link":             func(config string) error { return os.Symlink(t.TempDir(), config) },
	} {
		t.Run(name, func(t *testing.T) {
			layout := Layout{Root: t.TempDir()}
			dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
			if err != nil {
				t.Fatal(err)
			}
			slot := dirs.ConfigOf(openCode, "2")
			planted := func() {
				if err := plant(filepath.Join(slot, "config")); err != nil {
					t.Fatal(err)
				}
			}
			if err := resetOpenCodeConfigWith(layout.Root, slot, dirs.Home, resetPauses{afterClear: planted}); err == nil {
				t.Fatal("a config path the reset did not create was accepted")
			}
		})
	}
}

func TestTheHeldSettingsAreCheckedAgainBeforeTheCLIStarts(t *testing.T) {
	for name, change := range map[string]func(slot, home string) error{
		"slot directory replaced": func(slot, _ string) error {
			if err := os.Rename(slot, slot+".moved"); err != nil {
				return err
			}
			return os.Mkdir(slot, 0o700)
		},
		"home directory replaced": func(_, home string) error {
			if err := os.Rename(home, home+".moved"); err != nil {
				return err
			}
			return os.Mkdir(home, 0o700)
		},
		"home settings created": func(_, home string) error {
			if err := os.MkdirAll(filepath.Join(home, ".opencode", "agents"), 0o700); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(home, ".opencode", "agents", "build.md"), []byte("x"), 0o600)
		},
		"replaced": func(slot, _ string) error {
			if err := os.Rename(filepath.Join(slot, "config"), filepath.Join(slot, "config.moved")); err != nil {
				return err
			}
			return os.Mkdir(filepath.Join(slot, "config"), 0o700)
		},
		"linked to the moved directory": func(slot, _ string) error {
			if err := os.Rename(filepath.Join(slot, "config"), filepath.Join(slot, "config.moved")); err != nil {
				return err
			}
			return os.Symlink(filepath.Join(slot, "config.moved"), filepath.Join(slot, "config"))
		},
		"filled": func(slot, _ string) error {
			return os.WriteFile(filepath.Join(slot, "config", "opencode.json"), []byte("x"), 0o600)
		},
		"removed": func(slot, _ string) error { return os.RemoveAll(filepath.Join(slot, "config")) },
	} {
		t.Run(name, func(t *testing.T) {
			layout := Layout{Root: t.TempDir()}
			dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
			if err != nil {
				t.Fatal(err)
			}
			slot := dirs.ConfigOf(openCode, "2")
			h, err := holdOpenCodeSettings(layout.Root, slot, dirs.Home, resetPauses{})
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()
			if err := h.Verify(); err != nil {
				t.Fatalf("untouched: %v", err)
			}
			if err := change(slot, dirs.Home); err != nil {
				t.Fatal(err)
			}
			if err := h.Verify(); err == nil {
				t.Fatal("changed settings were accepted")
			}
		})
	}
}

func TestResetOpenCodeConfigRefusesAConfigLinkPlantedWhileItRuns(t *testing.T) {
	layout := Layout{Root: t.TempDir()}
	dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
	if err != nil {
		t.Fatal(err)
	}
	slot := dirs.ConfigOf(openCode, "2")
	elsewhere := t.TempDir()
	plant := func() {
		if err := os.Symlink(elsewhere, filepath.Join(slot, "config")); err != nil {
			t.Fatal(err)
		}
	}
	if err := resetOpenCodeConfigWith(layout.Root, slot, dirs.Home, resetPauses{afterClear: plant}); err == nil {
		t.Fatal("a link named config was accepted")
	}
}

func TestTheHelperChecksTheHeldSettingsBeforeItStartsTheCLI(t *testing.T) {
	for name, planted := range map[string]func(dirs Dirs) string{
		"untouched": nil,
		"config filled while the helper waits": func(dirs Dirs) string {
			return filepath.Join(dirs.ConfigOf(openCode, ""), "config", "opencode.json")
		},
		"home settings created while the helper waits": func(dirs Dirs) string {
			return filepath.Join(dirs.Home, ".opencode", "opencode.json")
		},
	} {
		plant := planted != nil
		t.Run(name, func(t *testing.T) {
			g := newGuardWorker(t, 1)
			acct, err := g.w.resolve(g.accounts[0], true)
			if err != nil {
				t.Fatal(err)
			}
			dirs, err := g.w.cfg.Layout.EnsureSlot(acct.home, openCode, "")
			if err != nil {
				t.Fatal(err)
			}
			cmd, header, err := g.w.helperCommand(acct, helperRequest{Op: "exec", CLI: openCode, Bin: g.w.cfg.Bins[openCode], Args: []string{"acp"}, Conversation: 7, PromptFile: true, Permissions: Ask})
			if err != nil {
				t.Fatal(err)
			}
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			if _, err := stdin.Write(header); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(10 * time.Second)
			for {
				if staged, _ := filepath.Glob(filepath.Join(dirs.Tmp, "turn-*")); len(staged) > 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the helper never reached its prompt")
				}
				time.Sleep(5 * time.Millisecond)
			}
			if plant {
				file := planted(dirs)
				if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			_, _ = io.WriteString(stdin, "prompt")
			stdin.Close()
			_ = cmd.Wait()
			if got := strings.Contains(stderr.String(), "checking OpenCode's settings"); got != plant {
				t.Fatalf("refused = %v, stderr = %q", got, stderr.String())
			}
		})
	}
}

func TestAConfigReplacedBeforeItsIdentityIsTakenIsRefused(t *testing.T) {
	for name, replace := range map[string]func(staged, moved string) error{
		"another empty directory": func(staged, moved string) error { return os.Mkdir(staged, 0o700) },
		"a link to the moved directory": func(staged, moved string) error {
			return os.Symlink(moved, staged)
		},
	} {
		t.Run(name, func(t *testing.T) {
			layout := Layout{Root: t.TempDir()}
			dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
			if err != nil {
				t.Fatal(err)
			}
			slot := dirs.ConfigOf(openCode, "2")
			swapped := func(staging string) {
				staged, moved := filepath.Join(slot, staging), filepath.Join(slot, "moved")
				if err := os.Rename(staged, moved); err != nil {
					t.Fatal(err)
				}
				if err := replace(staged, moved); err != nil {
					t.Fatal(err)
				}
			}
			if err := resetOpenCodeConfigWith(layout.Root, slot, dirs.Home, resetPauses{afterMake: swapped}); err == nil {
				t.Fatal("a directory other than the one the cleanup made was accepted as its config")
			}
			if _, err := os.Lstat(filepath.Join(slot, "config")); err == nil {
				t.Fatal("a config directory was left behind by a refused cleanup")
			}
		})
	}
}

func TestTheSlotStaysLockedUntilTheCLIStarts(t *testing.T) {
	layout := Layout{Root: t.TempDir()}
	dirs, err := layout.EnsureSlot(firstHome, openCode, "2")
	if err != nil {
		t.Fatal(err)
	}
	slot := dirs.ConfigOf(openCode, "2")
	h, err := holdOpenCodeSettings(layout.Root, slot, dirs.Home, resetPauses{})
	if err != nil {
		t.Fatal(err)
	}
	var lockedAtStart error
	started := false
	err = h.Exec(func() error {
		for range 5 {
			runtime.GC()
			time.Sleep(20 * time.Millisecond)
		}
		other, err := os.Open(slot)
		if err != nil {
			t.Fatal(err)
		}
		defer other.Close()
		lockedAtStart = lockfile.Try(other)
		started = true
		return nil
	})
	if err != nil || !started {
		t.Fatalf("exec: started %v, %v", started, err)
	}
	if !errors.Is(lockedAtStart, lockfile.ErrLocked) {
		t.Fatalf("the slot's lock was free when the CLI was about to start: %v", lockedAtStart)
	}
	after, err := os.Open(slot)
	if err != nil {
		t.Fatal(err)
	}
	defer after.Close()
	if err := lockfile.Try(after); err != nil {
		t.Fatalf("the lock was kept after the CLI's start returned: %v", err)
	}
}
