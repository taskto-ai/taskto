package apps

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/inbound"
)

func TestAReceiptKeepsTheSubjectOfAnEmailOnly(t *testing.T) {
	b := newBox(t, func(i *inv) access.Space { return i.shared })
	write := func(id, channel, subject string) int64 {
		t.Helper()
		m := b.message(id, "hello")
		m.Channel, m.Subject = channel, subject
		res, err := b.e.s.WriteMessage(context.Background(), inbound.Write{
			WorkspaceID: b.ws, IntegrationID: b.stripe, AppID: b.app.ID, Slot: "inbox", MessageID: 9, Message: m,
			ReceivedAt: time.Date(2030, 3, 1, 12, 5, 0, 0, time.UTC),
		})
		if err != nil || !res.Written {
			t.Fatalf("write %s: %+v %v", id, res, err)
		}
		return res.RecordID
	}
	subjectOf := func(record int64) sql.NullString {
		t.Helper()
		var s sql.NullString
		if err := b.e.db.QueryRow(`SELECT subject FROM app_message_receipts WHERE row_id = ?`, record).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if got := subjectOf(write("subject-1", inbound.ChannelEmail, "Order 42")); !got.Valid || got.String != "Order 42" {
		t.Errorf("email subject = %+v", got)
	}
	if got := subjectOf(write("subject-2", inbound.ChannelWhatsApp, "ignored")); got.Valid {
		t.Errorf("a channel with no subject kept %+v", got)
	}
	if got := subjectOf(write("subject-3", inbound.ChannelEmail, "   ")); got.Valid {
		t.Errorf("a blank subject kept %+v", got)
	}
}

func TestTheReceiptTableRefusesASubjectOverTheLimit(t *testing.T) {
	b := newBox(t, func(i *inv) access.Space { return i.shared })
	receipt, err := b.write("subject-limit", "hello")
	if err != nil {
		t.Fatal(err)
	}
	_, err = b.e.db.Exec(`UPDATE app_message_receipts SET subject = ? WHERE row_id = ?`, strings.Repeat("a", inbound.MaxSubject+1), receipt.RecordID)
	if err == nil {
		t.Fatal("a subject over 998 bytes was stored")
	}
}

func TestAReceiptSubjectIsCutAtACharacterBoundary(t *testing.T) {
	long := strings.Repeat("á", inbound.MaxSubject)
	got := receiptSubject(inbound.Message{Channel: inbound.ChannelEmail, Subject: long})
	if !got.Valid || len(got.String) != inbound.MaxSubject || !strings.HasPrefix(long, got.String) {
		t.Fatalf("cut subject is %d bytes", len(got.String))
	}
	broken := receiptSubject(inbound.Message{Channel: inbound.ChannelEmail, Subject: "a\xffb"})
	if !broken.Valid || broken.String != "ab" {
		t.Fatalf("invalid bytes kept: %q", broken.String)
	}
}
