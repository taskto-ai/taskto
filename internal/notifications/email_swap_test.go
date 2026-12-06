package notifications_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"taskto.ai/taskto/internal/mail"
	"taskto.ai/taskto/internal/notifications"
)

func instantWorld(t *testing.T) *world {
	t.Helper()
	w := newMailWorld(t)
	w.choose(w.bob, map[string]any{"kinds": map[string]string{notifications.KindCardAssigned: "instant"}})
	return w
}

func TestASendInFlightWhenTheMailerIsSwappedFinishesOnceOnTheOldSender(t *testing.T) {
	ctx := context.Background()
	w := instantWorld(t)
	next := &mailbox{}
	hold := make(chan struct{})
	w.box.mu.Lock()
	before := w.box.entered
	w.box.hold = hold
	w.box.mu.Unlock()
	w.assign("Swapped while sending", w.bob)
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.svc.DrainEmailOnce(ctx)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		w.box.mu.Lock()
		entered := w.box.entered
		w.box.mu.Unlock()
		if entered > before {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the send never started")
		}
		time.Sleep(time.Millisecond)
	}
	w.mailer.Replace(next, mail.Info{Host: "other.example.com"})
	close(hold)
	<-done

	for range 3 {
		w.later(2 * time.Hour)
		w.svc.DrainEmailOnce(ctx)
	}
	if n, m := len(w.box.messages()), len(next.messages()); n != 1 || m != 0 {
		t.Fatalf("old sender %d mails, new sender %d", n, m)
	}
	if n := w.count("notification_email_ledger", "kind = 'instant' AND state = 'sent'"); n != 1 {
		t.Fatalf("%d sent rows", n)
	}
}

func TestASwapBetweenTheReservationAndTheSendSendsOnTheNewSenderOnce(t *testing.T) {
	ctx := context.Background()
	w := instantWorld(t)
	next := &mailbox{}
	w.assign("Swapped before sending", w.bob)
	w.svc.AfterReserve(func() { w.mailer.Replace(next, mail.Info{Host: "other.example.com"}) })
	w.svc.DrainEmailOnce(ctx)
	for range 3 {
		w.later(2 * time.Hour)
		w.svc.DrainEmailOnce(ctx)
	}
	if n, m := len(w.box.messages()), len(next.messages()); n != 0 || m != 1 {
		t.Fatalf("old sender %d mails, new sender %d", n, m)
	}
}

func TestAnAnswerNobodyKnowsOrASentRowIsNeverSubmittedAgainAcrossASwap(t *testing.T) {
	ctx := context.Background()
	for _, state := range []string{"sent", "unknown"} {
		t.Run(state, func(t *testing.T) {
			w := instantWorld(t)
			next := &mailbox{}
			w.assign("Settled", w.bob)
			w.ledger(w.bob.id, fmt.Sprintf("instant:%d", w.maxNotification()), "instant", state, 0)
			w.mailer.Replace(next, mail.Info{Host: "other.example.com"})
			for range 3 {
				w.later(2 * time.Hour)
				w.svc.DrainEmailOnce(ctx)
			}
			if n, m := len(w.box.messages()), len(next.messages()); n != 0 || m != 0 {
				t.Fatalf("a %s row was submitted again: old %d, new %d", state, n, m)
			}
		})
	}
}

func TestAClearBetweenTheReservationAndTheSendMakesNoMailAndLeavesNothingSending(t *testing.T) {
	ctx := context.Background()
	w := instantWorld(t)
	w.assign("Cleared before sending", w.bob)
	w.svc.AfterReserve(func() { w.mailer.Replace(nil, mail.Info{}) })
	w.svc.DrainEmailOnce(ctx)
	if n := len(w.box.messages()); n != 0 {
		t.Fatalf("%d mails with the mailer cleared", n)
	}
	if n := w.count("notification_email_ledger", "state = 'sending'"); n != 0 {
		t.Fatalf("%d attempts stuck sending", n)
	}
	if n := w.count("notification_email_ledger", "state = 'cancelled'"); n != 1 {
		t.Fatalf("%d cancelled attempts", n)
	}
	w.mailer.Replace(w.box, mail.Info{Host: "smtp.example.com"})
	for range 3 {
		w.later(2 * time.Hour)
		w.svc.DrainEmailOnce(ctx)
	}
	if n := len(w.box.messages()); n > 1 {
		t.Fatalf("%d mails after the mailer came back", n)
	}
}

func TestASummaryWhoseMailerIsClearedWhileItRunsIsTakenAtItsNextRunWithItsCursorWhereItWas(t *testing.T) {
	ctx := context.Background()
	w := newMailWorld(t)
	w.choose(w.bob, map[string]any{"kinds": map[string]string{notifications.KindCardAssigned: "digest"}})
	w.assign("Summarised", w.bob)
	w.svc.AfterReserve(func() { w.mailer.Replace(nil, mail.Info{}) })
	w.later(26 * time.Hour)
	w.sched.RunDue(ctx)
	if n := len(w.box.messages()); n != 0 {
		t.Fatalf("%d summaries with the mailer cleared", n)
	}
	var cursor int64
	if err := w.db.QueryRow(`SELECT digest_cursor FROM notification_email_settings WHERE user_id = ?`, w.bob.id).Scan(&cursor); err != nil || cursor != 0 {
		t.Fatalf("cursor %d (%v): the summary was marked as covering what was never sent", cursor, err)
	}
	w.svc.AfterReserve(nil)
	w.mailer.Replace(w.box, mail.Info{Host: "smtp.example.com"})
	for range 40 {
		if len(w.box.messages()) > 0 {
			break
		}
		w.later(time.Hour)
		w.sched.RunDue(ctx)
	}
	if n := len(w.box.messages()); n != 1 {
		t.Fatalf("%d summaries at the next run", n)
	}
	w.later(50 * time.Hour)
	w.sched.RunDue(ctx)
	if n := len(w.box.messages()); n != 1 {
		t.Fatalf("%d summaries after another day: it was sent again", n)
	}
}
