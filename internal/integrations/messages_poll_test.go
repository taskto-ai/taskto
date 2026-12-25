package integrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"testing"
	"time"

	"taskto.ai/taskto/internal/inbound"
)

type pollTargets struct{ allowed bool }

func (p *pollTargets) MessageTargets(context.Context, int64, int64) ([]inbound.Target, error) {
	if p.allowed {
		return []inbound.Target{{AppID: 1, Approval: 1, ApprovedSince: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}}, nil
	}
	return nil, nil
}
func (p *pollTargets) StartFutureApprovalsTx(context.Context, *sql.Tx, int64, []inbound.Target, time.Time) error {
	return nil
}

func (p *pollTargets) MessageTargetsTx(ctx context.Context, _ *sql.Tx, w, i int64) ([]inbound.Target, error) {
	return p.MessageTargets(ctx, w, i)
}

type fixtureMailbox struct {
	mailbox  imapMailbox
	uids     []uint32
	ids      map[uint32]string
	failures map[uint32]error
	since    time.Time
	onFetch  func()
}

func (f *fixtureMailbox) info() imapMailbox { return f.mailbox }
func (f *fixtureMailbox) discover(start uint32, since time.Time) (imapDiscovery, error) {
	f.since = since
	end := min(start+imapUIDWindow, f.mailbox.UIDNext)
	var uids []uint32
	for _, uid := range f.uids {
		if uid >= start && uid < end {
			uids = append(uids, uid)
		}
	}
	return imapDiscovery{UIDs: uids, Next: end}, nil
}
func (*fixtureMailbox) arrivals(uids []uint32) (map[uint32]time.Time, error) {
	return arrivedNow(uids), nil
}
func (f *fixtureMailbox) fetch(uid uint32, now time.Time) (inbound.Message, error) {
	if f.onFetch != nil {
		f.onFetch()
	}
	if err := f.failures[uid]; err != nil {
		return inbound.Message{}, err
	}
	return emailEnvelope(mail.Header{"Message-Id": {f.ids[uid]}, "From": {"a@example.test"}}, f.mailbox.UIDValidity, uid, now), nil
}
func (*fixtureMailbox) close() {}

func TestMailboxPollProgressAndGuards(t *testing.T) {
	e := newEnv(t, "")
	owner, ws := e.setup()
	in := e.create(owner, ws, map[string]any{"provider": "email_imap", "name": "mail", "settings": map[string]string{"host": "mail.example.com", "port": "993", "username": "user@example.com"}, "secrets": map[string]string{"password": "password"}})
	targets := &pollTargets{}
	e.svc.UseMessages(nil, targets)
	box := &fixtureMailbox{mailbox: imapMailbox{UIDValidity: 1, UIDNext: 10}, ids: make(map[uint32]string)}
	opens := 0
	open := func(context.Context, Credentials) (mailboxPoll, error) { opens++; return box, nil }
	poll := func() error { return e.svc.pollMailboxWith(context.Background(), ws, in.ID, open) }
	cursor := func() *imapCursor {
		t.Helper()
		s, err := e.store.imapSnapshot(context.Background(), ws, in.ID)
		if err != nil {
			t.Fatal(err)
		}
		return s.Cursor
	}
	count := func() int {
		t.Helper()
		var n int
		if err := e.db.QueryRow(`SELECT count(*) FROM integration_messages WHERE integration_id = ?`, in.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	hasEvent := func() bool {
		t.Helper()
		var seen bool
		if err := e.db.QueryRow(`SELECT last_event_at IS NOT NULL FROM integrations WHERE id = ?`, in.ID).Scan(&seen); err != nil {
			t.Fatal(err)
		}
		return seen
	}
	if err := poll(); !errors.Is(err, errMessageTargetLost) || opens != 0 {
		t.Fatalf("unapproved: %v, opens %d", err, opens)
	}
	targets.allowed = true
	if err := poll(); err != nil || cursor().NextUID != 10 || count() != 0 || hasEvent() {
		t.Fatalf("first observation: %v", err)
	}
	box.mailbox.UIDNext = 40
	for uid := uint32(10); uid < 40; uid++ {
		box.uids = append(box.uids, uid)
		if uid != 39 {
			box.ids[uid] = fmt.Sprintf("<mail-%d@example.test>", uid)
		}
	}
	if err := poll(); err != nil || cursor().NextUID != 30 || count() != 20 || !hasEvent() {
		t.Fatalf("bounded: %v, cursor %+v, count %d", err, cursor(), count())
	}
	if err := poll(); err != nil || cursor().NextUID != 40 || count() != 30 {
		t.Fatalf("progress: %v", err)
	}
	box.mailbox = imapMailbox{UIDValidity: 2, UIDNext: 40}
	for i, uid := range box.uids {
		box.uids[i] = uid - 9
		box.ids[uid-9] = box.ids[uid]
	}
	if err := poll(); err != nil || count() != 30 || box.since.IsZero() || cursor().RescanSince == "" {
		t.Fatalf("reset: %v cursor %+v count %d", err, cursor(), count())
	}
	if err := poll(); err != nil || count() != 31 || cursor().RescanSince != "" {
		t.Fatalf("duplicate retry: %v", err)
	}
	box.mailbox.UIDNext = 41
	box.uids = append(box.uids, 40)
	box.onFetch = func() { targets.allowed = false }
	if err := poll(); !errors.Is(err, errMessageTargetLost) || cursor().NextUID != 40 || count() != 31 {
		t.Fatalf("target lost: %v", err)
	}
	targets.allowed = true
	box.onFetch = func() {
		snap, err := e.store.imapSnapshot(context.Background(), ws, in.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.store.saveIMAPCursor(context.Background(), ws, in.ID, snap.Revision, snap.Cursor, *snap.Cursor); err != nil {
			t.Fatal(err)
		}
	}
	if err := poll(); !errors.Is(err, errCursorStale) || cursor().NextUID != 40 || count() != 31 {
		t.Fatalf("cursor ownership: %v", err)
	}
	box.onFetch = nil
	box.mailbox.UIDNext = 42
	box.uids = append(box.uids, 41)
	box.failures = map[uint32]error{40: errIMAPMessageRejected, 41: errIMAPFetch}
	if err := poll(); err != nil || cursor().NextUID != 41 || count() != 31 {
		t.Fatalf("transient fetch failure: %v", err)
	}
	delete(box.failures, 41)
	if err := poll(); err != nil || cursor().NextUID != 42 || count() != 32 {
		t.Fatalf("later message after permanent rejection: %v", err)
	}
	box.mailbox.UIDNext = 43
	box.uids = append(box.uids, 42)
	box.onFetch = func() {
		expect(t, owner.do(http.MethodPatch, wsPath(ws, fmt.Sprintf("integrations/%d", in.ID)), map[string]any{"disabled": true}), http.StatusOK)
	}
	if err := poll(); !errors.Is(err, errCursorStale) || count() != 32 {
		t.Fatalf("paused: %v", err)
	}
}
