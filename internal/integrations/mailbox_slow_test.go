package integrations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/inbound"
	"taskto.ai/taskto/internal/notifications"
)

type slowMailbox struct {
	mailboxPoll
	perMessage time.Duration
	perDate    time.Duration
	stuck      uint32
	spent      time.Duration
	expire     func()
}

func (b *slowMailbox) spend(d time.Duration) {
	if b.spent += d; b.spent > imapCheckTimeout {
		b.expire()
	}
}

func (b *slowMailbox) arrivals(uids []uint32) (map[uint32]time.Time, error) {
	b.spend(time.Duration(len(uids)) * b.perDate)
	return b.mailboxPoll.arrivals(uids)
}

func (b *slowMailbox) fetch(uid uint32, now time.Time) (inbound.Message, error) {
	if uid == b.stuck {
		b.spend(2 * imapCheckTimeout)
	}
	b.spend(b.perMessage)
	return b.mailboxPoll.fetch(uid, now)
}

func (m *mailRig) slowPoll(slow slowMailbox) error {
	m.t.Helper()
	err := m.svc.pollMailboxWith(m.t.Context(), m.ws, m.in.ID, func(ctx context.Context, c Credentials) (mailboxPoll, error) {
		box, err := m.client.openPoll(ctx, m.host, m.port, c.Settings["username"], c.Extra["password"].Reveal(), c.Settings["folder"])
		if err != nil {
			return nil, err
		}
		slow.mailboxPoll, slow.expire = box, box.cleanup
		return &slow, nil
	})
	m.svc.drainMessages(m.t.Context())
	return err
}

func (m *mailRig) stallNotices() int {
	m.t.Helper()
	var n int
	if err := m.db.QueryRow(`SELECT count(*) FROM notifications WHERE kind = 'mailbox_stalled'`).Scan(&n); err != nil {
		m.t.Fatal(err)
	}
	return n
}

func TestABacklogOnASlowMailServerIsReadOverAFewPolls(t *testing.T) {
	const perMessage = 1100 * time.Millisecond
	for name, perDate := range map[string]time.Duration{"slow messages": 0, "slow dates too": perMessage} {
		t.Run(name, func(t *testing.T) {
			m := newMailRig(t)
			app := m.live("Inbox", ago(time.Hour))
			var want []string
			for i := range 25 {
				want = append(want, fmt.Sprintf("waiting %02d", i))
				m.arrive("INBOX", want[i], ago(time.Minute))
			}
			for poll := 1; poll <= 4; poll++ {
				before := len(m.subjects(app))
				if err := m.slowPoll(slowMailbox{perMessage: perMessage, perDate: perDate}); err != nil {
					t.Fatalf("poll %d: %v", poll, err)
				}
				after := len(m.subjects(app))
				if poll == 1 && (after == 0 || after >= maxIMAPPollMessages) {
					t.Fatalf("the first poll read %d messages, want a part", after)
				}
				if after < len(want) && after <= before {
					t.Fatalf("poll %d read nothing", poll)
				}
			}
			m.holds(app, want...)
			m.poll()
			m.holds(app, want...)
		})
	}
}

type waitingMailbox struct {
	mailboxPoll
	stuck uint32
	ended <-chan struct{}
}

func (b waitingMailbox) fetch(uid uint32, now time.Time) (inbound.Message, error) {
	if uid == b.stuck {
		<-b.ended
	}
	return b.mailboxPoll.fetch(uid, now)
}

func TestTheTimeLimitOfAPollLeavesTimeToSaveWhatWasRead(t *testing.T) {
	m := newMailRig(t)
	app := m.live("Inbox", ago(time.Hour))
	m.arrive("INBOX", "in time", ago(time.Minute))
	m.arrive("INBOX", "too late", ago(time.Minute))
	m.client.timeout = 3 * time.Second
	err := m.svc.pollMailboxWith(t.Context(), m.ws, m.in.ID, func(ctx context.Context, c Credentials) (mailboxPoll, error) {
		box, err := m.client.openPoll(ctx, m.host, m.port, c.Settings["username"], c.Extra["password"].Reveal(), c.Settings["folder"])
		if err != nil {
			return nil, err
		}
		return waitingMailbox{mailboxPoll: box, stuck: 2, ended: box.client.Closed()}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	m.svc.drainMessages(t.Context())
	m.holds(app, "in time")
	m.client.timeout = 0
	m.poll()
	m.holds(app, "in time", "too late")
}

func TestAMessageThatIsNeverReadInTimeIsToldToTheAdmins(t *testing.T) {
	m := newMailRig(t)
	app := m.live("Inbox", ago(time.Hour))
	for _, subject := range []string{"first", "stuck", "third"} {
		m.arrive("INBOX", subject, ago(time.Minute))
	}
	if err := m.slowPoll(slowMailbox{stuck: 2}); err != nil {
		t.Fatalf("a poll that read one message: %v", err)
	}
	m.holds(app, "first")
	for poll := 1; poll <= mailboxStallPolls+2; poll++ {
		if err := m.slowPoll(slowMailbox{stuck: 2}); !errors.Is(err, errIMAPFetch) {
			t.Fatalf("poll %d: %v", poll, err)
		}
		want := 0
		if poll >= mailboxStallPolls {
			want = 1
		}
		if got := m.stallNotices(); got != want {
			t.Fatalf("%d notices after %d polls", got, poll)
		}
	}
	if !strings.Contains(m.logs.String(), "uid=2") {
		t.Fatalf("the log doesn't name the message: %s", m.logs.String())
	}
	m.holds(app, "first")
	accounts := auth.New(m.db, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, SetupToken: setupToken})
	inbox, err := notifications.New(t.Context(), m.db, access.New(m.db, accounts), notifications.Options{Key: m.key})
	if err != nil {
		t.Fatal(err)
	}
	served := m.h
	mux := http.NewServeMux()
	inbox.Routes(mux, accounts)
	m.h = accounts.ClientAddr(auth.CSRF(mux))
	rec := m.owner.do(http.MethodGet, wsPath(m.ws, "notifications"), nil)
	m.h = served
	expect(t, rec, http.StatusOK)
	if body := rec.Body.String(); !strings.Contains(body, `"kind":"mailbox_stalled"`) || !strings.Contains(body, `"item":"integrations"`) || strings.Contains(body, "stuck") {
		t.Fatalf("the admin's inbox: %s", body)
	}
	m.poll()
	m.holds(app, "first", "stuck", "third")
	var stalls int
	if err := m.db.QueryRow(`SELECT count(*) FROM integration_mailbox_stalls`).Scan(&stalls); err != nil || stalls != 0 {
		t.Fatalf("%d stops on record after a poll that read on: %v", stalls, err)
	}
	m.arrive("INBOX", "stuck later", ago(time.Second))
	for range mailboxStallPolls {
		_ = m.slowPoll(slowMailbox{stuck: 4})
	}
	if got := m.stallNotices(); got != 2 {
		t.Fatalf("%d notices after a second stop", got)
	}
}
