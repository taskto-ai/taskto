//go:build unix

package cliworker_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
)

type historyEntry struct {
	Boot string `json:"boot"`
	Seq  int64  `json:"seq"`
}

type historyFile struct {
	Boots  []historyEntry `json:"boots"`
	Count  int            `json:"count"`
	Sum    string         `json:"sum"`
	Barred []string       `json:"barred,omitempty"`
}

func historyPath(h *harness) string { return filepath.Join(h.layout.Root, ".worker", "boots.json") }

func readHistory(t *testing.T, h *harness) historyFile {
	t.Helper()
	raw, err := os.ReadFile(historyPath(h))
	if err != nil {
		t.Fatal(err)
	}
	var f historyFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func writeHistory(t *testing.T, h *harness, f historyFile, sum bool) {
	t.Helper()
	f.Count = len(f.Boots)
	if sum {
		var raw []byte
		if len(f.Barred) == 0 {
			raw, _ = json.Marshal(f.Boots)
		} else {
			raw, _ = json.Marshal(struct {
				Boots  []historyEntry `json:"boots"`
				Barred []string       `json:"barred"`
			}{f.Boots, f.Barred})
		}
		s := sha256.Sum256(raw)
		f.Sum = hex.EncodeToString(s[:])
	}
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(historyPath(h), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func failHistoryWrites(t *testing.T, h *harness) (restore func()) {
	t.Helper()
	kept := historyPath(h) + ".kept"
	if err := os.Rename(historyPath(h), kept); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(historyPath(h), 0o700); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.Remove(historyPath(h)); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(kept, historyPath(h)); err != nil {
			t.Fatal(err)
		}
	}
}

func bootNamed(c string) string { return strings.Repeat(c, 32) }

func deletionOf(boot string) cliowner.Account {
	return cliowner.Account{User: 7, Identity: cliworker.IdentityForTest(7), Boot: boot, Installation: cliworker.TestInstallation}
}

func aFailedEarlierBootThenALaterOne(t *testing.T, h *harness, earlier, later string) {
	t.Helper()
	ctx := context.Background()
	if err := h.w.Reconcile(ctx, bootCensus(cliworker.TestBoot, time.Now(), nil)); err != nil {
		t.Fatal(err)
	}
	restore := failHistoryWrites(t, h)
	if err := h.w.Reconcile(ctx, bootCensus(earlier, time.Now(), nil)); err == nil {
		t.Fatal("a census whose history couldn't be written was accepted")
	}
	restore()
	if err := h.w.Reconcile(ctx, bootCensus(later, time.Now(), nil)); err != nil {
		t.Fatalf("the later server's census: %v", err)
	}
}

func TestAFailedReservationKeepsItsOrderAcrossAWorkerRestart(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	earlier, later := bootNamed("a"), bootNamed("c")
	aFailedEarlierBootThenALaterOne(t, h, earlier, later)
	h.reopen(t)
	if err := h.w.Reconcile(ctx, bootCensus(earlier, time.Now(), nil)); !errors.Is(err, cliworker.ErrStaleBoot) {
		t.Errorf("the earlier server's retry after a restart: %v, want ErrStaleBoot", err)
	}
	if got := h.w.LatestBootForTest(); got != later {
		t.Errorf("the latest boot = %q, want the later server's", got)
	}
	ran := false
	if err := h.w.FenceDeletion(ctx, deletionOf(earlier), func() error { ran = true; return nil }); !errors.Is(err, cliworker.ErrStaleBoot) || ran {
		t.Errorf("the earlier server's deletion after a restart: %v (ran %v), want ErrStaleBoot and nothing run", err, ran)
	}
	if err := h.w.FenceDeletion(ctx, deletionOf(later), func() error { ran = true; return nil }); err != nil || !ran {
		t.Errorf("the later server's deletion after a restart: %v (ran %v)", err, ran)
	}
}

func TestAReservationStillWaitingWhenALaterBootRegistersKeepsItsOrderAcrossARestart(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	if err := h.w.Reconcile(ctx, bootCensus(cliworker.TestBoot, time.Now(), nil)); err != nil {
		t.Fatal(err)
	}
	earlier, later := bootNamed("a"), bootNamed("c")
	arrived, letGo := make(chan struct{}), make(chan struct{})
	h.w.SetArrivedHookForTest(func(boot string) {
		if boot == earlier {
			close(arrived)
			<-letGo
		}
	})
	waiting := make(chan error, 1)
	go func() { waiting <- h.w.Reconcile(ctx, bootCensus(earlier, time.Now(), nil)) }()
	<-arrived
	if err := h.w.Reconcile(ctx, bootCensus(later, time.Now(), nil)); err != nil {
		t.Fatalf("the later arrival's census: %v", err)
	}
	close(letGo)
	if err := <-waiting; !errors.Is(err, cliworker.ErrStaleBoot) {
		t.Fatalf("the earlier arrival's census, which waited: %v, want ErrStaleBoot", err)
	}
	h.reopen(t)
	if err := h.w.Reconcile(ctx, bootCensus(earlier, time.Now(), nil)); !errors.Is(err, cliworker.ErrStaleBoot) {
		t.Errorf("the earlier arrival's retry after a restart: %v, want ErrStaleBoot", err)
	}
	if got := h.w.LatestBootForTest(); got != later {
		t.Errorf("the latest boot = %q, want the later arrival's", got)
	}
}

func TestALaterArrivalWaitingWhenAnEarlierBootRegistersIsNotBarred(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	if err := h.w.Reconcile(ctx, bootCensus(cliworker.TestBoot, time.Now(), nil)); err != nil {
		t.Fatal(err)
	}
	first, second := bootNamed("a"), bootNamed("c")
	arrived := map[string]chan struct{}{first: make(chan struct{}), second: make(chan struct{})}
	letGo := map[string]chan struct{}{first: make(chan struct{}), second: make(chan struct{})}
	h.w.SetArrivedHookForTest(func(boot string) {
		close(arrived[boot])
		<-letGo[boot]
	})
	done := map[string]chan error{first: make(chan error, 1), second: make(chan error, 1)}
	for _, boot := range []string{first, second} {
		go func() { done[boot] <- h.w.Reconcile(ctx, bootCensus(boot, time.Now(), nil)) }()
		<-arrived[boot]
	}
	close(letGo[first])
	if err := <-done[first]; err != nil {
		t.Fatalf("the first arrival's census: %v", err)
	}
	if f := readHistory(t, h); len(f.Barred) != 0 {
		t.Errorf("a boot that arrived after the registered one is barred: %v", f.Barred)
	}
	close(letGo[second])
	if err := <-done[second]; err != nil {
		t.Errorf("the later arrival's census: %v", err)
	}
	if got := h.w.LatestBootForTest(); got != second {
		t.Errorf("the latest boot = %q, want the later arrival's", got)
	}
}

func TestAFailedReservationBeforeAnyLaterBootDoesNotBarIt(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	if err := h.w.Reconcile(ctx, bootCensus(cliworker.TestBoot, time.Now(), nil)); err != nil {
		t.Fatal(err)
	}
	next := bootNamed("a")
	restore := failHistoryWrites(t, h)
	if err := h.w.Reconcile(ctx, bootCensus(next, time.Now(), nil)); err == nil {
		t.Fatal("a census whose history couldn't be written was accepted")
	}
	restore()
	h.reopen(t)
	if err := h.w.Reconcile(ctx, bootCensus(next, time.Now(), nil)); err != nil {
		t.Errorf("the retry after a restart with nothing registered since: %v", err)
	}
	if got := h.w.LatestBootForTest(); got != next {
		t.Errorf("the latest boot = %q, want the retried one", got)
	}
}

func TestAHistoryWithNoBarredBootsIsWrittenAsBefore(t *testing.T) {
	h := newHarness(t, nil)
	if err := h.w.Reconcile(context.Background(), bootCensus(cliworker.TestBoot, time.Now(), nil)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(historyPath(h))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "barred") {
		t.Errorf("a history of a volume that never barred a boot names one: %s", raw)
	}
	h.reopen(t)
	if why := h.w.AuthorityLost(); why != "" {
		t.Errorf("a history in the earlier format was refused: %s", why)
	}
}

func TestAHistoryWhoseBarredBootsAreDamagedIsAuthorityLost(t *testing.T) {
	earlier, later := bootNamed("a"), bootNamed("c")
	many := make([]string, 65)
	for i := range many {
		many[i] = fmt.Sprintf("%032x", i+1)
	}
	for name, damage := range map[string]func(f *historyFile) (sum bool){
		"stripped, its sum kept":    func(f *historyFile) bool { f.Barred = nil; return false },
		"changed, its sum kept":     func(f *historyFile) bool { f.Barred = []string{bootNamed("d")}; return false },
		"not a boot":                func(f *historyFile) bool { f.Barred = []string{"nope"}; return true },
		"twice":                     func(f *historyFile) bool { f.Barred = []string{earlier, earlier}; return true },
		"also registered":           func(f *historyFile) bool { f.Barred = []string{later}; return true },
		"more than it ever keeps":   func(f *historyFile) bool { f.Barred = many; return true },
		"a registered boot's twin":  func(f *historyFile) bool { f.Barred = []string{cliworker.TestBoot}; return true },
		"an empty name in the list": func(f *historyFile) bool { f.Barred = []string{""}; return true },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, nil)
			aFailedEarlierBootThenALaterOne(t, h, earlier, later)
			h.w.Close()
			f := readHistory(t, h)
			if len(f.Barred) != 1 || f.Barred[0] != earlier {
				t.Fatalf("the later boot's history bars %v, want the earlier boot", f.Barred)
			}
			sum := damage(&f)
			writeHistory(t, h, f, sum)
			h.reopen(t)
			if h.w.AuthorityLost() == "" {
				t.Fatal("a history with a damaged list of barred boots was trusted")
			}
			if err := h.w.Reconcile(context.Background(), bootCensus(earlier, time.Now(), nil)); !errors.Is(err, cliworker.ErrAuthorityLost) {
				t.Errorf("the earlier boot's census: %v, want ErrAuthorityLost", err)
			}
		})
	}
}

func TestAHandoverToABarredBootLiftsItsBar(t *testing.T) {
	h := newHarness(t, nil)
	earlier, later := bootNamed("a"), bootNamed("c")
	aFailedEarlierBootThenALaterOne(t, h, earlier, later)
	h.w.Close()
	if err := cliworker.TrustServer(h.layout, earlier, ""); err != nil {
		t.Fatal(err)
	}
	if f := readHistory(t, h); len(f.Barred) != 0 {
		t.Errorf("the handed over boot is still barred: %v", f.Barred)
	}
	h.reopen(t)
	ctx := context.Background()
	if err := h.w.Reconcile(ctx, bootCensus(earlier, time.Now(), nil)); err != nil {
		t.Errorf("the handed over boot's census: %v", err)
	}
	if got := h.w.LatestBootForTest(); got != earlier {
		t.Errorf("the latest boot = %q, want the handed over one", got)
	}
}

func aFullListOfBarredBoots(t *testing.T, h *harness, pairs int) (failed, later []string, lastErr error) {
	t.Helper()
	ctx := context.Background()
	if err := h.w.Reconcile(ctx, bootCensus(cliworker.TestBoot, time.Now(), nil)); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= pairs; i++ {
		earlier, next := fmt.Sprintf("%032x", i), fmt.Sprintf("%032x", 1000+i)
		restore := failHistoryWrites(t, h)
		if err := h.w.Reconcile(ctx, bootCensus(earlier, time.Now(), nil)); err == nil {
			t.Fatal("a census whose history couldn't be written was accepted")
		}
		restore()
		failed = append(failed, earlier)
		lastErr = h.w.Reconcile(ctx, bootCensus(next, time.Now(), nil))
		if lastErr != nil {
			break
		}
		later = append(later, next)
	}
	return failed, later, lastErr
}

func TestAnEvictedBarredBootCannotBecomeLatestAfterRestart(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	failed, later, _ := aFullListOfBarredBoots(t, h, 65)
	h.reopen(t)
	if why := h.w.AuthorityLost(); why != "" {
		t.Fatalf("a full list of barred boots lost the authority: %s", why)
	}
	oldest := failed[0]
	if err := h.w.Reconcile(ctx, bootCensus(oldest, time.Now(), nil)); !errors.Is(err, cliworker.ErrStaleBoot) {
		t.Errorf("the oldest barred boot's retry after a restart: %v, want ErrStaleBoot", err)
	}
	if got, want := h.w.LatestBootForTest(), later[len(later)-1]; got != want {
		t.Errorf("the latest boot = %q, want %q", got, want)
	}
	ran := false
	if err := h.w.FenceDeletion(ctx, deletionOf(oldest), func() error { ran = true; return nil }); !errors.Is(err, cliworker.ErrStaleBoot) || ran {
		t.Errorf("the oldest barred boot's deletion: %v (ran %v), want ErrStaleBoot and nothing run", err, ran)
	}
}

func TestTheBarredBootsAreBoundedAndARegistrationThatWouldForgetOneIsRefused(t *testing.T) {
	h := newHarness(t, nil)
	ctx := context.Background()
	failed, later, lastErr := aFullListOfBarredBoots(t, h, 65)
	if len(later) != 64 || lastErr == nil {
		t.Fatalf("%d later boots registered, last error %v: the 65th registration that bars a boot must be refused", len(later), lastErr)
	}
	refused := fmt.Sprintf("%032x", 1065)
	if got := h.w.LatestBootForTest(); got != later[63] {
		t.Errorf("the latest boot = %q after a refused registration, want %q", got, later[63])
	}
	h.reopen(t)
	f := readHistory(t, h)
	if len(f.Barred) != 64 {
		t.Fatalf("%d barred boots kept, want 64", len(f.Barred))
	}
	if h.w.AuthorityLost() != "" {
		t.Fatalf("a full list of barred boots lost the authority: %s", h.w.AuthorityLost())
	}
	for _, b := range failed[:64] {
		if err := h.w.Reconcile(ctx, bootCensus(b, time.Now(), nil)); !errors.Is(err, cliworker.ErrStaleBoot) {
			t.Fatalf("barred boot %s: %v, want ErrStaleBoot", b, err)
		}
	}
	h.w.Close()
	if err := cliworker.TrustServer(h.layout, refused, ""); err != nil {
		t.Fatalf("an operator's handover with a full list: %v", err)
	}
	h.reopen(t)
	if err := h.w.Reconcile(ctx, bootCensus(refused, time.Now(), nil)); err != nil {
		t.Errorf("the handed over boot's census: %v", err)
	}
	if err := h.w.Reconcile(ctx, bootCensus(failed[0], time.Now(), nil)); !errors.Is(err, cliworker.ErrStaleBoot) {
		t.Errorf("the oldest barred boot after the handover: %v, want ErrStaleBoot", err)
	}
}
