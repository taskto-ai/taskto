package notifications_test

import (
	"context"
	"errors"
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
	w.svc.AfterReserve(nil)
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
	if n := len(w.box.messages()); n != 0 {
		t.Fatalf("%d mails after the mailer came back: a cancelled mail is not tried again", n)
	}
}

func TestAClearAfterTheLastEligibilityCheckCancelsAnInstantMailForGood(t *testing.T) {
	ctx := context.Background()
	w := instantWorld(t)
	w.assign("Cleared at the last moment", w.bob)
	w.svc.BeforeSend(func() { w.mailer.Replace(nil, mail.Info{}) })
	w.svc.DrainEmailOnce(ctx)
	w.svc.BeforeSend(nil)
	w.mailer.Replace(w.box, mail.Info{Host: "smtp.example.com"})
	for range 3 {
		w.later(2 * time.Hour)
		w.svc.DrainEmailOnce(ctx)
	}
	if n := len(w.box.messages()); n != 0 {
		t.Fatalf("%d mails: the mail that met a cleared mailer was tried again", n)
	}
	if n := w.count("notification_email_ledger", "state = 'cancelled'"); n != 1 {
		t.Fatalf("%d cancelled attempts", n)
	}
	if n := w.count("notification_email_ledger", "state = 'sending'"); n != 0 {
		t.Fatalf("%d attempts stuck sending", n)
	}
}

func TestASummaryWhoseMailerIsClearedWhileItRunsIsTakenAtItsNextRunWithItsCursorWhereItWas(t *testing.T) {
	ctx := context.Background()
	for name, hook := range map[string]func(*world, func()){
		"after the reservation":                 func(w *world, f func()) { w.svc.AfterReserve(f) },
		"after the last check, before the send": func(w *world, f func()) { w.svc.BeforeSend(f) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newMailWorld(t)
			hour := (time.Now().UTC().Hour() + 1) % 24
			w.choose(w.bob, map[string]any{"kinds": map[string]string{notifications.KindCardAssigned: "digest"}, "digest": map[string]any{"hour": hour, "timezone": "UTC"}})
			w.assign("Summarised", w.bob)
			job, err := w.sched.Find(ctx, w.db, w.bob.id, notifications.KindDigest, fmt.Sprintf("workspace:%d", w.ws))
			if err != nil {
				t.Fatal(err)
			}
			hook(w, func() { w.mailer.Replace(nil, mail.Info{}) })
			w.later(time.Until(job.RunAt) + time.Second)
			w.sched.RunDue(ctx)
			if n := len(w.box.messages()); n != 0 {
				t.Fatalf("%d summaries with the mailer cleared", n)
			}
			if n := w.count("notification_email_ledger", "kind = 'digest' AND state = 'cancelled'"); n != 1 {
				t.Fatalf("%d cancelled summaries", n)
			}
			var cursor int64
			if err := w.db.QueryRow(`SELECT digest_cursor FROM notification_email_settings WHERE user_id = ?`, w.bob.id).Scan(&cursor); err != nil || cursor != 0 {
				t.Fatalf("cursor %d (%v): the summary was marked as covering what was never sent", cursor, err)
			}
			hook(w, nil)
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
		})
	}
}

const (
	rejectCursorWrite = `CREATE TRIGGER reject_write BEFORE UPDATE OF digest_cursor ON notification_email_settings
		WHEN NEW.digest_cursor > OLD.digest_cursor BEGIN SELECT RAISE(ABORT, 'cursor write refused'); END`
	rejectSentRow = `CREATE TRIGGER reject_write BEFORE UPDATE OF state ON notification_email_ledger
		WHEN NEW.state = 'sent' BEGIN SELECT RAISE(ABORT, 'ledger write refused'); END`
	rejectCancelledRow = `CREATE TRIGGER reject_write BEFORE UPDATE OF state ON notification_email_ledger
		WHEN NEW.state = 'cancelled' BEGIN SELECT RAISE(ABORT, 'ledger write refused'); END`
)

func (b *mailbox) submissions() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.entered
}

func TestAnAcceptedSummaryWhoseRecordWasNotWrittenIsNeverSentAgainWhateverHappensToTheMailer(t *testing.T) {
	ctx := context.Background()
	failures := map[string]struct {
		setup func(*world)
		block string
		row   string
	}{
		"the cursor write failed after a sent row": {block: rejectCursorWrite, row: "sent"},
		"the answer was lost and the cursor write failed": {
			setup: func(w *world) {
				w.box.fail = &mail.SendError{Stage: mail.StageSend, Err: errors.New("the connection dropped"), Ambiguous: true}
			},
			block: rejectCursorWrite, row: "unknown",
		},
		"the sent row was not written": {block: rejectSentRow, row: "sending"},
	}
	changes := map[string]func(*world, *mailbox){
		"nothing changes": func(*world, *mailbox) {},
		"a swap":          func(w *world, next *mailbox) { w.mailer.Replace(next, mail.Info{Host: "other.example.com"}) },
		"a clear":         func(w *world, _ *mailbox) { w.mailer.Replace(nil, mail.Info{}) },
	}
	for failure, f := range failures {
		for change, apply := range changes {
			t.Run(failure+", then "+change, func(t *testing.T) {
				w := newMailWorld(t)
				hour := (time.Now().UTC().Hour() + 1) % 24
				w.choose(w.bob, map[string]any{"kinds": map[string]string{notifications.KindCardAssigned: "digest"}, "digest": map[string]any{"hour": hour, "timezone": "UTC"}})
				w.assign("One notification", w.bob)
				job, err := w.sched.Find(ctx, w.db, w.bob.id, notifications.KindDigest, fmt.Sprintf("workspace:%d", w.ws))
				if err != nil {
					t.Fatal(err)
				}
				if f.setup != nil {
					f.setup(w)
				}
				if _, err := w.db.Exec(f.block); err != nil {
					t.Fatal(err)
				}
				before := w.box.submissions()
				w.later(time.Until(job.RunAt) + time.Second)
				w.sched.RunDue(ctx)
				if n := w.box.submissions() - before; n != 1 {
					t.Fatalf("%d submissions the first time", n)
				}
				if n := w.count("notification_email_ledger", "key = ? AND state = ?", "digest:"+job.Occurrence(), f.row); n != 1 {
					t.Fatalf("no %s row for the occurrence", f.row)
				}
				if _, err := w.db.Exec(`DROP TRIGGER reject_write`); err != nil {
					t.Fatal(err)
				}
				next := &mailbox{}
				apply(w, next)
				w.later(time.Minute)
				w.sched.RunDue(ctx)
				w.mailer.Replace(next, mail.Info{Host: "other.example.com"})
				for range 6 {
					w.later(13 * time.Hour)
					w.sched.RunDue(ctx)
				}
				if n, m := w.box.submissions()-before, next.submissions(); n != 1 || m != 0 {
					t.Fatalf("old relay %d submissions, new relay %d: the only notification was sent again", n, m)
				}
			})
		}
	}
}

func TestASummaryWhoseCancellationWasNotRecordedIsTreatedAsPossiblySubmittedAndSkipped(t *testing.T) {
	ctx := context.Background()
	w := newMailWorld(t)
	hour := (time.Now().UTC().Hour() + 1) % 24
	w.choose(w.bob, map[string]any{"kinds": map[string]string{notifications.KindCardAssigned: "digest"}, "digest": map[string]any{"hour": hour, "timezone": "UTC"}})
	w.assign("One notification", w.bob)
	job, err := w.sched.Find(ctx, w.db, w.bob.id, notifications.KindDigest, fmt.Sprintf("workspace:%d", w.ws))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(rejectCancelledRow); err != nil {
		t.Fatal(err)
	}
	before := w.box.submissions()
	w.svc.BeforeSend(func() { w.mailer.Replace(nil, mail.Info{}) })
	w.later(time.Until(job.RunAt) + time.Second)
	w.sched.RunDue(ctx)
	w.svc.BeforeSend(nil)
	if n := w.box.submissions() - before; n != 0 {
		t.Fatalf("%d submissions with the mailer cleared", n)
	}
	if n := w.count("notification_email_ledger", "key = ? AND state = 'sending'", "digest:"+job.Occurrence()); n != 1 {
		t.Fatal("the attempt isn't left as sending")
	}
	if _, err := w.db.Exec(`DROP TRIGGER reject_write`); err != nil {
		t.Fatal(err)
	}
	w.later(time.Minute)
	w.sched.RunDue(ctx)
	if n := w.count("notification_email_ledger", "key = ? AND state = 'unknown'", "digest:"+job.Occurrence()); n != 1 {
		t.Fatal("an attempt nobody settled isn't taken as possibly submitted")
	}
	next := &mailbox{}
	w.mailer.Replace(next, mail.Info{Host: "other.example.com"})
	for range 6 {
		w.later(13 * time.Hour)
		w.sched.RunDue(ctx)
	}
	if n := next.submissions(); n != 0 {
		t.Fatalf("%d summaries after the attempt was taken as possibly submitted", n)
	}
}
