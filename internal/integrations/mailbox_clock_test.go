package integrations

import (
	"context"
	"testing"
	"time"
)

type mailClock struct{ at time.Time }

func (c *mailClock) now() time.Time { return c.at }

func (c *mailClock) forward(d time.Duration) time.Time {
	c.at = c.at.Add(d)
	return c.at
}

func (m *mailRig) clock() *mailClock {
	c := &mailClock{at: time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)}
	m.svc.now, m.store.now = c.now, c.now
	return c
}

func (m *mailRig) pollWhile(during func()) error {
	return m.svc.pollMailboxWith(m.t.Context(), m.ws, m.in.ID, func(ctx context.Context, c Credentials) (mailboxPoll, error) {
		box, err := m.open(ctx, c)
		if err == nil {
			during()
		}
		return box, err
	})
}

func (m *mailRig) pollWithoutDelivery() {
	m.t.Helper()
	if err := m.pollWhile(func() {}); err != nil {
		m.t.Fatal(err)
	}
}

func TestAClockSetBackAfterAnApprovalLosesOnlyTheMailBeforeTheFirstPoll(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	app := m.live("Inbox", clock.at.Add(time.Hour))
	m.arrive("INBOX", "first", clock.forward(time.Minute))
	clock.forward(time.Minute)
	m.poll()
	m.arrive("INBOX", "second", clock.forward(time.Minute))
	clock.forward(time.Minute)
	m.poll()
	m.arrive("INBOX", "third", clock.forward(time.Minute))
	m.poll()
	m.holds(app, "second", "third")
}

func TestAClockSetBackTwiceStartsTheAppAtTheEarlierTime(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	app := m.live("Inbox", clock.at.Add(2*time.Hour))
	clock.forward(time.Hour)
	m.poll()
	clock.forward(-30 * time.Minute)
	m.poll()
	m.arrive("INBOX", "after both", clock.forward(time.Minute))
	m.poll()
	m.holds(app, "after both")
}

func TestAClockSetBackKeepsQueuedMailFromLaterApprovals(t *testing.T) {
	for name, approve := range map[string]func(*mailRig, *mailClock) func() *mailApp{
		"an app": func(m *mailRig, c *mailClock) func() *mailApp {
			app := m.live("Second", c.at)
			return func() *mailApp { return app }
		},
		"an app approved again": func(m *mailRig, c *mailClock) func() *mailApp {
			app := m.live("Second", c.at.Add(-time.Hour))
			m.revoke(app)
			m.approve(app)
			m.approvedAt(app, c.at)
			return func() *mailApp { return app }
		},
		"a draft": func(m *mailRig, c *mailClock) func() *mailApp {
			app := m.draft("Second")
			m.approve(app)
			m.approvedAt(app, c.at)
			return func() *mailApp {
				m.publish(app)
				return app
			}
		},
		"a release rolled back to": func(m *mailRig, c *mailClock) func() *mailApp {
			app := m.live("Second", c.at)
			m.change(app, bodyField, bodySet)
			m.approve(app)
			m.publish(app)
			m.revoke(app)
			return func() *mailApp {
				m.rollback(app, 1)
				return app
			}
		},
		"a new contract": func(m *mailRig, c *mailClock) func() *mailApp {
			app := m.live("Second", c.at)
			return func() *mailApp {
				m.change(app, bodyField, bodySet)
				m.approve(app)
				m.publish(app)
				return app
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMailRig(t)
			clock := m.clock()
			first := m.live("First", clock.at.Add(-time.Hour))
			m.poll()
			m.arrive("INBOX", "before", clock.at)
			clock.forward(2 * time.Minute)
			m.pollWithoutDelivery()
			clock.forward(time.Minute)
			finish := approve(m, clock)
			clock.forward(-210 * time.Second)
			m.pollWithoutDelivery()
			second := finish()
			clock.forward(time.Second)
			m.pollWithoutDelivery()
			clock.forward(164 * time.Second)
			m.svc.drainMessages(t.Context())
			m.holds(first, "before")
			m.holds(second)
			m.poll()
			m.arrive("INBOX", "after", clock.forward(time.Minute))
			m.poll()
			m.holds(first, "before", "after")
			m.holds(second, "after")
		})
	}
}

func TestAClockSetBackTooFarKeepsUnreadMailFromALaterApproval(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	first := m.live("First", clock.at.Add(-time.Hour))
	m.poll()
	clock.forward(3 * time.Minute)
	m.arrive("INBOX", "before", clock.at.Add(-time.Minute))
	second := m.live("Second", clock.at)
	clock.forward(-150 * time.Second)
	m.poll()
	m.poll()
	m.arrive("INBOX", "after", clock.at)
	m.poll()
	m.holds(first, "before", "after")
	m.holds(second, "after")
}

func TestAnApprovalGivenWhileAPollReadsKeepsItsStart(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	first := m.live("First", clock.at.Add(-time.Hour))
	m.poll()
	opened := clock.forward(time.Minute)
	var second *mailApp
	if err := m.pollWhile(func() {
		m.arrive("INBOX", "before", clock.forward(2*time.Second))
		second = m.live("Second", clock.forward(2*time.Second))
	}); err != nil {
		t.Fatal(err)
	}
	if !clock.at.After(opened) {
		t.Fatal("the clock stood still")
	}
	clock.forward(time.Minute)
	m.poll()
	m.holds(first, "before")
	m.holds(second)
}

func TestAnAppApprovedAgainWhileAPollReadsKeepsItsNewStart(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	first := m.live("First", clock.at.Add(-time.Hour))
	second := m.live("Second", clock.at.Add(time.Hour))
	if err := m.pollWhile(func() {
		m.revoke(second)
		m.arrive("INBOX", "while revoked", clock.forward(2*time.Second))
		m.approve(second)
		m.approvedAt(second, clock.forward(2*time.Second))
	}); err != nil {
		t.Fatal(err)
	}
	clock.forward(time.Minute)
	m.poll()
	m.holds(first, "while revoked")
	m.holds(second)
}

func TestAClockSetBackKeepsMailThatComesInWhileThePollReads(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	app := m.live("Inbox", clock.at.Add(time.Hour))
	if err := m.pollWhile(func() {
		m.arrive("INBOX", "during the poll", clock.forward(2*time.Second))
		clock.forward(2 * time.Second)
	}); err != nil {
		t.Fatal(err)
	}
	clock.forward(time.Minute)
	m.poll()
	m.holds(app, "during the poll")
}

func TestAClockSetBackKeepsQueuedMailOfTheSameSecondFromALaterApproval(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	first := m.live("First", clock.at.Add(-time.Hour))
	m.poll()
	m.arrive("INBOX", "before", clock.forward(time.Minute))
	second := m.live("Second", clock.at.Add(time.Hour))
	clock.forward(200 * time.Millisecond)
	m.poll()
	m.holds(first, "before")
	m.holds(second)
}

func TestAClockSetBackKeepsUnreadMailFromALaterApproval(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	first := m.live("First", clock.at.Add(-time.Hour))
	clock.forward(time.Hour)
	m.poll()
	m.arrive("INBOX", "before", clock.at.Add(-time.Hour))
	second := m.live("Second", clock.forward(time.Minute))
	clock.forward(-59 * time.Minute)
	m.poll()
	m.poll()
	m.arrive("INBOX", "after", clock.forward(time.Minute))
	m.poll()
	m.holds(first, "before", "after")
	m.holds(second, "after")
}

func TestAClockSetBackMovesTheStartOnceABacklogIsRead(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	app := m.live("Inbox", clock.at.Add(time.Hour))
	for range imapUIDWindow + 1 {
		m.arrive("INBOX", "old", clock.at.Add(-time.Hour))
	}
	m.arrive("INBOX", "waiting, dated ahead", clock.at.Add(30*time.Minute))
	m.poll()
	clock.forward(time.Minute)
	m.poll()
	m.arrive("INBOX", "after the backlog", clock.forward(time.Minute))
	m.poll()
	m.holds(app, "after the backlog")
}

func TestAnAppApprovedAfterTheClockWasSetBackGetsNoEarlierMail(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	first := m.live("First", clock.at.Add(time.Hour))
	m.poll()
	m.arrive("INBOX", "one", clock.forward(time.Minute))
	second := m.live("Second", clock.forward(time.Minute))
	m.arrive("INBOX", "two", clock.forward(time.Minute))
	m.poll()
	m.arrive("INBOX", "three", clock.forward(time.Minute))
	clock.forward(time.Minute)
	m.pollWithoutDelivery()
	third := m.live("Third", clock.forward(time.Minute))
	clock.forward(-30 * time.Second)
	m.svc.drainMessages(t.Context())
	m.holds(first, "one", "two", "three")
	m.holds(second, "two", "three")
	m.holds(third)
}

func TestMailQueuedAfterAClockWasSetBackIsDeliveredOnceTheClockCatchesUp(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	app := m.live("Inbox", clock.at.Add(time.Hour))
	clock.forward(65 * time.Minute)
	m.poll()
	clock.forward(-64 * time.Minute)
	m.arrive("INBOX", "queued", clock.at)
	m.pollWithoutDelivery()
	clock.forward(65 * time.Minute)
	m.svc.drainMessages(t.Context())
	m.holds(app, "queued")
}

func TestAClockSetBackKeepsMailMovedInWithAnOldDate(t *testing.T) {
	m := newMailRig(t)
	clock := m.clock()
	app := m.live("Inbox", clock.at.Add(-time.Hour))
	clock.forward(time.Hour)
	m.poll()
	clock.forward(-time.Hour)
	m.arrive("INBOX", "moved in", clock.at.Add(-24*time.Hour))
	m.poll()
	m.holds(app, "moved in")
}

func TestTheFirstPollFindsNewMailBehindMoreOldMailThanOneSearchReturns(t *testing.T) {
	m := newMailRig(t)
	for range imapUIDWindow + 3 {
		m.arrive("INBOX", "old", ago(7*24*time.Hour))
	}
	app := m.live("Inbox", ago(time.Hour))
	m.arrive("INBOX", "new", ago(time.Minute))
	m.poll()
	m.holds(app, "new")
}

func TestAnAppApprovedDuringAPollGetsNoMailFromBeforeItsApproval(t *testing.T) {
	m := newMailRig(t)
	first := m.live("First", ago(time.Hour))
	clock := ago(10 * time.Minute)
	m.svc.now = func() time.Time { return clock }
	var second *mailApp
	if err := m.pollWhile(func() {
		m.arrive("INBOX", "before the approval", ago(8*time.Minute))
		second = m.live("Second", ago(7*time.Minute))
		clock = ago(6 * time.Minute)
	}); err != nil {
		t.Fatal(err)
	}
	m.arrive("INBOX", "after the approval", ago(5*time.Minute))
	m.svc.now = time.Now
	m.poll()
	m.holds(first, "before the approval", "after the approval")
	m.holds(second, "after the approval")
}

func TestMailWhileAnotherApprovedVersionIsLiveAgainArrives(t *testing.T) {
	m := newMailRig(t)
	app := m.live("Inbox", ago(6*time.Hour))
	m.poll()
	m.polledAt(ago(5 * time.Hour))
	m.change(app, `,{"name":"body","type":"string"}`, `,"body":{"from":"body"}`)
	m.approve(app)
	m.publish(app)
	m.revoke(app)
	m.arrive("INBOX", "in between", ago(time.Hour))
	m.rollback(app, 1)
	m.poll()
	m.holds(app, "in between")
}
