package integrations

import (
	"context"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/inbound"
)

type interruptedWriter struct {
	inbound.Writer
	before func()
}

func (w *interruptedWriter) WriteMessage(ctx context.Context, write inbound.Write) (inbound.Result, error) {
	if before := w.before; before != nil {
		w.before = nil
		before()
	}
	return w.Writer.WriteMessage(ctx, write)
}

func (m *mailRig) beforeTheNextWrite(before func()) {
	m.svc.UseMessages(&interruptedWriter{Writer: m.apps, before: before}, m.apps)
}

func (m *mailRig) failedPoll() {
	m.t.Helper()
	down := errors.New("the mail server is down")
	err := m.svc.pollMailboxWith(m.t.Context(), m.ws, m.in.ID, func(context.Context, Credentials) (mailboxPoll, error) { return nil, down })
	if !errors.Is(err, down) {
		m.t.Fatal(err)
	}
}

func (m *mailRig) mailboxSince() time.Time {
	m.t.Helper()
	snapshot, err := m.store.imapSnapshot(m.t.Context(), m.ws, m.in.ID)
	if err != nil {
		m.t.Fatal(err)
	}
	return snapshot.Since
}

func TestAnAppApprovedAgainBeforeTheWriteGetsNoEarlierMessage(t *testing.T) {
	for name, later := range map[string]time.Duration{
		"a minute later":                time.Minute,
		"in the same second":            0,
		"with the clock set back since": -time.Hour,
	} {
		t.Run(name, func(t *testing.T) {
			m := newMailRig(t)
			clock := m.clock()
			app := m.live("Inbox", clock.at.Add(-time.Hour))
			m.arrive("INBOX", "before the new approval", clock.at)
			m.beforeTheNextWrite(func() {
				m.revoke(app)
				m.approve(app)
				m.approvedAt(app, clock.forward(later))
			})
			m.poll()
			m.holds(app)
			m.poll()
			m.arrive("INBOX", "after it", clock.forward(time.Minute))
			m.poll()
			m.holds(app, "after it")
		})
	}
}

func TestAMessageBetweenTwoAppsWritesReachesTheOneStillApproved(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	first := m.live("First", clock.at.Add(-time.Hour))
	second := m.live("Second", clock.at.Add(-time.Hour))
	m.arrive("INBOX", "for the second", clock.at)
	m.beforeTheNextWrite(func() {
		m.revoke(first)
		m.approve(first)
		m.approvedAt(first, clock.forward(time.Minute))
	})
	m.poll()
	m.holds(first)
	m.holds(second, "for the second")
}

func TestAPollOnAFastClockLeavesLaterApprovalsTheirStart(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	first := m.live("First", clock.at.Add(-time.Hour))
	clock.forward(time.Hour)
	m.poll()
	clock.forward(-59 * time.Minute)
	m.arrive("INBOX", "before the approval", clock.at)
	second := m.live("Second", clock.forward(time.Minute))
	m.arrive("INBOX", "after the approval", clock.forward(time.Minute))
	m.poll()
	m.arrive("INBOX", "after the poll", clock.forward(time.Minute))
	m.poll()
	m.holds(first, "before the approval", "after the approval", "after the poll")
	m.holds(second, "after the approval", "after the poll")
}

func TestAClockSetBackInTwoStepsLeavesLaterApprovalsTheirStart(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	first := m.live("First", clock.at.Add(-time.Hour))
	clock.forward(2 * time.Hour)
	m.poll()
	clock.forward(-time.Hour)
	m.poll()
	clock.forward(-59 * time.Minute)
	m.arrive("INBOX", "before the approval", clock.at)
	m.failedPoll()
	second := m.live("Second", clock.forward(time.Minute))
	m.arrive("INBOX", "after the approval", clock.forward(time.Minute))
	m.poll()
	m.holds(first, "before the approval", "after the approval")
	m.holds(second, "after the approval")
}

func TestMailQueuedOnAFastClockStaysOutOfLaterApprovals(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	first := m.live("First", clock.at.Add(-time.Hour))
	clock.forward(time.Hour)
	m.poll()
	m.arrive("INBOX", "queued", clock.forward(time.Minute))
	m.pollWithoutDelivery()
	clock.forward(-time.Hour)
	m.poll()
	second := m.live("Second", clock.forward(time.Minute))
	clock.forward(time.Hour)
	m.svc.drainMessages(t.Context())
	m.holds(first, "queued")
	m.holds(second)
}

func TestMailQueuedBeforeAnApprovalStaysOutWhileItWaits(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	first := m.live("First", clock.at.Add(-time.Hour))
	clock.forward(time.Hour)
	m.poll()
	m.arrive("INBOX", "queued", clock.forward(time.Minute))
	m.pollWithoutDelivery()
	clock.forward(-time.Hour)
	second := m.live("Second", clock.at)
	m.pollWithoutDelivery()
	clock.forward(2 * time.Hour)
	m.svc.drainMessages(t.Context())
	m.holds(first, "queued")
	m.holds(second)
}

func TestAClockSetBackWhileAPollReadsLeavesALaterApprovalItsStart(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	first := m.live("First", clock.at.Add(-time.Hour))
	clock.forward(time.Hour)
	var second *mailApp
	if err := m.pollWhile(func() {
		m.arrive("INBOX", "before the approval", clock.forward(-59*time.Minute))
		second = m.live("Second", clock.forward(time.Minute))
	}); err != nil {
		t.Fatal(err)
	}
	m.arrive("INBOX", "after the approval", clock.forward(time.Minute))
	m.poll()
	m.holds(first, "before the approval", "after the approval")
	m.holds(second, "after the approval")
}

func TestANewContractAfterAClockSetBackMissesNoMail(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	app := m.live("Inbox", clock.at.Add(55*time.Minute))
	clock.forward(time.Hour)
	m.poll()
	clock.forward(-59 * time.Minute)
	m.arrive("INBOX", "before the new contract", clock.at)
	m.change(app, bodyField, bodySet)
	m.approve(app)
	m.approvedAt(app, clock.forward(time.Minute))
	m.publish(app)
	m.poll()
	m.holds(app, "before the new contract")
}

func TestAMailboxChangedOnAFastClockLosesOnlyTheMailBeforeTheNextPoll(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	m.folder("Support")
	clock.forward(72 * time.Hour)
	m.set(map[string]any{"settings": mailSettings("Support")})
	app := m.live("Inbox", clock.forward(time.Minute))
	clock.forward(-72 * time.Hour)
	m.arrive("Support", "before the poll", clock.at)
	clock.forward(time.Minute)
	m.poll()
	m.arrive("Support", "after the poll", clock.forward(time.Minute))
	m.poll()
	m.holds(app, "after the poll")
}

func TestAMailboxChangedOnAFastClockIsCorrectedByAFailedPollToo(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	m.folder("Support")
	app := m.live("Inbox", clock.at)
	clock.forward(72 * time.Hour)
	m.set(map[string]any{"settings": mailSettings("Support")})
	corrected := clock.forward(-71 * time.Hour)
	m.arrive("Support", "of the time before the change", clock.at.Add(-time.Minute))
	m.failedPoll()
	if since := m.mailboxSince(); !since.Equal(corrected) {
		t.Fatalf("the mailbox starts at %v, want %v", since, corrected)
	}
	m.arrive("Support", "after the failed poll", clock.forward(time.Minute))
	m.poll()
	m.holds(app, "after the failed poll")
}

func TestAMailboxChangedOnAFastClockStartsAtALaterApproval(t *testing.T) {
	m := newMailRig(t)
	m.folder("Support")
	fast := time.Now().Add(72 * time.Hour)
	m.store.now = func() time.Time { return fast }
	m.set(map[string]any{"settings": mailSettings("Support")})
	m.store.now = time.Now
	m.arrive("Support", "before the approval", ago(time.Hour))
	app := m.draft("Inbox")
	m.approve(app)
	m.publish(app)
	approved := m.mailboxSince()
	if approved.After(time.Now()) {
		t.Fatalf("the mailbox still starts at %v", approved)
	}
	m.arrive("Support", "after the approval", approved.Add(time.Second))
	m.svc.now = func() time.Time { return approved.Add(time.Minute) }
	m.poll()
	m.holds(app, "after the approval")
}

func TestAMailboxChangeInThePastKeepsItsTime(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	m.folder("Support")
	changed := clock.at
	m.set(map[string]any{"settings": mailSettings("Support")})
	app := m.live("Inbox", clock.at.Add(-time.Hour))
	m.arrive("Support", "after the change", clock.forward(time.Minute))
	clock.forward(time.Minute)
	m.poll()
	if since := m.mailboxSince(); !since.Equal(changed) {
		t.Fatalf("the mailbox starts at %v, want %v", since, changed)
	}
	m.holds(app, "after the change")
}

func TestNewUIDsOnACorrectedClockBringNoMailFromBeforeAnApproval(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	first := m.live("First", clock.at.Add(-time.Hour))
	clock.forward(time.Hour)
	m.poll()
	clock.forward(-59 * time.Minute)
	m.arrive("INBOX", "before the approval", clock.at)
	second := m.live("Second", clock.forward(time.Minute))
	if _, err := m.db.Exec(`UPDATE integration_cursors SET uidvalidity = 999999, next_uid = 50 WHERE integration_id = ?`, m.in.ID); err != nil {
		t.Fatal(err)
	}
	m.arrive("INBOX", "after the approval", clock.forward(time.Minute))
	m.poll()
	m.holds(first, "before the approval", "after the approval")
	m.holds(second, "after the approval")
}

func TestACorrectionLeavesAMailboxChangedMeanwhile(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	m.folder("Support")
	m.set(map[string]any{"settings": mailSettings("Support")})
	if err := m.store.correctMailboxSince(t.Context(), m.in.ID, clock.at.Add(time.Hour), clock.at.Add(-time.Hour)); !errors.Is(err, errCursorStale) {
		t.Fatalf("a correction of another change: %v", err)
	}
	if since := m.mailboxSince(); !since.Equal(clock.at) {
		t.Fatalf("the mailbox starts at %v, want %v", since, clock.at)
	}
}

func TestAnAppBackWhileAPollReadsMissesNoOldDatedMail(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	first := m.live("First", clock.at.Add(-time.Hour))
	m.poll()
	archived := func(at any) {
		t.Helper()
		if _, err := m.db.Exec(`UPDATE apps SET archived_at = ? WHERE id = ?`, at, first.id); err != nil {
			t.Fatal(err)
		}
	}
	archived(m.store.stamp(clock.at))
	second := m.live("Second", clock.at.Add(-2*time.Hour))
	m.arrive("INBOX", "moved in", clock.at.Add(-24*time.Hour))
	if err := m.pollWhile(func() { archived(nil) }); !errors.Is(err, errMessageTargetLost) {
		t.Fatalf("poll across an app's return: %v", err)
	}
	m.poll()
	m.holds(first, "moved in")
	m.holds(second)
}

func TestAMailboxCorrectedWhileAPollStartsLosesNoMail(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	m.folder("Support")
	app := m.live("Inbox", clock.at.Add(-time.Hour))
	clock.forward(72 * time.Hour)
	m.set(map[string]any{"settings": mailSettings("Support")})
	corrected := clock.forward(-71 * time.Hour)
	m.svc.now = func() time.Time {
		m.svc.now = clock.now
		if err := m.store.correctMailboxSince(t.Context(), m.in.ID, m.mailboxSince(), corrected); err != nil {
			t.Fatal(err)
		}
		m.arrive("Support", "after the correction", clock.forward(time.Second))
		return clock.forward(time.Second)
	}
	if err := m.svc.pollMailboxWith(t.Context(), m.ws, m.in.ID, m.open); !errors.Is(err, errCursorStale) {
		t.Fatalf("poll across a correction: %v", err)
	}
	m.poll()
	m.holds(app, "after the correction")
}
