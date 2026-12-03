package apps

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/inbound"
)

func (x *inboxWorld) markQueuedByAnAgent(id int64) {
	x.e.t.Helper()
	if _, err := x.e.db.Exec(`UPDATE app_effects SET acted_by_agent = 1 WHERE app_id = ? AND record_id = ?`, x.app.ID, id); err != nil {
		x.e.t.Fatal(err)
	}
}

func (x *inboxWorld) effectList() EffectList {
	x.e.t.Helper()
	rec := x.alice.do(http.MethodGet, appPath(x.shared, x.app.ID, "/effects"), nil)
	expect(x.e.t, rec, http.StatusOK)
	return decode[EffectList](x.e.t, rec)
}

func TestAnAgentsSuggestionCannotWriteWhatASendReadsOrProvesASend(t *testing.T) {
	x := newInboxWorld(t)
	x.approveAndPublish()
	id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
	agent := Actor{UserID: x.alice.id, Agent: true}
	for _, field := range []string{"reply", "replied_at", "from_address", "channel"} {
		value := any("Unreviewed text")
		switch field {
		case "replied_at":
			value = "2030-03-01"
		case "from_address":
			value = "15559990000"
		case "channel":
			value = "instagram"
		}
		_, err := x.e.s.RunAction(context.Background(), agent, x.shared.ID, x.app.ID, ActionRun{
			Action: "suggest_reply", ExpectedRelease: x.app.Live.Number,
			Context: map[string]any{"id": float64(id), "suggested_reply": "We open at 9.", field: value},
		})
		if err == nil {
			t.Fatalf("an agent's suggestion carrying %s was accepted", field)
		}
		d := x.rowData(x.app, id)
		if d["suggested_reply"] != nil || d["reply"] != nil || d["replied_at"] != nil || d["from_address"] != "15551230000" || d["channel"] != "whatsapp" {
			t.Fatalf("after the refused %s: %v", field, d)
		}
	}
	if _, err := x.e.s.RunAction(context.Background(), agent, x.shared.ID, x.app.ID, ActionRun{
		Action: "suggest_reply", ExpectedRelease: x.app.Live.Number,
		Context: map[string]any{"id": float64(id), "suggested_reply": "We open at 9."},
	}); err != nil {
		t.Fatalf("a plain suggestion: %v", err)
	}
	if status := x.save(id, "Typed by a person."); status != http.StatusOK {
		t.Fatalf("a person's save: %d", status)
	}
	if d := x.rowData(x.app, id); d["reply"] != "Typed by a person." {
		t.Fatalf("a person could not write the reply: %v", d)
	}
}

func (x *inboxWorld) save(id int64, reply string) int {
	x.e.t.Helper()
	return x.act(x.alice, x.shared, x.app, "save_reply", map[string]any{"id": id, "reply": reply, "status": "open"}, nil).Code
}

func TestAProviderAcceptedSendOfAnAgentEntryStillCompletes(t *testing.T) {
	x := newInboxWorld(t)
	x.approveAndPublish()
	id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
	if status := x.send(id, "We open at 9."); status != http.StatusOK {
		t.Fatalf("send: %d", status)
	}
	x.markQueuedByAnAgent(id)
	e, err := scanEffect(x.e.db.QueryRow(`SELECT `+effectColumns+effectFrom+` WHERE e.app_id = ? AND e.record_id = ?`, x.app.ID, id))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := x.e.s.executeMessage(context.Background(), e, x.sender); err != nil {
		t.Fatal(err)
	}
	if n := len(x.sender.calls()); n != 1 {
		t.Fatalf("the accepted send made %d calls", n)
	}
	x.work()
	if n := len(x.sender.calls()); n != 1 {
		t.Fatalf("recovery called the sender again: %d calls", n)
	}
	if n := x.count(`SELECT count(*) FROM app_effects WHERE app_id = ? AND state = 'done'`, x.app.ID); n != 1 {
		t.Fatalf("%d entries done, the accepted send was not completed", n)
	}
	if d := x.rowData(x.app, id); d["replied_at"] == nil {
		t.Fatalf("the accepted send left no proof: %v", d)
	}
}

func TestARefusedSendOfAnAgentEntryOffersNoRetry(t *testing.T) {
	x := newInboxWorld(t)
	x.approveAndPublish()
	id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
	if status := x.send(id, "We open at 9."); status != http.StatusOK {
		t.Fatalf("send: %d", status)
	}
	x.markQueuedByAnAgent(id)
	x.work()
	list := x.effectList()
	if len(list.Effects) != 1 || list.Effects[0].Status != StateFailed || list.Effects[0].Error == nil || list.Effects[0].Error.Code != apierr.CodeAppActionNeedsPerson {
		t.Fatalf("effects = %+v", list.Effects)
	}
	if list.Effects[0].CanRetry {
		t.Fatal("the view offers a retry that always fails")
	}
	rec := x.alice.do(http.MethodPost, appPath(x.shared, x.app.ID, fmt.Sprintf("/effects/%d/retry", list.Effects[0].ID)), struct{}{})
	if rec.Code != http.StatusConflict || code(t, rec) != string(apierr.CodeAppEffectNotRetryable) {
		t.Fatalf("retry: %d %s", rec.Code, rec.Body.String())
	}
	if x.effectList().Effects[0].Status != StateFailed {
		t.Fatal("the refused retry requeued the entry")
	}
}

func TestPressingSendWithNoReplyChangesNothing(t *testing.T) {
	x := newInboxWorld(t)
	x.approveAndPublish()
	id := x.receive(inbound.ChannelWhatsApp, "15551230000", "Are you open today?")
	effects, ops := x.effects(), x.operations()
	for name, ctx := range map[string]map[string]any{
		"empty": {"id": id, "reply": "", "status": "reply_queued"},
		"unset": {"id": id, "status": "reply_queued"},
	} {
		rec := x.act(x.alice, x.shared, x.app, "send_reply", ctx, nil)
		if rec.Code != http.StatusUnprocessableEntity || code(t, rec) != string(apierr.CodeAppFieldRequiredWhen) {
			t.Fatalf("%s reply: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if d := x.rowData(x.app, id); d["status"] != "new" {
		t.Fatalf("the record after a press with no reply: %v", d)
	}
	if x.effects() != effects || x.operations() != ops {
		t.Fatal("a press with no reply queued an entry or stored an operation")
	}
	x.work()
	if len(x.sender.calls()) != 0 {
		t.Fatal("a press with no reply reached the sender")
	}
}
