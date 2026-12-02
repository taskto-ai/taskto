package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
)

func TestReplyReceiptUsesOriginalDestination(t *testing.T) {
	b := newBox(t, func(i *inv) access.Space { return i.shared })
	receipt, err := b.write("reply-source", "hello")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	check := func(app, integration, record int64, to, channel string, want error) {
		t.Helper()
		gotTo, gotChannel, err := replyReceipt(ctx, b.e.db, app, integration, record, to, channel)
		if !errors.Is(err, want) {
			t.Fatalf("receipt error = %v, want %v", err, want)
		}
		if want == nil && (gotTo != "ada@example.test" || gotChannel != "email") {
			t.Fatalf("destination = %q %q", gotTo, gotChannel)
		}
		if want != nil && (gotTo != "" || gotChannel != "") {
			t.Fatal("refused receipt exposed destination")
		}
	}
	check(b.app.ID, b.stripe, receipt.RecordID, "ada@example.test", "email", nil)
	check(b.app.ID, b.stripe, receipt.RecordID, "other@example.test", "email", errReplyReceipt)
	check(b.app.ID, b.stripe, receipt.RecordID, "ada@example.test", "whatsapp", errReplyReceipt)
	check(b.app.ID, b.stripe+10000, receipt.RecordID, "ada@example.test", "email", sql.ErrNoRows)
	check(b.app.ID+10000, b.stripe, receipt.RecordID, "ada@example.test", "email", sql.ErrNoRows)
	if _, err := b.e.db.Exec(`INSERT INTO app_message_receipts (app_id, integration_id, provider_message_id, row_id, channel, reply_to) VALUES (?, ?, ?, ?, ?, ?)`, b.app.ID, b.stripe, "another", receipt.RecordID, "email", "other@example.test"); err != nil {
		t.Fatal(err)
	}
	check(b.app.ID, b.stripe, receipt.RecordID, "ada@example.test", "email", errReplyReceipt)
}

func TestMessageSnapshotRefusesMissingApp(t *testing.T) {
	b := newBox(t, func(i *inv) access.Space { return i.shared })
	_, err := b.e.s.messageSnapshot(context.Background(), effectRow{appID: b.app.ID + 10000}, messageGrant{Slot: "inbox"})
	if !isCode(err, apierr.CodeAppEffectAppAccess) {
		t.Fatalf("missing app: %v", err)
	}
}

func TestMessageSnapshotChecksApprovalAndReceipt(t *testing.T) {
	b := newBox(t, func(i *inv) access.Space { return i.shared })
	receipt, err := b.write("grant-source", "hello")
	if err != nil {
		t.Fatal(err)
	}
	d := sendDefinition(t)
	action := d.Actions["reply"]
	conditional := action.Effects[0]
	conditional.When = &Rule{Field: "body", Op: "eq", Value: "later"}
	action.Effects = append(action.Effects, conditional)
	d.Actions["reply"] = action
	definition, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	contract := d.contract("inbox")
	contractJSON, err := json.Marshal(contract)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.e.db.Exec(`INSERT INTO app_releases (definition, app_id, number, definition_version, requires) VALUES (?, ?, 2, 1, '[]')`, string(definition), b.app.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := b.e.db.Exec(`UPDATE apps SET live_release = 2 WHERE id = ?`, b.app.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := b.e.db.Exec(`INSERT INTO app_integration_approvals (contract_hash, contract, app_id, slot, kind, status, integration_id, decided_at) SELECT ?, ?, app_id, slot, kind, status, integration_id, decided_at FROM app_integration_approvals WHERE app_id = ? AND slot = 'inbox'`, contract.Hash(), string(contractJSON), b.app.ID); err != nil {
		t.Fatal(err)
	}
	e := effectRow{appID: b.app.ID, recordID: receipt.RecordID, userID: b.alice.id, action: "reply", actionKind: ActionUpdate, payload: payload{SpaceID: b.shared.ID}}
	spec := messageGrant{Slot: "inbox", ToField: "sender", ChannelField: "channel", TextField: "body", SentAtField: "sent"}
	ctx := context.Background()
	pin := func(position int) payload {
		t.Helper()
		tx, err := b.e.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		p, err := queuedMessagePayload(ctx, tx, b.app.ID, "reply", ActionUpdate, position)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	e.payload = pin(0)
	rawPayload, err := json.Marshal(e.payload)
	if err != nil {
		t.Fatal(err)
	}
	var roundtrip payload
	if err := json.Unmarshal(rawPayload, &roundtrip); err != nil {
		t.Fatal(err)
	}
	e.payload = roundtrip
	got, err := b.e.s.messageSnapshot(ctx, e, spec)
	if err != nil || got.To != "ada@example.test" || got.Channel != "email" || got.Text != "hello" {
		t.Fatalf("grant = %+v, %v", got, err)
	}
	second := e
	second.position = 1
	second.payload = pin(1)
	if _, err := b.e.s.messageSnapshot(ctx, second, spec); !isCode(err, apierr.CodeIntegrationConditionChanged) {
		t.Fatalf("second effect did not use its own condition: %v", err)
	}

	missing := e
	missing.payload.Message = nil
	if _, err := b.e.s.messageSnapshot(ctx, missing, spec); !isCode(err, apierr.CodeIntegrationUnavailable) {
		t.Fatalf("missing pin: %v", err)
	}
	// A new approval for the same contract can bind a different integration.
	replacement := b.integration(b.ws, "mailbox", "replacement")
	b.allow(replacement, b.shared)
	if _, err := b.e.db.Exec(`INSERT INTO app_message_receipts (app_id, integration_id, provider_message_id, row_id, channel, reply_to) VALUES (?, ?, ?, ?, ?, ?)`, b.app.ID, replacement, "replacement", receipt.RecordID, "email", "ada@example.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.e.db.Exec(`UPDATE app_integration_approvals SET integration_id = ? WHERE app_id = ? AND contract_hash = ?`, replacement, b.app.ID, contract.Hash()); err != nil {
		t.Fatal(err)
	}
	if _, err := b.e.s.messageSnapshot(ctx, e, spec); !isCode(err, apierr.CodeIntegrationUnavailable) {
		t.Fatalf("replacement binding: %v", err)
	}
	if _, err := b.e.db.Exec(`UPDATE app_integration_approvals SET integration_id = ? WHERE app_id = ? AND contract_hash = ?`, b.stripe, b.app.ID, contract.Hash()); err != nil {
		t.Fatal(err)
	}
	// Even a freshly approved replacement contract cannot change the condition.
	altered := d
	a := altered.Actions["reply"]
	a.Effects = append([]Effect(nil), a.Effects...)
	a.Effects[0].When = &Rule{Field: "body", Op: "eq", Value: "hello"}
	altered.Actions["reply"] = a
	raw, err := json.Marshal(altered)
	if err != nil {
		t.Fatal(err)
	}
	newContract := altered.contract("inbox")
	contractRaw, err := json.Marshal(newContract)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.e.db.Exec(`INSERT INTO app_releases (definition, app_id, number, definition_version, requires) VALUES (?, ?, 3, 1, '[]')`, string(raw), b.app.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := b.e.db.Exec(`INSERT INTO app_integration_approvals (contract_hash, contract, app_id, slot, kind, status, integration_id, decided_at) SELECT ?, ?, app_id, slot, kind, status, integration_id, decided_at FROM app_integration_approvals WHERE app_id = ? AND contract_hash = ?`, newContract.Hash(), string(contractRaw), b.app.ID, contract.Hash()); err != nil {
		t.Fatal(err)
	}
	if _, err := b.e.db.Exec(`UPDATE apps SET live_release = 3 WHERE id = ?`, b.app.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := b.e.s.messageSnapshot(ctx, e, spec); !isCode(err, apierr.CodeIntegrationUnavailable) {
		t.Fatalf("replacement contract: %v", err)
	}
	// Isolate the contract pin when the effect fingerprint matches the replacement.
	contractOnly := e
	contractPin := *e.payload.Message
	contractPin.EffectHash, err = messageEffectHash(a.Effects[0])
	if err != nil {
		t.Fatal(err)
	}
	contractOnly.payload.Message = &contractPin
	if _, err := b.e.s.messageSnapshot(ctx, contractOnly, spec); !isCode(err, apierr.CodeIntegrationUnavailable) {
		t.Fatalf("changed contract pin: %v", err)
	}
	// Isolate the effect fingerprint even if the contract pin were replaced too.
	forged := e
	copyPin := *e.payload.Message
	copyPin.ContractHash = newContract.Hash()
	forged.payload.Message = &copyPin
	if _, err := b.e.s.messageSnapshot(ctx, forged, spec); !isCode(err, apierr.CodeIntegrationUnavailable) {
		t.Fatalf("changed effect: %v", err)
	}
	if _, err := b.e.db.Exec(`UPDATE apps SET live_release = 2 WHERE id = ?`, b.app.ID); err != nil {
		t.Fatal(err)
	}

	changed := spec
	changed.SentAtField = ""
	if _, err := b.e.s.messageSnapshot(ctx, e, changed); !isCode(err, apierr.CodeIntegrationUnavailable) {
		t.Fatalf("unapproved action: %v", err)
	}
	if _, err := b.e.db.Exec(`UPDATE app_rows SET data = json_set(data, '$.sender', 'other@example.test') WHERE id = ?`, receipt.RecordID); err != nil {
		t.Fatal(err)
	}
	if _, err := b.e.s.messageSnapshot(ctx, e, spec); !isCode(err, apierr.CodeIntegrationMessageRefused) {
		t.Fatalf("edited recipient: %v", err)
	}
	if _, err := b.e.db.Exec(`UPDATE app_integration_approvals SET status = 'revoked', integration_id = NULL WHERE app_id = ?`, b.app.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := b.e.s.messageSnapshot(ctx, e, spec); !isCode(err, apierr.CodeIntegrationUnavailable) {
		t.Fatalf("revoked approval: %v", err)
	}
}
