//go:build unix

package cliworker

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func openState(t *testing.T, state, work string) *nodeState {
	t.Helper()
	ns, err := openNodeState(NodeMode{StateDir: state, WorkDir: work})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ns.root.Close() })
	return ns
}

func TestNodeIdentityIsBoundOnceAcrossProcesses(t *testing.T) {
	state, work := t.TempDir(), t.TempDir()
	a, b := openState(t, state, work), openState(t, state, work)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, c := range []struct {
		ns   *nodeState
		user int64
	}{{a, 1}, {b, 2}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.ns.mu.Lock()
			defer c.ns.mu.Unlock()
			errs[i] = c.ns.bind(nodeAcct(c.user))
		}()
	}
	wg.Wait()
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatalf("both or neither bound: %v, %v", errs[0], errs[1])
	}
	winner := int64(1)
	if errs[1] == nil {
		winner = 2
	}
	again := openState(t, state, work)
	if again.access(nodeAcct(winner)) != nil || !errors.Is(again.access(nodeAcct(3-winner)), ErrUnknownAccount) {
		t.Fatalf("reopened state binds %+v", again.bound)
	}
}

func TestNodeIdentityMustBeDurableBeforeItIsUsed(t *testing.T) {
	state, work := t.TempDir(), t.TempDir()
	ns := openState(t, state, work)
	faultForTest = func(op, path string) error {
		if op == "sync" && path == state {
			return errors.New("disk")
		}
		return nil
	}
	t.Cleanup(func() { faultForTest = nil })
	if err := ns.bind(nodeAcct(1)); err == nil || ns.bound != nil {
		t.Fatalf("bind = %v, bound = %+v", err, ns.bound)
	}
	if _, err := os.Stat(ns.identityFile()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an unsynced identity file stayed: %v", err)
	}
	faultForTest = nil
	if err := ns.bind(nodeAcct(2)); err != nil || ns.access(nodeAcct(2)) != nil {
		t.Fatalf("a retry after the failure: %v", err)
	}
}

func TestNodeIdentityFileWriteFailureLeavesNothingBehind(t *testing.T) {
	state, work := t.TempDir(), t.TempDir()
	ns := openState(t, state, work)
	faultForTest = func(op, _ string) error {
		if op == "filesync" {
			return errors.New("disk")
		}
		return nil
	}
	t.Cleanup(func() { faultForTest = nil })
	if err := ns.bind(nodeAcct(1)); err == nil || ns.bound != nil {
		t.Fatalf("bind = %v", err)
	}
	if _, err := os.Stat(ns.identityFile()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a half-written identity file stayed: %v", err)
	}
}

func TestNodePairingIDMustBeDurableAndStable(t *testing.T) {
	state, work := t.TempDir(), t.TempDir()
	faultForTest = func(op, path string) error {
		if op == "sync" && path == state {
			return errors.New("disk")
		}
		return nil
	}
	t.Cleanup(func() { faultForTest = nil })
	if _, err := openNodeState(NodeMode{StateDir: state, WorkDir: work}); err == nil {
		t.Fatal("a pairing id that was not synced was used")
	}
	if _, err := os.Stat(filepath.Join(state, "pairing-id")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an unsynced pairing id stayed: %v", err)
	}
	faultForTest = nil
	first := openState(t, state, work)
	if !pairingPattern.MatchString(first.pairing) || openState(t, state, work).pairing != first.pairing {
		t.Fatalf("pairing = %q", first.pairing)
	}
}

func TestNodeDamagedStateRefusesEverything(t *testing.T) {
	state, work := t.TempDir(), t.TempDir()
	ns := openState(t, state, work)
	if err := ns.bind(nodeAcct(1)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ns.identityFile(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	damaged := openState(t, state, work)
	if err := damaged.access(nodeAcct(1)); !errors.Is(err, ErrNodeState) {
		t.Fatalf("access = %v", err)
	}
	if err := os.WriteFile(filepath.Join(state, "pairing-id"), []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openNodeState(NodeMode{StateDir: state, WorkDir: work}); !errors.Is(err, ErrNodeState) {
		t.Fatalf("a damaged pairing id: %v", err)
	}
}

func TestNodeConversationFolderIsAPlainDirectoryOfThisPairing(t *testing.T) {
	work := t.TempDir()
	one, two := openState(t, t.TempDir(), work), openState(t, t.TempDir(), work)
	f1, p1, err := one.openConversation(7)
	if err != nil {
		t.Fatal(err)
	}
	f1.Close()
	f2, p2, err := two.openConversation(7)
	if err != nil {
		t.Fatal(err)
	}
	f2.Close()
	if p1 == p2 || filepath.Dir(p1) == filepath.Dir(p2) {
		t.Fatalf("two pairings share a folder: %q and %q", p1, p2)
	}
	if err := os.Remove(p1); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", filepath.Base(filepath.Dir(p2)), "c7"), p1); err != nil {
		t.Fatal(err)
	}
	if f, _, err := one.openConversation(7); !errors.Is(err, errNodeDir) {
		f.Close()
		t.Fatalf("a link to another pairing's folder was opened: %v", err)
	}
	if err := os.Remove(p1); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), p1); err != nil {
		t.Fatal(err)
	}
	if f, _, err := one.openConversation(7); !errors.Is(err, errNodeDir) {
		f.Close()
		t.Fatalf("a link out of the work folder was opened: %v", err)
	}
	if err := os.Remove(p1); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p1, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if f, _, err := one.openConversation(7); !errors.Is(err, errNodeDir) {
		f.Close()
		t.Fatalf("a plain file in place of the folder was opened: %v", err)
	}
	if err := os.Remove(p1); err != nil {
		t.Fatal(err)
	}
	pairing := filepath.Dir(p1)
	if err := os.RemoveAll(pairing); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(p2), pairing); err != nil {
		t.Fatal(err)
	}
	if f, _, err := one.openConversation(7); !errors.Is(err, errNodeDir) {
		f.Close()
		t.Fatalf("a link in place of the pairing's folder was opened: %v", err)
	}
}

func TestNodeTombstonesExpireAndAreBounded(t *testing.T) {
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	ns, err := openNodeState(NodeMode{StateDir: t.TempDir(), WorkDir: t.TempDir(), Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ns.root.Close() })
	first := tombKey{1, "first"}
	if err := ns.tombstone(first); err != nil || !ns.stoppedBefore(first) {
		t.Fatalf("tombstone: %v", err)
	}
	for i := 1; i < maxTombstones; i++ {
		if err := ns.tombstone(tombKey{1, "t" + string(rune('a'+i%26)) + string(rune('a'+i/26%26)) + string(rune('a'+i/676))}); err != nil {
			t.Fatalf("filling the table at %d: %v", i, err)
		}
	}
	if err := ns.tombstone(tombKey{1, "one-too-many"}); !errors.Is(err, ErrBusy) {
		t.Fatalf("a full table: %v", err)
	}
	if err := ns.tombstone(first); err != nil {
		t.Fatalf("renewing a known tombstone: %v", err)
	}
	now = now.Add(tombstoneLife + time.Second)
	if ns.stoppedBefore(first) {
		t.Fatal("a tombstone outlived its time")
	}
	if err := ns.tombstone(tombKey{1, "after-expiry"}); err != nil {
		t.Fatalf("expired tombstones did not make room: %v", err)
	}
}

func TestNodeFolderSwappedWhileItIsOpenedIsRefused(t *testing.T) {
	for _, stage := range []string{"pairing", "conversation"} {
		t.Run(stage, func(t *testing.T) {
			work := t.TempDir()
			one, two := openState(t, t.TempDir(), work), openState(t, t.TempDir(), work)
			f, p2, err := two.openConversation(7)
			if err != nil {
				t.Fatal(err)
			}
			f.Close()
			f, p1, err := one.openConversation(7)
			if err != nil {
				t.Fatal(err)
			}
			f.Close()
			if f, _, err = one.openConversation(8); err != nil {
				t.Fatal(err)
			}
			f.Close()
			openRaceForTest = func(at string) {
				if at != stage {
					return
				}
				victim := p1
				target := "c8"
				if stage == "pairing" {
					victim, target = filepath.Dir(p1), filepath.Base(filepath.Dir(p2))
				}
				if err := os.Rename(victim, victim+".moved"); err != nil {
					t.Error(err)
					return
				}
				if err := os.Symlink(target, victim); err != nil {
					t.Error(err)
				}
			}
			t.Cleanup(func() { openRaceForTest = nil })
			if f, _, err := one.openConversation(7); !errors.Is(err, errNodeDir) {
				f.Close()
				t.Fatalf("a folder swapped for a link to another pairing's was opened: %v", err)
			}
		})
	}
}

func TestNodeWorkerNeverStartsATurnWithoutAHeldFolder(t *testing.T) {
	w, err := New(Config{Bins: map[CLI]string{Claude: "/bin/true"}, Node: &NodeMode{StateDir: t.TempDir(), WorkDir: t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	spec := TurnSpec{ID: "t", User: 1, Identity: IdentityForTest(1), CLI: Claude, Conversation: 7, Prompt: "x"}
	if _, _, err := w.startWith(spec, turnOpts{}); !errors.Is(err, errNodeDir) {
		t.Fatalf("a node turn with no held folder: %v", err)
	}
}

func TestNodeRefusalsHaveTheirCodesAndStatuses(t *testing.T) {
	for err, want := range map[error]struct {
		status int
		code   string
	}{
		ErrStopped:   {http.StatusConflict, "stopped"},
		ErrNodeState: {http.StatusServiceUnavailable, "node_state"},
	} {
		rec := httptest.NewRecorder()
		refuse(rec, err)
		var body NodeErrorReply
		if rec.Code != want.status || DecodeStrict(rec.Body, NodeMaxErrorReply, &body) != nil || body.Code != want.code {
			t.Errorf("%v: %d %s", err, rec.Code, rec.Body.String())
		}
		if got, ok := remoteErrors[want.code]; !ok || !errors.Is(got, err) {
			t.Errorf("the client does not know code %q", want.code)
		}
	}
}

func TestNodeLosingOneStateFileRefusesInsteadOfUnpairing(t *testing.T) {
	for _, lost := range [][]string{{"identity"}, {"pairing-id"}, {"pairing-id", "paired"}, {"pairing-id", "identity"}} {
		t.Run(strings.Join(lost, " and "), func(t *testing.T) {
			state, work := t.TempDir(), t.TempDir()
			ns := openState(t, state, work)
			if err := ns.bind(nodeAcct(1)); err != nil {
				t.Fatal(err)
			}
			for _, name := range lost {
				if err := os.Remove(filepath.Join(state, name)); err != nil {
					t.Fatal(err)
				}
			}
			again, err := openNodeState(NodeMode{StateDir: state, WorkDir: work})
			if err == nil {
				defer again.root.Close()
				err = again.access(nodeAcct(2))
			}
			if !errors.Is(err, ErrNodeState) {
				t.Fatalf("after losing %v: %v", lost, err)
			}
		})
	}
}

func TestNodeAnUnpairedStateReopensUnpaired(t *testing.T) {
	state, work := t.TempDir(), t.TempDir()
	first := openState(t, state, work)
	again := openState(t, state, work)
	if again.pairing != first.pairing || !errors.Is(again.access(nodeAcct(1)), errUnbound) {
		t.Fatalf("pairing %q then %q, access %v", first.pairing, again.pairing, again.access(nodeAcct(1)))
	}
}

func TestNodeStateFilesAppearWhole(t *testing.T) {
	state, work := t.TempDir(), t.TempDir()
	ns := openState(t, state, work)
	var seen []string
	faultForTest = func(op, path string) error {
		if op == "filesync" {
			_, err := os.Lstat(path)
			seen = append(seen, path+" "+strconv.FormatBool(err == nil))
		}
		return nil
	}
	t.Cleanup(func() { faultForTest = nil })
	if err := ns.bind(nodeAcct(1)); err != nil {
		t.Fatal(err)
	}
	if len(seen) == 0 {
		t.Fatal("no file was synced")
	}
	for _, s := range seen {
		if !strings.HasSuffix(s, " false") {
			t.Fatalf("a file was visible at its final path before it was synced: %s", s)
		}
	}
	entries, err := os.ReadDir(state)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".new-") {
			t.Fatalf("a temporary file stayed: %s", e.Name())
		}
	}
}

func TestNodeWorkerCapsTurnsAtThreeWhateverTheConfigSays(t *testing.T) {
	cfg := Config{Bins: map[CLI]string{}, MaxTurns: 10, MaxTurnsPerUser: 10}
	cfg.Node = &NodeMode{StateDir: t.TempDir(), WorkDir: t.TempDir()}
	w, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if w.cfg.MaxTurns != nodeMaxTurns || w.cfg.MaxTurnsPerUser != nodeMaxTurns {
		t.Fatalf("caps = %d and %d", w.cfg.MaxTurns, w.cfg.MaxTurnsPerUser)
	}
}

func newBoundedTurn() *Turn {
	return &Turn{work: &os.File{}, cancel: func() {}, changed: make(chan struct{}), ended: make(chan struct{})}
}

func TestNodeTurnNoticesAreCutToWhatTheServerAccepts(t *testing.T) {
	turn := newBoundedTurn()
	turn.emit(Event{Type: EventNotice, Text: strings.Repeat("r", maxEventText+22)})
	events, _, _ := turn.Events(0)
	if len(events) != 1 || len(events[0].Text) > maxEventText {
		t.Fatalf("events = %d, first %d bytes", len(events), len(events[0].Text))
	}
	guard := NewNodeEventGuard(Claude, "", "", time.Now)
	if _, err := guard.Page(0, NodeEventsPage{Events: events}); err != nil {
		t.Fatalf("the server's guard refuses the page: %v", err)
	}
}

func TestNodePermissionEventsStayWithinTheTurnsEventLimit(t *testing.T) {
	turn := newBoundedTurn()
	for range NodeMaxTurnEvents - 1 {
		turn.emit(Event{Type: EventUsage})
	}
	p := &pending{req: PermissionRequest{ID: "p1", Tool: "Bash"}, answer: make(chan bool, 1)}
	if _, ok := turn.addPending(p, time.Minute); !ok {
		t.Fatal("the question was refused")
	}
	turn.removePending(p, true, "")
	turn.finish(Event{Status: StatusOK})
	events, done, _ := turn.Events(0)
	if !done || len(events) > NodeMaxTurnEvents || events[len(events)-1].Type != EventDone {
		t.Fatalf("%d events, done %v", len(events), done)
	}
}

func TestNodeRetryNoticesFitTheWholeTurnTextLimit(t *testing.T) {
	turn := newBoundedTurn()
	for range NodeMaxTurnText/maxEventText + 10 {
		turn.emit(Event{Type: EventNotice, Text: strings.Repeat("r", maxEventText)})
	}
	turn.finish(Event{Status: StatusOK, Text: strings.Repeat("d", maxEventText)})
	events, _, _ := turn.Events(0)
	total := 0
	for _, e := range events {
		total += len(e.Text)
	}
	if total > NodeMaxTurnText {
		t.Fatalf("%d bytes of text in %d events", total, len(events))
	}
}

func TestNodeStopNeverSaysOverAfterItsDeadline(t *testing.T) {
	turn := newBoundedTurn()
	close(turn.ended)
	oldWait, oldProbe := nodeStopWait, groupLiveNow
	nodeStopWait = 20 * time.Millisecond
	groupLiveNow = func(int) bool { return false }
	reapPauseForTest = func() { time.Sleep(60 * time.Millisecond) }
	t.Cleanup(func() { nodeStopWait, groupLiveNow, reapPauseForTest = oldWait, oldProbe, nil })
	w := &Worker{}
	for i := range 30 {
		if w.reaped(turn) {
			t.Fatalf("attempt %d: a stop that was late said it was over", i)
		}
	}
}

func TestNodeDamagedStateNeverGetsAReplacementPairingID(t *testing.T) {
	state, work := t.TempDir(), t.TempDir()
	ns := openState(t, state, work)
	if err := ns.bind(nodeAcct(1)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pairing-id", "identity"} {
		if err := os.Remove(filepath.Join(state, name)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := openNodeState(NodeMode{StateDir: state, WorkDir: work}); !errors.Is(err, ErrNodeState) {
		t.Fatalf("a state with only its marker opened: %v", err)
	}
	if _, err := os.Stat(filepath.Join(state, "pairing-id")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a replacement pairing id was written: %v", err)
	}
}

func openPaired(t *testing.T, state, work string, user int64) (*nodeState, error) {
	t.Helper()
	ns, err := openNodeState(NodeMode{StateDir: state, WorkDir: work, Paired: nodeAcct(user)})
	if err == nil {
		t.Cleanup(func() { _ = ns.root.Close() })
	}
	return ns, err
}

func TestNodeStateFollowsTheAccountTheComputerIsPairedWith(t *testing.T) {
	state, work := t.TempDir(), t.TempDir()
	pairings := map[int64]string{}
	for _, user := range []int64{1, 2, 3, 2, 1, 3} {
		ns, err := openPaired(t, state, work, user)
		if err != nil {
			t.Fatal(err)
		}
		if err := ns.access(nodeAcct(user)); err != nil {
			t.Fatalf("account %d after the computer was paired with it: %v", user, err)
		}
		for other, pairing := range pairings {
			if other != user && (ns.pairing == pairing || !errors.Is(ns.access(nodeAcct(other)), ErrUnknownAccount)) {
				t.Fatalf("account %d shares the pairing of account %d", user, other)
			}
		}
		if known, ok := pairings[user]; ok && known != ns.pairing {
			t.Fatalf("account %d came back to pairing %q, not %q", user, ns.pairing, known)
		}
		pairings[user] = ns.pairing
		if again := openState(t, state, work); again.pairing != ns.pairing || again.access(nodeAcct(user)) != nil {
			t.Fatalf("account %d is not kept: pairing %q then %q", user, ns.pairing, again.pairing)
		}
	}
}

func TestNodeStateForgetsTheEndedTurnsOfAnEarlierAccount(t *testing.T) {
	state, work := t.TempDir(), t.TempDir()
	first, err := openPaired(t, state, work, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.keepEnded([]*Turn{{spec: TurnSpec{User: 1, ID: "c7-a"}}}); err != nil {
		t.Fatal(err)
	}
	key := tombKey{1, "c7-a"}
	if same, err := openPaired(t, state, work, 1); err != nil || !same.endedByPerson(key) {
		t.Fatalf("the same account forgot a turn the person ended: %v", err)
	}
	if other, err := openPaired(t, state, work, 2); err != nil || other.endedByPerson(key) {
		t.Fatalf("another account has the first one's ended turn: %v", err)
	}
	if other := openState(t, state, work); other.endedByPerson(key) {
		t.Fatal("the ended turn came back from the file")
	}
}

func TestNodeDamagedStateIsNeverTakenOverByANewPairing(t *testing.T) {
	good := `{"user":1,"identity":"` + nodeAcct(1).Identity + `"`
	for name, content := range map[string]string{
		"not a record":         "{",
		"a bad pairing":        good + `,"pairing":"../../etc"}`,
		"a bad earlier one":    good + `,"earlier":[{"user":2,"identity":"x","pairing":"0123456789abcdef"}]}`,
		"no pairing before it": good + `,"earlier":[{"user":2,"identity":"` + nodeAcct(2).Identity + `"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			state, work := t.TempDir(), t.TempDir()
			ns := openState(t, state, work)
			if err := ns.bind(nodeAcct(1)); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(ns.identityFile(), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			again, err := openPaired(t, state, work, 2)
			if err != nil || !errors.Is(again.access(nodeAcct(2)), ErrNodeState) {
				t.Fatalf("a damaged state was taken over: %v", err)
			}
			if raw, err := os.ReadFile(ns.identityFile()); err != nil || string(raw) != content {
				t.Fatalf("the damaged file was changed: %q %v", raw, err)
			}
		})
	}
}

func TestNodeStateKeepsItsAccountWhenTheNewOneCantBeWritten(t *testing.T) {
	state, work := t.TempDir(), t.TempDir()
	first, err := openPaired(t, state, work, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(state, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(state, 0o700) })
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	if _, err := openPaired(t, state, work, 2); err == nil {
		t.Fatal("the worker opened for an account it could not store")
	}
	if again := openState(t, state, work); again.pairing != first.pairing || again.access(nodeAcct(1)) != nil {
		t.Fatalf("the first account was lost: %+v", again.bound)
	}
}
