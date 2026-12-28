//go:build linux || darwin

package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"taskto.ai/taskto/internal/nodereport"
	"taskto.ai/taskto/internal/privcheck"
)

const (
	sudoRulesFile     = "sudo-rules.json"
	sudoRulesMaxBytes = 512
	sudoRulesVersion  = 1
	watchAccountEvery = 30 * time.Second
)

var (
	errSudoRulesNew      = fmt.Errorf("%w: nobody has accepted it. Read it and accept it in the taskto app, or with taskto node sudo-rules accept", errRulesUnaccepted)
	errSudoRulesChanged  = fmt.Errorf("%w: it is not the list that was accepted. Read it again and accept it in the taskto app, or with taskto node sudo-rules accept", errRulesUnaccepted)
	errSudoRulesWide     = errors.New("the sudo rules are too wide to accept, or could not be read with certainty")
	errSudoRulesMoved    = errors.New("the list changed while you read it: read it again")
	errSudoRulesRunning  = errors.New("the node is running: stop it first, so nothing an agent started can answer for you, then accept the list and start it again")
	errSudoRulesByAgent  = errors.New("this program was started by something that may not gain privileges, such as an agent's command or a terminal opened from taskto: accept the list in the taskto app or in a terminal of this computer")
	errNoSudoRules       = errors.New("this account has no command it may run as root without a password, so there is nothing to accept")
	errSudoRulesTerminal = errors.New("accept the list in a terminal of this computer, or in the taskto app")

	sudoMarkShape = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type sudoAcceptance struct {
	Version  int    `json:"version"`
	List     string `json:"list"`
	Accepted string `json:"accepted"`
}

func parseSudoAcceptance(data []byte) (sudoAcceptance, error) {
	var kept sudoAcceptance
	if err := json.Unmarshal(data, &kept); err != nil {
		return sudoAcceptance{}, err
	}
	again, err := json.Marshal(kept)
	if err != nil {
		return sudoAcceptance{}, err
	}
	if _, err := time.Parse(time.RFC3339, kept.Accepted); err != nil || kept.Version != sudoRulesVersion || !sudoMarkShape.MatchString(kept.List) || string(again) != strings.TrimSuffix(string(data), "\n") {
		return sudoAcceptance{}, fmt.Errorf("%s is damaged", sudoRulesFile)
	}
	return kept, nil
}

func readSudoAcceptance(state *os.Root) (mark string, found bool, err error) {
	data, found, err := readStateFile(state, sudoRulesFile, sudoRulesFile, sudoRulesMaxBytes)
	if err != nil || !found {
		return "", found, err
	}
	kept, err := parseSudoAcceptance(data)
	return kept.List, true, err
}

func readSudoAcceptanceAt(statePath string) func() (string, bool, error) {
	return func() (string, bool, error) {
		root, err := os.OpenRoot(statePath)
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, nil
		}
		if err != nil {
			return "", true, err
		}
		defer func() { _ = root.Close() }()
		return readSudoAcceptance(root)
	}
}

func forgetSudoAcceptance(state *os.Root) error {
	if err := state.Remove(sudoRulesFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func inspectAccount() (privcheck.Inspection, error) {
	if err := refuseRoot(); err != nil {
		return privcheck.Inspection{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), nodePrivilegeBudget)
	defer cancel()
	return privcheck.Process{Timeout: nodePrivilegeBudget}.Inspect(ctx), nil
}

type accountRules struct {
	inspect  func() (privcheck.Inspection, error)
	accepted func() (mark string, found bool, err error)
	stamps   func() string

	once  sync.Once
	mark  string
	found bool
	err   error

	mu   sync.Mutex
	seen string

	limited atomic.Bool
}

func productionAccountRules(statePath string) *accountRules {
	rules := &accountRules{inspect: inspectAccount, accepted: readSudoAcceptanceAt(statePath), stamps: accountStamps}
	rules.seen = rules.stamps()
	return rules
}

func (r *accountRules) load() {
	r.once.Do(func() {
		r.mark, r.found, r.err = r.accepted()
		r.limited.Store(r.found || r.err != nil)
	})
}

func (r *accountRules) check() error {
	r.load()
	seen, err := r.inspect()
	if err != nil {
		return err
	}
	return r.judge(seen)
}

func (r *accountRules) judge(seen privcheck.Inspection) error {
	if err := privilegesRefusal(seen.Problems, seen.Unfinished); err != nil {
		if seen.Wide {
			return fmt.Errorf("%w: %w", errSudoRulesWide, err)
		}
		if seen.BehindCache != nil {
			if changed := r.compare(*seen.BehindCache); changed != nil {
				return fmt.Errorf("%w: %w", changed, err)
			}
		}
		return err
	}
	return r.compare(seen.Rules)
}

func (r *accountRules) compare(rules privcheck.SudoRules) error {
	switch narrow := len(rules.Passwordless()) > 0; {
	case r.err != nil:
		return fmt.Errorf("%w: %w", errSudoRulesNew, r.err)
	case narrow && !r.found:
		return errSudoRulesNew
	case r.found && rules.Mark() != r.mark:
		return errSudoRulesChanged
	}
	return nil
}

func (r *accountRules) restricted() bool { return r.limited.Load() }

func (r *accountRules) moved() bool {
	now := r.stamps()
	r.mu.Lock()
	defer r.mu.Unlock()
	changed := now != r.seen
	r.seen = now
	return changed
}

var accountFiles = []string{"/etc/sudoers", "/etc/sudoers.d", "/etc/group", "/etc/doas.conf", "/usr/local/etc/doas.conf"}

func accountStamps() string {
	var stamps strings.Builder
	for _, name := range accountFiles {
		info, err := os.Stat(name)
		if err != nil {
			_, _ = fmt.Fprintf(&stamps, "%s -\n", name)
			continue
		}
		inode := uint64(0)
		if stat, ok := info.Sys().(*syscall.Stat_t); ok {
			inode = stat.Ino
		}
		_, _ = fmt.Fprintf(&stamps, "%s %d %d %d %o\n", name, inode, info.Size(), info.ModTime().UnixNano(), info.Mode())
	}
	return stamps.String()
}

func SudoRulesReport(state *NodeState) (nodereport.SudoRules, error) {
	return sudoRulesReport(productionAccountRules(state.Path))
}

func sudoRulesReport(r *accountRules) (nodereport.SudoRules, error) {
	r.load()
	seen, err := r.inspect()
	if err != nil {
		return nodereport.SudoRules{}, err
	}
	report := nodereport.SudoRules{Rules: []string{}, Defaults: []string{}, Reasons: []string{}}
	switch err := r.judge(seen); {
	case errors.Is(err, errPrivilegesUnfinished):
		report.State, report.Reasons = nodereport.SudoUnchecked, []string{seen.Unfinished.Error()}
		return report, nil
	case errors.Is(err, errNodeActsAsRoot):
		report.State, report.Reasons = nodereport.SudoRefused, seen.Problems
		return report, nil
	case errors.Is(err, errSudoRulesChanged):
		report.State = nodereport.SudoChanged
	case errors.Is(err, errSudoRulesNew):
		report.State = nodereport.SudoNew
	case err != nil:
		return nodereport.SudoRules{}, err
	case r.found:
		report.State = nodereport.SudoAccepted
	default:
		report.State = nodereport.SudoNone
		return report, nil
	}
	if len(seen.Rules.Passwordless()) == 0 {
		report.State = nodereport.SudoChanged
	}
	report.List, report.Docker = seen.Rules.Mark(), seen.Rules.Docker
	report.Defaults = seen.Rules.Defaults()
	for _, rule := range seen.Rules.Passwordless() {
		report.Rules = append(report.Rules, rule.String())
	}
	return report, nil
}

type sudoAcceptHost struct {
	rules   *accountRules
	byAgent func() bool
	lock    func(*NodeState) (func(), error)
	now     func() time.Time
}

func AcceptSudoRules(state *NodeState, list string) error {
	return acceptSudoRules(state, list, sudoAcceptHost{rules: productionAccountRules(state.Path), byAgent: startedWithoutPrivileges, lock: LockNodeState, now: time.Now})
}

func acceptSudoRules(state *NodeState, list string, host sudoAcceptHost) error {
	if host.byAgent() {
		return errSudoRulesByAgent
	}
	release, err := host.lock(state)
	if errors.Is(err, errServeRunning) {
		return errSudoRulesRunning
	}
	if err != nil {
		return err
	}
	defer release()
	seen, err := host.rules.inspect()
	if err != nil {
		return err
	}
	if err := privilegesRefusal(seen.Problems, seen.Unfinished); err != nil {
		return err
	}
	if seen.Rules.Mark() != list {
		return errSudoRulesMoved
	}
	if len(seen.Rules.Passwordless()) == 0 {
		host.rules.load()
		if !host.rules.found {
			return errNoSudoRules
		}
		return forgetSudoAcceptance(state.Root)
	}
	data, err := json.Marshal(sudoAcceptance{Version: sudoRulesVersion, List: list, Accepted: host.now().UTC().Format(time.RFC3339)})
	if err != nil {
		return err
	}
	return saveStateFile(state.Root, sudoRulesFile, append(data, '\n'))
}

func (h userHost) forgetSudoRules() {
	if err := forgetSudoAcceptance(h.state.Root); err != nil {
		h.report("the accepted list of sudo rules could not be removed: " + err.Error())
	}
}

func watchAccount(ctx context.Context, check *workCheck, halt func()) {
	tick := time.NewTicker(watchAccountEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-check.woken:
		}
		if listChanged(check.refusal()) {
			halt()
		}
	}
}

type workHalt struct {
	mu   sync.Mutex
	halt func()
}

func (w *workHalt) set(halt func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.halt = halt
}

func (w *workHalt) run() {
	w.mu.Lock()
	halt := w.halt
	w.mu.Unlock()
	if halt != nil {
		halt()
	}
}

func (c *workCheck) watch(moved func() bool, probe func() error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.moved, c.probe = moved, probe
}

func listChanged(err error) bool {
	return errors.Is(err, errRulesUnaccepted) || errors.Is(err, errSudoRulesWide)
}

func isTerminalPair() bool { return isTerminal(0) && isTerminal(1) }

func SudoRulesTerminal() error {
	if !isTerminalPair() {
		return errSudoRulesTerminal
	}
	return nil
}

func (o NodeOptions) workerAPI(home *homeConnection, mounts []nodeMount) http.Handler {
	return requireIdentity(o.Account, o.tellRestricted(home.wrap(nodeWorkerAPI(o.Health, mounts...))))
}

func (o NodeOptions) tellRestricted(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/health" && o.Hold.Restricted() {
			w.Header().Set(RestrictedHeader, "1")
		}
		next.ServeHTTP(w, r)
	})
}
