//go:build unix

package cliworker_test

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func unattended(id string, prompt string) cliworker.TurnSpec {
	s := spec(id, 1, cliworker.Claude, prompt)
	s.Unattended = true
	return s
}

func asking(t *testing.T, tune func(*cliworker.Config)) (*harness, *cliworker.Turn) {
	t.Helper()
	h := newHarness(t, tune)
	h.user(t, 1, cliworker.Claude, clitest.Scenario{Tool: touch}, true)
	turn, _, err := h.w.Start(unattended("asks", "go"))
	if err != nil {
		t.Fatal(err)
	}
	return h, turn
}

func askWait(t *testing.T, turn *cliworker.Turn) cliworker.AskWait {
	t.Helper()
	w, err := turn.AskWait(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func freed(t *testing.T, h *harness) {
	t.Helper()
	for range 200 {
		if h.w.Occupancy().Running == 0 && h.w.UnattendedForTest() == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the worker's slot was not freed: %+v", h.w.Occupancy())
}

func TestAnUnattendedTurnGoesOnWithAnAnswerInTime(t *testing.T) {
	h, turn := asking(t, nil)
	q := question(t, h.w, 1)
	w := askWait(t, turn)
	if w.Since == nil || w.Until == nil || q.ExpiresAt == nil || !w.Until.Equal(*q.ExpiresAt) {
		t.Fatalf("wait = %+v, question = %+v", w, q)
	}
	if len(w.Asked) != 1 || w.Asked[0].Tool != q.Tool || w.Asked[0].Input != q.Input || q.Input == "" {
		t.Fatalf("asked = %+v, question = %+v", w.Asked, q)
	}
	if left := time.Until(*q.ExpiresAt); left < 39*time.Minute || left > 40*time.Minute {
		t.Fatalf("the question waits %s", left)
	}
	time.Sleep(60 * time.Millisecond)
	if err := h.w.Answer(acct(1), 7, q.ID, true); err != nil {
		t.Fatal(err)
	}
	done := last(waitDone(t, turn, 20*time.Second))
	if done.Status != cliworker.StatusOK || done.ApprovalExpired || toolOutcome(done.Text) != "ran" {
		t.Fatalf("done = %+v", done)
	}
	if w := askWait(t, turn); w.Since != nil || w.Until != nil || w.WaitedMS < 50 || len(w.Asked) != 0 {
		t.Fatalf("after the answer = %+v", w)
	}
}

func TestAnUnattendedTurnEndsAtTheDeadlineAndRefusesALateAnswer(t *testing.T) {
	h, turn := asking(t, func(c *cliworker.Config) { c.AskTimeout = 500 * time.Millisecond })
	q := question(t, h.w, 1)
	done := last(waitDone(t, turn, 20*time.Second))
	if done.Status != cliworker.StatusFailed || !done.ApprovalExpired || strings.Contains(done.Text, "ran") {
		t.Fatalf("done = %+v", done)
	}
	if err := h.w.Answer(acct(1), 7, q.ID, true); !errors.Is(err, cliworker.ErrNoPermission) {
		t.Fatalf("a late answer = %v", err)
	}
	if w := askWait(t, turn); !w.Expired || len(w.Asked) != 1 || w.Asked[0].Tool != q.Tool || w.Asked[0].Input != q.Input {
		t.Fatalf("what nobody answered = %+v, question = %+v", w, q)
	}
	freed(t, h)
}

func TestAnAnswerAndTheDeadlineAgreeOnWhoWon(t *testing.T) {
	for range 8 {
		h, turn := asking(t, func(c *cliworker.Config) { c.AskTimeout = 250 * time.Millisecond })
		q := question(t, h.w, 1)
		time.Sleep(time.Until(*q.ExpiresAt) - 200*time.Microsecond)
		taken := h.w.Answer(acct(1), 7, q.ID, true) == nil
		done := last(waitDone(t, turn, 20*time.Second))
		if ran := toolOutcome(done.Text) == "ran"; ran != taken || done.ApprovalExpired == taken {
			t.Fatalf("answer taken %v, done = %+v", taken, done)
		}
	}
}

func TestTwoQuestionsAtOnceAreAnsweredEachForItself(t *testing.T) {
	h := newHarness(t, nil)
	h.user(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000}, true)
	turn, _, err := h.w.Start(unattended("two", "go"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := turn.Wait(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	got := map[string]bool{}
	var mu sync.Mutex
	for _, tool := range []string{"first", "second"} {
		wg.Go(func() {
			ok, _ := h.w.AskForTest(turn, tool, "{}")
			mu.Lock()
			got[tool] = ok
			mu.Unlock()
		})
	}
	ids := map[string]string{}
	for range 200 {
		for _, q := range h.w.Permissions(acct(1), 7) {
			ids[q.Tool] = q.ID
		}
		if len(ids) == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	since := askWait(t, turn).Since
	if err := h.w.Answer(acct(1), 7, ids["second"], true); err != nil {
		t.Fatal(err)
	}
	for range 200 {
		if len(h.w.Permissions(acct(1), 7)) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if w := askWait(t, turn); since == nil || w.Since == nil || !w.Since.Equal(*since) || w.Until == nil {
		t.Fatalf("with one question left = %+v", w)
	}
	if err := h.w.Answer(acct(1), 7, ids["first"], false); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if got["first"] || !got["second"] {
		t.Fatalf("answers = %v", got)
	}
	if w := askWait(t, turn); w.Since != nil {
		t.Fatalf("with no question left = %+v", w)
	}
	h.w.Stop("two")
	waitDone(t, turn, 20*time.Second)
}

func TestStoppingAWaitingUnattendedTurnFreesItsSlot(t *testing.T) {
	h, turn := asking(t, nil)
	q := question(t, h.w, 1)
	h.w.Stop("asks")
	if err := h.w.Answer(acct(1), 7, q.ID, true); !errors.Is(err, cliworker.ErrNoPermission) {
		t.Fatalf("an answer after the stop = %v", err)
	}
	if done := last(waitDone(t, turn, 20*time.Second)); done.ApprovalExpired || toolOutcome(done.Text) == "ran" {
		t.Fatalf("done = %+v", done)
	}
	freed(t, h)
}

func TestWaitingUsesNoneOfAnUnattendedTurnsTime(t *testing.T) {
	t.Parallel()
	const limit = 10 * time.Second
	h, turn := asking(t, func(c *cliworker.Config) { c.TurnTimeout = limit })
	q := question(t, h.w, 1)
	time.Sleep(time.Until(q.AskedAt.Add(limit + 200*time.Millisecond)))
	if err := h.w.Answer(acct(1), 7, q.ID, true); err != nil {
		t.Fatal(err)
	}
	if done := last(waitDone(t, turn, 20*time.Second)); done.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", done)
	}
}

func TestUnattendedTurnsLeaveASlotForTheirOwnersChats(t *testing.T) {
	h := newHarness(t, func(c *cliworker.Config) { c.MaxTurnsPerUser, c.MaxTurns = 2, 8 })
	h.user(t, 1, cliworker.Claude, clitest.Scenario{Tool: touch}, true)
	first, _, err := h.w.Start(unattended("one", "go"))
	if err != nil {
		t.Fatal(err)
	}
	q := question(t, h.w, 1)
	second := unattended("two", "go")
	second.Conversation, second.Session = 8, "00000000-0000-4000-8000-00000000abcd"
	waiting, _, err := h.w.Start(second)
	if err != nil {
		t.Fatal(err)
	}
	h.user(t, 1, cliworker.Claude, clitest.Scenario{}, true)
	chat := spec("chat", 1, cliworker.Claude, "hi")
	chat.Conversation, chat.Session = 9, "00000000-0000-4000-8000-00000000abce"
	if done := last(run(t, h.w, chat)); done.Status != cliworker.StatusOK {
		t.Fatalf("the owner's chat = %+v", done)
	}
	if n := h.w.UnattendedForTest(); n != 1 || waiting.Over() {
		t.Fatalf("%d unattended turns hold a slot, the second is over: %v", n, waiting.Over())
	}
	if err := h.w.Answer(acct(1), 7, q.ID, true); err != nil {
		t.Fatal(err)
	}
	for _, turn := range []*cliworker.Turn{first, waiting} {
		if done := last(waitDone(t, turn, 20*time.Second)); done.Status != cliworker.StatusOK {
			t.Fatalf("done = %+v", done)
		}
	}
	freed(t, h)
}

func TestOneSlotKeepsTheOrdinaryWait(t *testing.T) {
	h, _ := asking(t, func(c *cliworker.Config) { c.MaxTurnsPerUser = 1 })
	if left := time.Until(*question(t, h.w, 1).ExpiresAt); left > 20*time.Minute {
		t.Fatalf("the only slot is held for %s", left)
	}
}

func TestAllQuestionsOfAnUnattendedTurnShareOneHour(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(c *cliworker.Config) { c.AskTimeout = 1500 * time.Millisecond })
	h.user(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000}, true)
	turn, _, err := h.w.Start(unattended("many", "go"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := turn.Wait(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for n := range 3 {
		asked := make(chan bool, 1)
		go func() { ok, _ := h.w.AskForTest(turn, "Bash", "{}"); asked <- ok }()
		q := question(t, h.w, 1)
		time.Sleep(1700 * time.Millisecond)
		if err := h.w.Answer(acct(1), 7, q.ID, true); n < 2 && err != nil {
			t.Fatal(err)
		}
		if ok := <-asked; ok != (n < 2) {
			t.Fatalf("question %d allowed: %v after %s", n, ok, time.Since(start))
		}
	}
	if done := last(waitDone(t, turn, 20*time.Second)); !done.ApprovalExpired {
		t.Fatalf("done = %+v", done)
	}
}
