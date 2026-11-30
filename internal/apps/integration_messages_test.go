package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/inbound"
)

const inboxJSON = `{
  "components": [{"id":"root","component":"Text","text":"Inbox"}],
  "collection": {"fields": [
    {"name": "channel", "type": "choice", "options": ["email", "whatsapp"], "required": true},
    {"name": "sender", "type": "string", "max_length": 320, "required": true},
    {"name": "name", "type": "string", "max_length": 200},
    {"name": "subject", "type": "string", "max_length": 998},
    {"name": "body", "type": "string", "max_length": 20, "required": true},
    {"name": "thread", "type": "string", "max_length": 255, "required": true},
    {"name": "received", "type": "date", "required": true},
    {"name": "sent", "type": "string", "max_length": 40},
    {"name": "files", "type": "number"},
    {"name": "status", "type": "choice", "options": ["new", "read"], "required": true}
  ]},
  "actions": {"add": {"kind": "insert"}},
  "integrations": {"inbox": {"kind": "messages", "on": {"message.received": {"set": {
    "channel": {"from": "channel"},
    "sender": {"from": "from_address"},
    "name": {"from": "from_name"},
    "subject": {"from": "subject"},
    "body": {"from": "body"},
    "thread": {"from": "thread_key"},
    "received": {"from": "received_at"},
    "sent": {"from": "occurred_at"},
    "files": {"from": "attachment_count"},
    "status": {"value": "new"}
  }}}}}
}`

func inboxDef(t *testing.T) Definition {
	t.Helper()
	var d Definition
	if err := json.Unmarshal([]byte(inboxJSON), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

type box struct{ *inv }

func newBox(t *testing.T, space func(*inv) access.Space) *box {
	t.Helper()
	w := newWorld(t)
	p := w.e.s.platform
	p.ProviderKinds = func(provider string) []string {
		if provider == "mailbox" {
			return []string{KindMessages}
		}
		return nil
	}
	w.e.s.WithPlatform(p)
	b := &box{inv: &inv{world: w}}
	b.stripe = b.integration(w.ws, "mailbox", "inbox")
	s := space(b.inv)
	b.allow(b.stripe, s)
	rec := w.alice.do(http.MethodPost, appsPath(s, ""), map[string]any{"name": "Inbox", "definition": inboxDef(t)})
	expect(t, rec, http.StatusCreated)
	b.app = decode[App](t, rec)
	st := b.status(w.alice, s, b.app)
	if len(st.Slots) != 1 {
		t.Fatalf("slots = %+v", st.Slots)
	}
	reqRec := b.request(w.alice, s, b.app, "inbox", st.Slots[0].ContractHash)
	expect(t, reqRec, http.StatusOK)
	req := decode[IntegrationApproval](t, reqRec)
	expect(t, b.approve(w.owner, req.ID, b.stripe), http.StatusOK)
	expect(t, b.tryPublish(w.alice, s, b.app), http.StatusOK)
	b.app = b.fresh(w.alice, s, b.app)
	return b
}

func (b *box) message(id, body string) inbound.Message {
	return inbound.Message{
		ProviderID: id, Channel: inbound.ChannelEmail, ThreadKey: "thread-1",
		FromAddress: "ada@example.test", FromName: "Ada", Subject: "Hello",
		Body: body, Attachments: 2,
		OccurredAt: time.Date(2030, 3, 1, 12, 0, 0, 0, time.UTC),
	}
}

func (b *box) write(id, body string) (inbound.Result, error) {
	return b.e.s.WriteMessage(context.Background(), inbound.Write{
		WorkspaceID: b.ws, IntegrationID: b.stripe, AppID: b.app.ID, Slot: "inbox",
		MessageID: 9, Message: b.message(id, body),
		ReceivedAt: time.Date(2030, 3, 1, 12, 5, 0, 0, time.UTC),
	})
}

func (b *box) rows() int {
	return b.count(`SELECT count(*) FROM app_rows WHERE app_id = ? AND deleted_at IS NULL`, b.app.ID)
}

func TestAMessageBecomesOneRecordAndAReplayDoesNot(t *testing.T) {
	b := newBox(t, func(i *inv) access.Space { return i.shared })
	body := strings.Repeat("á", 30)
	res, err := b.write("m-1", body)
	if err != nil || !res.Written || res.RecordID == 0 {
		t.Fatalf("write = %+v, %v", res, err)
	}
	again, err := b.write("m-1", "other")
	if err != nil || again.Written || again.RecordID != res.RecordID || b.rows() != 1 {
		t.Fatalf("replay = %+v, %v, rows %d", again, err, b.rows())
	}
	var data, createdSystem, channel, reply string
	var createdBy sql.NullInt64
	if err := b.e.db.QueryRow(`SELECT r.data, r.created_by, r.created_system, c.channel, c.reply_to
		FROM app_rows r JOIN app_message_receipts c ON c.row_id = r.id WHERE r.id = ?`, res.RecordID).
		Scan(&data, &createdBy, &createdSystem, &channel, &reply); err != nil {
		t.Fatal(err)
	}
	if createdBy.Valid || createdSystem != "integration:"+strconv.FormatInt(b.stripe, 10) || channel != inbound.ChannelEmail || reply != "ada@example.test" {
		t.Fatalf("author %v %q, receipt %s %s", createdBy, createdSystem, channel, reply)
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(data), &fields); err != nil {
		t.Fatal(err)
	}
	got := fields["body"].(string)
	if utf8.RuneCountInString(got) != 20 || strings.ContainsRune(got, utf8.RuneError) || !strings.HasSuffix(got, "á") {
		t.Fatalf("body = %q (%d runes)", got, utf8.RuneCountInString(got))
	}
	if fields["sender"] != "ada@example.test" || fields["name"] != "Ada" || fields["subject"] != "Hello" ||
		fields["channel"] != "email" || fields["thread"] != "thread-1" || fields["status"] != "new" ||
		fields["files"] != 2.0 || fields["received"] != "2030-03-01" || fields["sent"] != "2030-03-01T12:00:00Z" {
		t.Fatalf("fields = %v", fields)
	}
	if _, ok := fields["extra"]; ok || len(fields) != 10 {
		t.Fatalf("fields = %v", fields)
	}
	if _, err := b.e.db.Exec(`UPDATE app_rows SET data = ? WHERE id = ?`, `{"sender":"other@example.test"}`, res.RecordID); err != nil {
		t.Fatal(err)
	}
	if b.count(`SELECT count(*) FROM app_message_receipts WHERE row_id = ? AND reply_to = 'ada@example.test'`, res.RecordID) != 1 {
		t.Fatal("editing the record changed the address a reply is checked against")
	}
	h := decode[History](t, b.history(b.alice, b.shared, b.app, res.RecordID))
	if len(h.History) != 1 || h.History[0].Operation != "insert" || h.History[0].By == nil || h.History[0].By.System == nil ||
		h.History[0].By.System.ID != b.stripe || h.Record.CreatedBy == nil || h.Record.CreatedBy.System == nil {
		t.Fatalf("history = %+v, created %+v", h.History, h.Record.CreatedBy)
	}
}

func TestAnUnusableBindingReceivesNothing(t *testing.T) {
	b := newBox(t, func(i *inv) access.Space { return i.shared })
	if targets, err := b.e.s.MessageTargets(context.Background(), b.ws, b.stripe); err != nil || len(targets) != 1 || targets[0].Slot != "inbox" {
		t.Fatalf("targets = %+v, %v", targets, err)
	}
	if _, err := b.e.db.Exec(`UPDATE app_integration_approvals SET status = 'revoked', integration_id = NULL WHERE app_id = ?`, b.app.ID); err != nil {
		t.Fatal(err)
	}
	if targets, err := b.e.s.MessageTargets(context.Background(), b.ws, b.stripe); err != nil || len(targets) != 0 {
		t.Fatalf("after revoke = %+v, %v", targets, err)
	}
	if _, err := b.write("m-2", "nope"); !errors.Is(err, inbound.ErrRefused) || b.rows() != 0 {
		t.Fatalf("revoked write = %v, rows %d", err, b.rows())
	}
	if _, err := b.e.db.Exec(`UPDATE app_integration_approvals SET status = 'approved', integration_id = ? WHERE app_id = ?`, b.stripe, b.app.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := b.e.db.Exec(`UPDATE integrations SET disabled_at = '2030-01-01T00:00:00.000Z' WHERE id = ?`, b.stripe); err != nil {
		t.Fatal(err)
	}
	if targets, err := b.e.s.MessageTargets(context.Background(), b.ws, b.stripe); err != nil || len(targets) != 0 {
		t.Fatalf("disabled = %+v, %v", targets, err)
	}
	if _, err := b.write("m-3", "nope"); !errors.Is(err, inbound.ErrRefused) {
		t.Fatalf("disabled write = %v", err)
	}
	if _, err := b.e.db.Exec(`UPDATE integrations SET disabled_at = NULL WHERE id = ?`, b.stripe); err != nil {
		t.Fatal(err)
	}
	if _, err := b.e.db.Exec(`UPDATE apps SET archived_at = '2030-01-01T00:00:00.000Z' WHERE id = ?`, b.app.ID); err != nil {
		t.Fatal(err)
	}
	if targets, err := b.e.s.MessageTargets(context.Background(), b.ws, b.stripe); err != nil || len(targets) != 0 {
		t.Fatalf("offline = %+v, %v", targets, err)
	}
	if _, err := b.e.db.Exec(`UPDATE apps SET archived_at = NULL WHERE id = ?`, b.app.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := b.e.db.Exec(`UPDATE spaces SET archived_at = '2030-01-01T00:00:00.000Z' WHERE id = ?`, b.shared.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := b.write("m-4", "nope"); !errors.Is(err, inbound.ErrRefused) || b.rows() != 0 {
		t.Fatalf("archived space = %v, rows %d", err, b.rows())
	}
}

func TestAFullAppFailsTheMessageAndTellsTheAdmins(t *testing.T) {
	b := newBox(t, func(i *inv) access.Space { return i.shared })
	tx, err := b.e.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxRows; i++ {
		if _, err := tx.Exec(`INSERT INTO app_rows (app_id, data, created_by) VALUES (?, ?, ?)`,
			b.app.ID, `{"channel":"email","sender":"a@example.test","body":"x","thread":"t","received":"2030-03-01","status":"new"}`, b.alice.id); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	_, err = b.write("m-full", "hello")
	var term *inbound.Terminal
	if !errors.As(err, &term) || term.Code != string(apierr.CodeIntegrationMessageAppFull) {
		t.Fatalf("full = %v", err)
	}
	if b.rows() != MaxRows || b.count(`SELECT count(*) FROM app_message_receipts WHERE app_id = ?`, b.app.ID) != 0 {
		t.Fatalf("rows %d", b.rows())
	}
	if n := b.count(`SELECT count(*) FROM notifications WHERE kind = ? AND user_id = ?`, "integration_event", b.owner.id); n != 1 {
		t.Fatalf("admins told = %d", n)
	}
	if n := b.count(`SELECT count(*) FROM notifications WHERE kind = ? AND user_id = ?`, "integration_event", b.alice.id); n != 0 {
		t.Fatalf("a member was told = %d", n)
	}
}

func TestAChannelTheFieldCannotStoreIsRefusedAndTheAdminsAreTold(t *testing.T) {
	b := newBox(t, func(i *inv) access.Space { return i.shared })
	msg := b.message("m-ig", "hello")
	msg.Channel = inbound.ChannelInstagram
	_, err := b.e.s.WriteMessage(context.Background(), inbound.Write{
		WorkspaceID: b.ws, IntegrationID: b.stripe, AppID: b.app.ID, Slot: "inbox",
		MessageID: 9, Message: msg, ReceivedAt: msg.OccurredAt,
	})
	if !errors.Is(err, inbound.ErrRefused) || b.rows() != 0 {
		t.Fatalf("channel = %v, rows %d", err, b.rows())
	}
	if n := b.count(`SELECT count(*) FROM notifications WHERE kind = ? AND user_id = ?`, "integration_event", b.owner.id); n != 1 {
		t.Fatalf("admins told = %d", n)
	}
}

func TestAMessageStaysInsideItsWorkspaceAndPrivateSpace(t *testing.T) {
	b := newBox(t, func(i *inv) access.Space { return i.shared })
	res, err := b.write("m-1", "hello")
	if err != nil || !res.Written {
		t.Fatal(err)
	}
	b.mustSetRoles(b.alice, b.shared, b.app,
		grant(b.alice.id, access.AppBuilder, access.AppPublisher, access.AppDataManager),
		grant(b.bob.id, access.AppUser))
	alice := decode[Records](t, b.records(b.alice, b.shared, b.app))
	bob := decode[Records](t, b.records(b.bob, b.shared, b.app))
	if len(alice.Records) != 1 || len(bob.Records) != 0 {
		t.Fatalf("alice %d, bob %d", len(alice.Records), len(bob.Records))
	}

	priv := newBox(t, func(i *inv) access.Space { return i.alicePrivate })
	if _, err := priv.write("m-p", "secret"); err != nil {
		t.Fatal(err)
	}
	expect(t, priv.bob.do(http.MethodGet, appPath(priv.alicePrivate, priv.app.ID, "/records"), nil), http.StatusNotFound)
	if priv.rows() != 1 {
		t.Fatalf("private rows = %d", priv.rows())
	}

	theirs := b.stranger.do(http.MethodPost, appsPath(b.otherShared, ""), map[string]any{"name": "Theirs", "definition": inboxDef(t)})
	expect(t, theirs, http.StatusCreated)
	other := decode[App](t, theirs)
	if _, err := b.e.db.Exec(`DROP TRIGGER app_integration_approvals_same_workspace_insert`); err != nil {
		t.Fatal(err)
	}
	if _, err := b.e.db.Exec(`INSERT INTO app_integration_approvals
		(app_id, slot, kind, contract_hash, contract, status, integration_id, decided_at)
		VALUES (?, 'inbox', 'messages', ?, '{}', 'approved', ?, '2030-01-01T00:00:00.000Z')`,
		other.ID, strings.Repeat("ab", 32), b.stripe); err != nil {
		t.Fatal(err)
	}
	if targets, err := b.e.s.MessageTargets(context.Background(), b.ws, b.stripe); err != nil || len(targets) != 1 || targets[0].AppID != b.app.ID {
		t.Fatalf("targets across workspaces = %+v, %v", targets, err)
	}
	_, err = b.e.s.WriteMessage(context.Background(), inbound.Write{
		WorkspaceID: b.ws, IntegrationID: b.stripe, AppID: other.ID, Slot: "inbox",
		MessageID: 3, Message: b.message("m-cross", "no"),
		ReceivedAt: time.Date(2030, 3, 1, 12, 5, 0, 0, time.UTC),
	})
	if !errors.Is(err, inbound.ErrRefused) || b.count(`SELECT count(*) FROM app_rows WHERE app_id = ?`, other.ID) != 0 {
		t.Fatalf("cross write = %v", err)
	}
}

func TestTheRetentionSweepRemovesTheReceiptWithTheRecord(t *testing.T) {
	b := newBox(t, func(i *inv) access.Space { return i.shared })
	res, err := b.write("m-1", "hello")
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-DefaultDeletedRetention - time.Hour).UTC().Format(timeFormat)
	if _, err := b.e.db.Exec(`UPDATE app_rows SET deleted_at = ? WHERE id = ?`, old, res.RecordID); err != nil {
		t.Fatal(err)
	}
	if n := b.purge(); n != 1 || b.count(`SELECT count(*) FROM app_message_receipts WHERE row_id = ?`, res.RecordID) != 0 {
		t.Fatalf("purged %d, receipt left %d", n, b.count(`SELECT count(*) FROM app_message_receipts`))
	}
}
