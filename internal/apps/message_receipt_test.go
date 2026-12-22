package apps

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/msgsend"
	"taskto.ai/taskto/internal/quota"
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
	action.Effects[0].When = &Rule{Field: "body", Op: "eq", Value: "hello"}
	conditional := action.Effects[0]
	conditional.When = &Rule{Field: "body", Op: "eq", Value: "later"}
	withoutTimestamp := action.Effects[0]
	withoutTimestamp.SentAtField = ""
	action.Effects = append(action.Effects, conditional, withoutTimestamp)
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
	spec := messageGrant{Slot: "inbox", ToField: "sender", ChannelField: "channel", TextField: "body", SentAtField: "replied"}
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
	t.Run("enqueue pins the live authorization in its transaction", func(t *testing.T) {
		tx, err := b.e.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		res, err := tx.ExecContext(ctx, `INSERT INTO app_operations (app_id, user_id, operation, action, request_hash, record_id) VALUES (?, ?, 'enqueue-pin-test', 'reply', 'x', ?)`, b.app.ID, b.alice.id, receipt.RecordID)
		if err != nil {
			t.Fatal(err)
		}
		opID, err := res.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		data := map[string]any{"body": "hello"}
		n, err := enqueueEffects(ctx, tx, Actor{UserID: b.alice.id}, b.app.ID, opID, d, "reply", d.Actions["reply"], applied{id: receipt.RecordID, revision: 1, data: data, changed: true})
		if err != nil || n != 2 {
			t.Fatalf("enqueue = %d, %v", n, err)
		}
		var raw string
		if err := tx.QueryRowContext(ctx, `SELECT payload FROM app_effects WHERE operation_id = ? AND position = 0`, opID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var got payload
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatal(err)
		}
		if got.Message == nil || got.Message.IntegrationID != b.stripe || got.Message.ContractHash != contract.Hash() || got.SpaceID != b.shared.ID {
			t.Fatalf("pin = %+v", got)
		}
		stale := d.Actions["reply"]
		stale.Effects = append([]Effect(nil), stale.Effects...)
		stale.Effects[0].TextField = "subject"
		if _, err := enqueueEffects(ctx, tx, Actor{UserID: b.alice.id}, b.app.ID, opID, d, "reply", stale, applied{id: receipt.RecordID, revision: 1, data: data, changed: true}); !isUnapproved(err, "inbox") {
			t.Fatalf("stale effect: %v", err)
		}
	})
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
	operation, err := b.e.db.Exec(`INSERT INTO app_operations (app_id, user_id, operation, action, request_hash, record_id) VALUES (?, ?, 'message-executor-test', 'reply', 'x', ?)`, b.app.ID, b.alice.id, receipt.RecordID)
	if err != nil {
		t.Fatal(err)
	}
	opID, err := operation.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	t.Run("outbox dispatch and recovery", func(t *testing.T) {
		queue := func(name string) int64 {
			t.Helper()
			res, err := b.e.db.Exec(`INSERT INTO app_operations (app_id, user_id, operation, action, request_hash, record_id) VALUES (?, ?, ?, 'reply', 'x', ?)`, b.app.ID, b.alice.id, name, receipt.RecordID)
			if err != nil {
				t.Fatal(err)
			}
			id, err := res.LastInsertId()
			if err != nil {
				t.Fatal(err)
			}
			res, err = b.e.db.Exec(`INSERT INTO app_effects (app_id, operation_id, position, kind, record_id, record_revision, user_id, action_kind, payload, next_attempt_at) VALUES (?, ?, 0, 'send_message', ?, 1, ?, 'update', ?, '2020-01-01T00:00:00.000Z')`, b.app.ID, id, receipt.RecordID, b.alice.id, string(rawPayload))
			if err != nil {
				t.Fatal(err)
			}
			id, err = res.LastInsertId()
			if err != nil {
				t.Fatal(err)
			}
			return id
		}
		check := func(id int64, state string, code apierr.Code) {
			t.Helper()
			var got, failure string
			if err := b.e.db.QueryRow(`SELECT state, coalesce(error_code, '') FROM app_effects WHERE id = ?`, id).Scan(&got, &failure); err != nil {
				t.Fatal(err)
			}
			if got != state || failure != string(code) {
				t.Fatalf("effect = %s %s, want %s %s", got, failure, state, code)
			}
		}
		sender := &syntheticMessageSender{}
		b.e.s.platform.Messages = sender
		defer func() { b.e.s.platform.Messages = nil }()
		id := queue("worker-delayed-completion")
		if _, err := b.e.db.Exec(`UPDATE app_effects SET attempts = ? WHERE id = ?`, maxAttempts-1, id); err != nil {
			t.Fatal(err)
		}
		if _, err := b.e.db.Exec(`CREATE TRIGGER test_delay_message_completion BEFORE UPDATE OF completed ON integration_sends BEGIN SELECT RAISE(ABORT, 'delayed'); END`); err != nil {
			t.Fatal(err)
		}
		b.e.s.drain(ctx)
		check(id, StatePending, apierr.CodeAppEffectGaveUp)
		if sender.calls != 1 {
			t.Fatalf("calls after send = %d", sender.calls)
		}
		exhausted := queue("worker-completion-exhausted")
		if _, err := b.e.db.Exec(`INSERT INTO integration_sends (integration_id, app_id, record_id, effect_id, state, ended_at)
			VALUES (?, ?, ?, ?, 'sent', '2026-01-01T00:00:00.000Z')`, b.stripe, b.app.ID, receipt.RecordID, exhausted); err != nil {
			t.Fatal(err)
		}
		if _, err := b.e.db.Exec(`UPDATE app_effects SET attempts = ? WHERE id = ?`, maxMessageCompletionAttempts-1, exhausted); err != nil {
			t.Fatal(err)
		}
		b.e.s.drain(ctx)
		check(exhausted, StateFailed, apierr.CodeAppEffectGaveUp)
		if _, err := b.e.db.Exec(`DROP TRIGGER test_delay_message_completion`); err != nil {
			t.Fatal(err)
		}
		if _, err := b.e.db.Exec(`UPDATE app_effects SET next_attempt_at = '2020-01-01T00:00:00.000Z' WHERE id = ?`, id); err != nil {
			t.Fatal(err)
		}
		b.e.s.platform.Messages = nil
		b.e.s.drain(ctx)
		check(id, StateDone, "")
		check(exhausted, StateFailed, apierr.CodeAppEffectGaveUp)
		if sender.calls != 1 {
			t.Fatalf("calls after completion = %d", sender.calls)
		}
		overQuota := queue("worker-completion-over-quota")
		if _, err := b.e.db.Exec(`INSERT INTO integration_sends (integration_id, app_id, record_id, effect_id, state, ended_at)
			VALUES (?, ?, ?, ?, 'sent', '2099-01-01T00:00:00.000Z')`, b.stripe, b.app.ID, receipt.RecordID, overQuota); err != nil {
			t.Fatal(err)
		}
		b.e.s.WithQuota(quota.New(b.e.db, quota.Limits{Workspace: 1}, nil))
		b.e.s.drain(ctx)
		check(overQuota, StateFailed, apierr.CodeAppEffectQuota)
		b.e.s.WithQuota(nil)
		if _, err := b.e.db.Exec(`UPDATE app_effects SET state = 'pending', next_attempt_at = '2020-01-01T00:00:00.000Z' WHERE id = ?`, overQuota); err != nil {
			t.Fatal(err)
		}
		b.e.s.drain(ctx)
		check(overQuota, StateDone, "")
		if sender.calls != 1 {
			t.Fatalf("calls after a completion over quota = %d", sender.calls)
		}
		if _, err := b.e.db.Exec(`DELETE FROM integration_sends WHERE effect_id = ?`, overQuota); err != nil {
			t.Fatal(err)
		}
		b.e.s.platform.Messages = sender
		id = queue("worker-abandoned")
		if _, err := b.e.db.Exec(`INSERT INTO integration_sends (integration_id, app_id, record_id, effect_id, state) VALUES (?, ?, ?, ?, 'sending')`, b.stripe, b.app.ID, receipt.RecordID, id); err != nil {
			t.Fatal(err)
		}
		if _, err := b.e.db.Exec(`UPDATE app_effects SET state = 'running', attempts = ?, lease_until = '2020-01-01T00:00:00.000Z' WHERE id = ?`, maxAttempts, id); err != nil {
			t.Fatal(err)
		}
		b.e.s.drain(ctx)
		check(id, StateFailed, apierr.CodeIntegrationOutcomeUnknown)
		if sender.calls != 1 {
			t.Fatalf("calls after abandoned send = %d", sender.calls)
		}
		if _, err := b.e.db.Exec(`UPDATE integration_sends SET state = 'sent', ended_at = '2026-01-01T00:00:00.000Z' WHERE effect_id = ?`, id); err != nil {
			t.Fatal(err)
		}
		b.e.s.drain(ctx)
		check(id, StateDone, "")
		if sender.calls != 1 {
			t.Fatalf("calls after late success = %d", sender.calls)
		}
		id = queue("worker-refusal")
		if _, err := b.e.db.Exec(`UPDATE records SET data = json_set(data, '$.sender', 'other@example.test') WHERE id = ?`, receipt.RecordID); err != nil {
			t.Fatal(err)
		}
		b.e.s.drain(ctx)
		check(id, StateFailed, apierr.CodeIntegrationMessageRefused)
		if sender.calls != 1 {
			t.Fatalf("calls after refusal = %d", sender.calls)
		}
		if _, err := b.e.db.Exec(`UPDATE records SET data = json_set(data, '$.sender', 'ada@example.test') WHERE id = ?`, receipt.RecordID); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name string
			err  error
			code apierr.Code
		}{
			{"uncertain", errors.New("lost response"), apierr.CodeIntegrationOutcomeUnknown},
			{"definite", &msgsend.Error{Code: apierr.CodeIntegrationMessageRefused, Definite: true}, apierr.CodeIntegrationMessageRefused},
		} {
			sender.err = tc.err
			id = queue("worker-" + tc.name)
			b.e.s.drain(ctx)
			check(id, StateFailed, tc.code)
		}
		if sender.calls != 3 {
			t.Fatalf("calls after provider failures = %d", sender.calls)
		}
		if _, err := b.e.db.Exec(`DELETE FROM record_history WHERE record_id = ? AND action = 'message.sent'`, receipt.RecordID); err != nil {
			t.Fatal(err)
		}
	})
	makeEffect := func(pos int) effectRow {
		t.Helper()
		row, err := b.e.db.Exec(`INSERT INTO app_effects (app_id, operation_id, position, kind, record_id, record_revision, user_id, action_kind, payload, next_attempt_at) VALUES (?, ?, ?, 'create_card', ?, 1, ?, 'update', '{}', '2026-01-01T00:00:00.000Z')`, b.app.ID, opID, pos, receipt.RecordID, b.alice.id)
		if err != nil {
			t.Fatal(err)
		}
		id, err := row.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		copy := e
		copy.id = id
		return copy
	}
	for _, tc := range []struct {
		name    string
		failure error
		want    apierr.Code
	}{
		{"success", nil, ""},
		{"uncertain", errors.New("connection lost"), apierr.CodeIntegrationOutcomeUnknown},
		{"definite", &msgsend.Error{Code: apierr.CodeIntegrationMessageRefused, Definite: true}, apierr.CodeIntegrationMessageRefused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			effect := makeEffect(len(tc.name))
			sender := &syntheticMessageSender{err: tc.failure}
			for attempt := 0; attempt < 2; attempt++ {
				got, err := b.e.s.executeMessage(ctx, effect, sender)
				if tc.want == "" {
					if err != nil || got.ProviderID != "provider-id" {
						t.Fatalf("send = %+v, %v", got, err)
					}
				} else if !isCode(err, tc.want) {
					t.Fatalf("send error = %v", err)
				}
			}
			if tc.name == "success" {
				if err := b.e.s.completeMessage(ctx, effect); err != nil {
					t.Fatal(err)
				}
				var stamp string
				var history int
				if err := b.e.db.QueryRow(`SELECT json_extract(data, '$.replied') FROM records WHERE collection_id IN (SELECT id FROM record_collections WHERE app_id IS NOT NULL AND name = 'records') AND id = ?`, receipt.RecordID).Scan(&stamp); err != nil || stamp == "" {
					t.Fatalf("sent timestamp = %q, %v", stamp, err)
				}
				if err := b.e.s.completeMessage(ctx, effect); err != nil {
					t.Fatal(err)
				}
				if err := b.e.db.QueryRow(`SELECT count(*) FROM record_history WHERE record_id = ? AND action = 'message.sent' AND system = ?`, receipt.RecordID, fmt.Sprintf("integration:%d", b.stripe)).Scan(&history); err != nil || history != 1 {
					t.Fatalf("completion history = %d, %v", history, err)
				}
				if _, err := b.e.db.Exec(`UPDATE records SET data = json_set(data, '$.replied', 'manual') WHERE id = ?`, receipt.RecordID); err != nil {
					t.Fatal(err)
				}
				if err := b.e.s.completeMessage(ctx, effect); err != nil {
					t.Fatal(err)
				}
				var edited string
				if err := b.e.db.QueryRow(`SELECT json_extract(data, '$.replied') FROM records WHERE collection_id IN (SELECT id FROM record_collections WHERE app_id IS NOT NULL AND name = 'records') AND id = ?`, receipt.RecordID).Scan(&edited); err != nil || edited != "manual" {
					t.Fatalf("replay changed edit = %q, %v", edited, err)
				}
				older := makeEffect(29)
				newer := makeEffect(30)
				for _, pending := range []effectRow{older, newer} {
					if _, err := b.e.s.executeMessage(ctx, pending, sender); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := b.e.db.Exec(`UPDATE integration_sends SET ended_at = '2099-01-01T00:00:00.000Z' WHERE effect_id = ?`, newer.id); err != nil {
					t.Fatal(err)
				}
				for _, field := range []any{nil, "other_sent"} {
					if _, err := b.e.db.Exec(`INSERT INTO integration_sends (integration_id, app_id, record_id, state, ended_at, completed, completed_field) VALUES (?, ?, ?, 'sent', '2099-01-02T00:00:00.000Z', 1, ?)`, b.stripe, b.app.ID, receipt.RecordID, field); err != nil {
						t.Fatal(err)
					}
				}
				if err := b.e.s.completeMessage(ctx, newer); err != nil {
					t.Fatal(err)
				}
				if _, err := b.e.db.Exec(`DELETE FROM app_effects WHERE id = ?`, newer.id); err != nil {
					t.Fatal(err)
				}
				if err := b.e.s.completeMessage(ctx, older); err != nil {
					t.Fatal(err)
				}
				var latest string
				if err := b.e.db.QueryRow(`SELECT json_extract(data, '$.replied') FROM records WHERE collection_id IN (SELECT id FROM record_collections WHERE app_id IS NOT NULL AND name = 'records') AND id = ?`, receipt.RecordID).Scan(&latest); err != nil || latest != "2099-01-01T00:00:00Z" {
					t.Fatalf("newer completion = %q, %v", latest, err)
				}
				if err := b.e.db.QueryRow(`SELECT count(*) FROM record_history WHERE record_id = ? AND action = 'message.sent'`, receipt.RecordID).Scan(&history); err != nil || history != 2 {
					t.Fatalf("completion history after superseded send = %d, %v", history, err)
				}
				if _, err := b.e.db.Exec(`UPDATE records SET data = json_set(data, '$.body', 'later') WHERE id = ?`, receipt.RecordID); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if _, err := b.e.db.Exec(`UPDATE records SET data = json_set(data, '$.body', 'hello') WHERE id = ?`, receipt.RecordID); err != nil {
						t.Fatal(err)
					}
				})
				got, err := b.e.s.executeMessage(ctx, effect, sender)
				if err != nil || got.ProviderID != "provider-id" {
					t.Fatalf("recorded outcome after edit = %+v, %v", got, err)
				}
				if _, err := b.e.s.executeMessage(ctx, makeEffect(10), sender); !isCode(err, apierr.CodeIntegrationConditionChanged) {
					t.Fatalf("new send after edit: %v", err)
				}

			}

			wantCalls := 1
			if tc.name == "success" {
				wantCalls = 3
			}
			if sender.calls != wantCalls {
				t.Fatalf("sent %d times, want %d", sender.calls, wantCalls)
			}
		})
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
	altered := d
	a := altered.Actions["reply"]
	a.Effects = append([]Effect(nil), a.Effects...)
	a.Effects[0].When = &Rule{Field: "body", Op: "eq", Value: "later"}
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

	noTimestamp := makeEffect(31)
	noTimestamp.position = 2
	noTimestamp.payload = pin(2)
	if _, err := b.e.s.executeMessage(ctx, noTimestamp, &syntheticMessageSender{}); err != nil {
		t.Fatal(err)
	}

	changed := spec
	changed.SentAtField = ""
	if _, err := b.e.s.messageSnapshot(ctx, e, changed); !isCode(err, apierr.CodeIntegrationUnavailable) {
		t.Fatalf("unapproved action: %v", err)
	}
	if _, err := b.e.db.Exec(`UPDATE records SET data = json_set(data, '$.sender', 'other@example.test') WHERE id = ?`, receipt.RecordID); err != nil {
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
	if err := b.e.s.completeMessage(ctx, effectRow{appID: b.app.ID, recordID: receipt.RecordID, id: 0, payload: e.payload}); !isCode(err, apierr.CodeIntegrationUnavailable) {
		t.Fatalf("completion without a sent attempt: %v", err)
	}
	if err := b.e.s.completeMessage(ctx, noTimestamp); !isCode(err, apierr.CodeIntegrationUnavailable) {
		t.Fatalf("completion without a timestamp after revocation: %v", err)
	}
	var noTimestampCompleted int
	if err := b.e.db.QueryRow(`SELECT completed FROM integration_sends WHERE effect_id = ?`, noTimestamp.id).Scan(&noTimestampCompleted); err != nil || noTimestampCompleted != 0 {
		t.Fatalf("completion marker without a timestamp = %d, %v", noTimestampCompleted, err)
	}
	var successfulID int64
	if err := b.e.db.QueryRow(`SELECT effect_id FROM integration_sends WHERE app_id = ? AND state = 'sent' AND effect_id IS NOT NULL ORDER BY id LIMIT 1`, b.app.ID).Scan(&successfulID); err != nil {
		t.Fatal(err)
	}
	if _, err := b.e.db.Exec(`UPDATE integration_sends SET completed = 0, completed_field = NULL WHERE effect_id = ?`, successfulID); err != nil {
		t.Fatal(err)
	}
	completed := e
	completed.id = successfulID
	if err := b.e.s.completeMessage(ctx, completed); !isCode(err, apierr.CodeIntegrationUnavailable) {
		t.Fatalf("completion after revocation: %v", err)
	}
	var state string
	if err := b.e.db.QueryRow(`SELECT state FROM integration_sends WHERE effect_id = ?`, successfulID).Scan(&state); err != nil || state != "sent" {
		t.Fatalf("durable success = %q, %v", state, err)
	}
	refused := makeEffect(20)
	sender := &syntheticMessageSender{}
	if _, err := b.e.s.executeMessage(ctx, refused, sender); !isCode(err, apierr.CodeIntegrationUnavailable) || sender.calls != 0 {
		t.Fatalf("revoked executor: %v, calls %d", err, sender.calls)
	}
}

type syntheticMessageSender struct {
	calls int
	err   error
}

func (s *syntheticMessageSender) SendMessage(_ context.Context, req msgsend.Request) (msgsend.Sent, error) {
	s.calls++
	if req.To != "ada@example.test" || req.Channel != "email" || req.Text != "hello" {
		return msgsend.Sent{}, errors.New("wrong request")
	}
	if s.err != nil {
		return msgsend.Sent{}, s.err
	}
	return msgsend.Sent{ProviderID: "provider-id"}, nil
}

func isUnapproved(err error, slot string) bool {
	var refusal *apierr.Error
	return errors.As(err, &refusal) && refusal.Code == apierr.CodeAppIntegrationUnapproved && refusal.Params["slot"] == slot
}
